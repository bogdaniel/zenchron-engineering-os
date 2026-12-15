package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/benchmark"
)

// directSuffix is appended to every direct-arm task, as in the recorded runs.
const directSuffix = "\n\nFollow AGENTS.md. Run go vet ./... and go test ./... before finishing."

// command runs name in dir with stdin closed and returns its combined output, with the output in the error.
func command(dir, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, output)
	}
	return output, nil
}

// fixtureCommitDate pins the fixture commit's dates, so the same fixture always yields the same base commit and results
// of separate runs stay comparable (Compare refuses different bases).
const fixtureCommitDate = "2026-12-09T00:00:00Z"

// freshRepository copies the fixture into dir and commits it, returning the base commit.
func freshRepository(fixture, dir string) (string, error) {
	if err := os.CopyFS(dir, os.DirFS(fixture)); err != nil {
		return "", err
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		if _, err := command(dir, "git", args...); err != nil {
			return "", err
		}
	}
	commit := exec.Command("git", "-c", "user.name=benchmark", "-c", "user.email=benchmark@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	commit.Dir = dir
	commit.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+fixtureCommitDate, "GIT_COMMITTER_DATE="+fixtureCommitDate)
	if output, err := commit.CombinedOutput(); err != nil {
		return "", fmt.Errorf("commit the fixture: %w\n%s", err, output)
	}
	return headCommit(dir)
}

func headCommit(dir string) (string, error) {
	output, err := command(dir, "git", "rev-parse", "HEAD")
	return strings.TrimSpace(string(output)), err
}

// commitAll commits whatever the agent changed (possibly nothing) and returns HEAD.
func commitAll(dir, message string) (string, error) {
	if _, err := command(dir, "git", "add", "-A"); err != nil {
		return "", err
	}
	if _, err := command(dir, "git", "-c", "user.name=benchmark", "-c", "user.email=benchmark@example.invalid",
		"commit", "-q", "--allow-empty", "-m", message); err != nil {
		return "", err
	}
	return headCommit(dir)
}

// runCodex runs one codex exec in dir. Stdin is os.DevNull: an open stdin makes codex wait forever.
func runCodex(dir, task string) (benchmark.Usage, error) {
	cmd := exec.Command("codex", "exec", "--json", "--sandbox", "workspace-write", "--skip-git-repo-check",
		task+directSuffix)
	cmd.Dir, cmd.Stdin, cmd.Stderr = dir, nil, os.Stderr
	output, err := cmd.Output()
	if err != nil {
		return benchmark.Usage{}, fmt.Errorf("codex exec in %s: %w", dir, err)
	}
	return benchmark.ParseCodexUsage(output), nil
}

// acceptance runs the hidden acceptance tests on commit of repository in a scratch clone: gofmt -l, go vet, go test.
// ponytail: no deadline of its own; go test's default 10-minute limit bounds only running each test binary (not
// builds or module downloads, and GOFLAGS=-timeout=0 removes it); git clone, git checkout, gofmt and go vet are
// unbounded. Pass a context to command (exec.CommandContext) if a run ever hangs.
func acceptance(repository, commit string, item benchmark.CaseFile) (benchmark.Acceptance, error) {
	dir, err := os.MkdirTemp("", "zenchron-benchmark-acceptance-")
	if err != nil {
		return benchmark.Acceptance{}, err
	}
	defer os.RemoveAll(dir)
	if _, err := command("", "git", "clone", "-q", "--no-checkout", repository, dir); err != nil {
		return benchmark.Acceptance{}, err
	}
	if _, err := command(dir, "git", "checkout", "-q", commit); err != nil {
		return benchmark.Acceptance{}, err
	}
	if err := item.WriteHiddenTests(dir); err != nil {
		return benchmark.Acceptance{}, err
	}
	output, err := command(dir, "gofmt", "-l", ".")
	if err != nil || len(strings.TrimSpace(string(output))) > 0 {
		return benchmark.Acceptance{Output: "gofmt -l: " + string(output)}, nil
	}
	for _, args := range [][]string{{"vet", "./..."}, {"test", "-count=1", "./..."}} {
		if output, err := command(dir, "go", args...); err != nil {
			return benchmark.Acceptance{Output: "go " + strings.Join(args, " ") + ": " + string(output)}, nil
		}
	}
	// Only a pass needs proof that the hidden tests ran; go test passing means every package loaded.
	if err := requireHiddenTestsSelected(dir, item); err != nil {
		return benchmark.Acceptance{}, err
	}
	return hiddenTestsOutcome(dir, item)
}

// evidenceVariable names the file the harness-owned TestMain creates once m.Run has returned 0. Candidate code in
// the same process can read it too, so the file shows the hidden tests ran, not that a candidate could not forge it.
const evidenceVariable = "ZENCHRON_ACCEPTANCE_EVIDENCE"

// evidenceMainFile is the harness-owned TestMain written beside the hidden tests, formatted with their package name
// and evidenceVariable.
const evidenceMainFile = `package %s

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	code := m.Run()
	if code == 0 && os.WriteFile(os.Getenv(%q), nil, 0o600) != nil {
		code = 1
	}
	os.Exit(code)
}
`

// hiddenTestsOutcome runs the case's protected hidden tests with go test -json, one package at a time, and passes
// only when each run exits successfully, reports a package pass event and a pass event for every hidden test, and the
// harness-owned TestMain left that run's evidence file: a nonzero exit, a skip, a failure, no event, or test output
// printed by a process that never completed m.Run (a candidate TestMain, an init that exits) is a failed acceptance
// (#970). A candidate TestMain in a hidden-test package collides with the harness one and fails to build.
// go test passing only proves the hidden files compiled.
// This is a benchmark test-discovery control that catches hidden tests that did not really run; it is not an
// adversarial oracle: candidate code runs in the same process and can write the evidence file itself.
// ponytail: same-process evidence; run the hidden tests in a harness-built binary without candidate init code if
// candidates must be treated as adversaries.
func hiddenTestsOutcome(dir string, item benchmark.CaseFile) (benchmark.Acceptance, error) {
	tests, err := item.HiddenTestNames()
	if err != nil {
		return benchmark.Acceptance{}, err
	}
	evidence, err := os.MkdirTemp("", "zenchron-benchmark-evidence-")
	if err != nil {
		return benchmark.Acceptance{}, err
	}
	defer os.RemoveAll(evidence)
	var problems []string
	for _, directory := range slices.Sorted(maps.Keys(tests)) {
		if err := writeEvidenceMain(dir, directory, item); err != nil {
			return benchmark.Acceptance{}, err
		}
		// A fresh directory per package: its evidence file cannot exist before this run or be another package's.
		own, err := os.MkdirTemp(evidence, "package-")
		if err != nil {
			return benchmark.Acceptance{}, err
		}
		proof := filepath.Join(own, "pass")
		names := tests[directory]
		run := exec.Command("go", "test", "-json", "-count=1", "-run", "^("+strings.Join(names, "|")+")$",
			"./"+directory)
		run.Dir, run.Env = dir, append(os.Environ(), evidenceVariable+"="+proof)
		output, runErr := run.Output()
		problems = append(problems, hiddenRunProblems(directory, names, output, runErr, proof)...)
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		return benchmark.Acceptance{Output: "hidden tests: " + strings.Join(problems, "; ")}, nil
	}
	return benchmark.Acceptance{Passed: true}, nil
}

// hiddenRunProblems judges one package's go test -json run of its hidden tests; no problem means a pass. Like the
// acceptance go test ./..., a nonzero exit fails whatever the events say.
func hiddenRunProblems(directory string, names []string, output []byte, runErr error, proof string) []string {
	var problems []string
	if runErr != nil {
		problems = append(problems, fmt.Sprintf("go test ./%s: %v", directory, runErr))
	}
	outcomes := map[string]string{}
	for line := range bytes.Lines(output) {
		var event struct{ Action, Test string }
		if json.Unmarshal(line, &event) != nil || !slices.Contains([]string{"pass", "fail", "skip"}, event.Action) {
			continue
		}
		outcomes[event.Test] = event.Action
	}
	if outcomes[""] != "pass" {
		problems = append(problems, directory+": no package pass event")
	}
	for _, name := range names {
		if outcome := outcomes[name]; outcome != "pass" {
			problems = append(problems, fmt.Sprintf("%s/%s: %s", directory, name, cmp.Or(outcome, "did not run")))
		}
	}
	if _, err := os.Stat(proof); err != nil {
		problems = append(problems, directory+": the hidden tests did not complete m.Run")
	}
	return problems
}

// writeEvidenceMain writes the harness-owned TestMain into directory, in the package of its hidden tests.
func writeEvidenceMain(dir, directory string, item benchmark.CaseFile) error {
	for file, content := range item.HiddenTests {
		if filepath.ToSlash(filepath.Dir(file)) != directory {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, content, parser.PackageClauseOnly)
		if err != nil {
			return fmt.Errorf("hidden test %q: %w", file, err)
		}
		return os.WriteFile(filepath.Join(dir, directory, "zz_zenchron_acceptance_main_test.go"),
			fmt.Appendf(nil, evidenceMainFile, parsed.Name.Name, evidenceVariable), 0o600)
	}
	return fmt.Errorf("no hidden test in %s", directory)
}

// requireHiddenTestsSelected asks the toolchain which test files go test ./... compiles and fails when a hidden
// test is not among them: an ignored hidden test would otherwise pass acceptance without running (#970).
func requireHiddenTestsSelected(dir string, item benchmark.CaseFile) error {
	output, err := command(dir, "go", "list", "-f", "{{$dir := .Dir}}{{range .TestGoFiles}}{{$dir}}/{{.}}\n{{end}}"+
		"{{range .XTestGoFiles}}{{$dir}}/{{.}}\n{{end}}", "./...")
	if err != nil {
		return fmt.Errorf("list test files: %w: %s", err, output)
	}
	// exec sets PWD to dir, so the toolchain reports paths under dir as given.
	selected := strings.Split(string(output), "\n")
	for file := range item.HiddenTests {
		if !slices.Contains(selected, filepath.Join(dir, file)) {
			return fmt.Errorf("hidden test %s is not selected by go test ./...; the case is invalid", file)
		}
	}
	return nil
}

// direct runs the direct arm of a case with Codex CLI and prints its result.
func direct(args []string) error {
	flags := flag.NewFlagSet("direct", flag.ContinueOnError)
	caseFile := flags.String("case", "", "case file")
	fixture := flags.String("fixture", "", "fixture directory")
	work := flags.String("work", "", "new or empty work directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *caseFile == "" || *fixture == "" || *work == "" || flags.NArg() != 0 {
		return errors.New(usage)
	}
	item, err := benchmark.ReadCaseFile(*caseFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*work, 0o755); err != nil {
		return err
	}
	if entries, err := os.ReadDir(*work); err != nil || len(entries) > 0 {
		return fmt.Errorf("work directory %s must be empty: %v", *work, err)
	}
	version, err := command("", "codex", "--version")
	if err != nil {
		return err
	}
	var (
		repository, base, candidate string
		seconds                     float64
		runs                        []benchmark.Usage
	)
	for index, step := range item.DirectSteps() {
		if step.Fresh {
			repository = filepath.Join(*work, fmt.Sprintf("repo-%d", index+1))
			if base, err = freshRepository(*fixture, repository); err != nil {
				return err
			}
		}
		started := time.Now()
		usage, err := runCodex(repository, step.Task)
		if err != nil {
			return err
		}
		elapsed := time.Since(started).Seconds()
		if candidate, err = commitAll(repository, fmt.Sprintf("benchmark step %d", index+1)); err != nil {
			return err
		}
		if step.Measured {
			seconds += elapsed
			runs = append(runs, usage)
		}
	}
	provider := benchmark.Provider{ID: "codex-cli",
		Version: strings.TrimPrefix(strings.TrimSpace(string(version)), "codex-cli "),
		Model:   "default"}
	result := benchmark.DirectResult(item, base, provider, seconds, runs, candidate)
	outcome, err := acceptance(repository, candidate, item)
	if err != nil {
		return err
	}
	outcome.Record(&result)
	return printJSON(result)
}
