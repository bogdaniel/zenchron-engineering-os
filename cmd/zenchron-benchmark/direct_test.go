package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/benchmark"
)

// The unfixed fixture fails the small-fix hidden test, so acceptance must report it with the failing output.
func TestAcceptanceRunsHiddenTestsOnACommit(t *testing.T) {
	item, err := benchmark.ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", "small-fix.json"))
	if err != nil {
		t.Fatal(err)
	}
	repository := filepath.Join(t.TempDir(), "repo")
	base, err := freshRepository(filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1"), repository)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := acceptance(repository, base, item)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Passed || !strings.Contains(outcome.Output, "go test") || !strings.Contains(outcome.Output, "FAIL") {
		t.Fatalf("outcome = %+v", outcome)
	}
}

// The same fixture always gives the same base commit, so separate runs are comparable.
func TestFreshRepositoryBaseIsReproducible(t *testing.T) {
	fixture := filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1")
	first, err := freshRepository(fixture, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second, err := freshRepository(fixture, t.TempDir())
	if err != nil || first != second || len(first) != 40 {
		t.Fatalf("bases %q and %q, %v", first, second, err)
	}
}

// #970: acceptance confirms with the toolchain that every hidden test file is part of the run, so a case that
// bypasses ReadCaseFile cannot pass on an ignored test.
func TestAcceptanceRefusesHiddenTestsTheToolchainIgnores(t *testing.T) {
	item, err := benchmark.ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", "small-fix.json"))
	if err != nil {
		t.Fatal(err)
	}
	ignored := map[string]string{}
	for file, content := range item.HiddenTests {
		ignored[filepath.Join(filepath.Dir(file), "_"+filepath.Base(file))] = content
	}
	item.HiddenTests = ignored
	repository := filepath.Join(t.TempDir(), "repo")
	base, err := freshRepository(filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1"), repository)
	if err != nil {
		t.Fatal(err)
	}
	if outcome, err := acceptance(repository, base, item); err == nil {
		t.Fatalf("acceptance = %+v, want an error naming the ignored test", outcome)
	}
}

// A candidate whose packages do not load fails acceptance; it does not abort the benchmark run.
func TestAcceptanceRecordsABrokenCandidateAsFailed(t *testing.T) {
	item, err := benchmark.ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", "small-fix.json"))
	if err != nil {
		t.Fatal(err)
	}
	repository := filepath.Join(t.TempDir(), "repo")
	if _, err := freshRepository(filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1"), repository); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repository, "pricing", "zz.go"), []byte("package other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate, err := commitAll(repository, "broken")
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := acceptance(repository, candidate, item)
	if err != nil || outcome.Passed {
		t.Fatalf("acceptance = %+v, %v; want a recorded failure", outcome, err)
	}
}

// controlCase is the small-fix case with its hidden tests replaced, for acceptance controls on the unfixed fixture.
func controlCase(t *testing.T, hidden string) benchmark.CaseFile {
	t.Helper()
	item, err := benchmark.ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", "small-fix.json"))
	if err != nil {
		t.Fatal(err)
	}
	item.HiddenTests = map[string]string{"pricing/hidden_acceptance_test.go": hidden}
	return item
}

// controlCandidate commits extra files onto a fresh fixture repository and returns it with the candidate commit.
func controlCandidate(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	repository := filepath.Join(t.TempDir(), "repo")
	if _, err := freshRepository(filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1"), repository); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(repository, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	candidate, err := commitAll(repository, "candidate")
	if err != nil {
		t.Fatal(err)
	}
	return repository, candidate
}

const hiddenHeader = "package pricing\n\nimport \"testing\"\n\n"

// #970: a pass needs a pass event for every protected hidden test, not only a green go test ./....
func TestAcceptanceRequiresEveryHiddenTestToPass(t *testing.T) {
	passing := hiddenHeader + "func TestHiddenControl(t *testing.T) {\n\tif Total(nil, 0) != 0 {\n\t\tt.Fatal(\"total\")\n\t}\n}\n"
	for name, control := range map[string]struct {
		hidden    string
		candidate map[string]string
		passed    bool
		why       string
	}{
		"positive control": {hidden: passing, passed: true},
		"skipped": {hidden: hiddenHeader + "func TestHiddenControl(t *testing.T) {\n\tt.Skip(\"later\")\n}\n",
			why: "pricing/TestHiddenControl: skip"},
		"failing": {hidden: hiddenHeader + "func TestHiddenControl(t *testing.T) {\n\tt.Fatal(\"no\")\n}\n",
			why: "FAIL"},
		"TestMain without m.Run": {hidden: passing, candidate: map[string]string{
			"pricing/main_test.go": hiddenHeader + "func TestMain(m *testing.M) {}\n"},
			why: "pricing/TestHiddenControl: did not run"},
	} {
		repository, candidate := controlCandidate(t, control.candidate)
		outcome, err := acceptance(repository, candidate, controlCase(t, control.hidden))
		if err != nil || outcome.Passed != control.passed || !strings.Contains(outcome.Output, control.why) {
			t.Errorf("%s: acceptance = %+v, %v; want passed %v", name, outcome, err, control.passed)
		}
	}
}

// #970: printing test output from a process that never runs the hidden tests does not pass; acceptance needs the
// evidence file a completed m.Run in the harness-owned TestMain writes. Candidate code reading the evidence variable
// could still write that file: this is a test-discovery control, not an adversarial oracle.
func TestAcceptanceRefusesForgedTestOutput(t *testing.T) {
	failing := hiddenHeader + "func TestHiddenControl(t *testing.T) {\n\tt.Fatal(\"never\")\n}\n"
	forged := "=== RUN   TestHiddenControl\\n--- PASS: TestHiddenControl (0.00s)\\nPASS\\n"
	forgers := "package pricing\n\nimport (\n\t\"fmt\"\n\t\"os\"\n\t\"testing\"\n)\n\n"
	for name, file := range map[string]string{
		"TestMain printing a pass": forgers + "var _ = os.Exit\n\nfunc TestMain(m *testing.M) {\n\tfmt.Print(\"" +
			forged + "\")\n}\n",
		"init printing a pass and exiting": forgers + "var _ testing.M\n\nfunc init() {\n\tfmt.Print(\"" + forged +
			"\")\n\tos.Exit(0)\n}\n",
	} {
		repository, candidate := controlCandidate(t, map[string]string{"pricing/forge_test.go": file})
		outcome, err := acceptance(repository, candidate, controlCase(t, failing))
		if err != nil || outcome.Passed {
			t.Errorf("%s: acceptance = %+v, %v; want a failed acceptance", name, outcome, err)
		}
	}
}

// #970: the -json run maps a failure event to a failed acceptance on its own, not only through go test ./....
func TestHiddenTestsOutcomeReportsAFailure(t *testing.T) {
	item := controlCase(t, hiddenHeader+"func TestHiddenControl(t *testing.T) {\n\tt.Fatal(\"no\")\n}\n")
	repository, _ := controlCandidate(t, nil)
	if err := item.WriteHiddenTests(repository); err != nil {
		t.Fatal(err)
	}
	outcome, err := hiddenTestsOutcome(repository, item)
	if err != nil || outcome.Passed || !strings.Contains(outcome.Output, "pricing/TestHiddenControl: fail") {
		t.Fatalf("hiddenTestsOutcome = %+v, %v; want the failure named", outcome, err)
	}
}

// #970: a hidden file that declares no test protects nothing, so the case is invalid.
func TestAcceptanceRefusesHiddenFilesWithoutTests(t *testing.T) {
	helper := hiddenHeader + "func helper(t *testing.T) {\n\tt.Helper()\n}\n"
	repository, candidate := controlCandidate(t, nil)
	if outcome, err := acceptance(repository, candidate, controlCase(t, helper)); err == nil {
		t.Fatalf("acceptance = %+v, want an error naming the file without tests", outcome)
	}
}

// fakeGo puts a go command on PATH that reports a pass event for TestHidden, a package pass event when
// FAKE_GO_PACKAGE_PASS is set, writes the evidence file only for the package FAKE_GO_PROOF_FOR, and exits FAKE_GO_EXIT.
// It stands in for evidence the harness TestMain cannot rule out, such as a process that exits nonzero after m.Run.
func fakeGo(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\nfor last; do :; done\n" +
		"echo '{\"Action\":\"pass\",\"Test\":\"TestHidden\"}'\n" +
		"if [ -n \"$FAKE_GO_PACKAGE_PASS\" ]; then echo '{\"Action\":\"pass\"}'; fi\n" +
		"if [ \"$last\" = \"$FAKE_GO_PROOF_FOR\" ]; then : > \"$" + evidenceVariable + "\"; fi\n" +
		"exit \"${FAKE_GO_EXIT:-0}\"\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The review of #970: a pass needs a successful go test exit, a package pass event, a pass event for every hidden test
// and the evidence file of that package's own run; packages a/b and a_b must not share one evidence file.
func TestHiddenTestsOutcomeNeedsEveryPieceOfEvidence(t *testing.T) {
	hidden := func(name string) string {
		return "package " + name + "\n\nimport \"testing\"\n\nfunc TestHidden(t *testing.T) {}\n"
	}
	single := map[string]string{"a/b/hidden_test.go": hidden("b")}
	colliding := map[string]string{"a/b/hidden_test.go": hidden("b"), "a_b/hidden_test.go": hidden("a_b")}
	for name, control := range map[string]struct {
		hidden                      map[string]string
		packagePass, exit, proofFor string
		why                         string
	}{
		"positive control":         {hidden: single, packagePass: "1", exit: "0", proofFor: "./a/b"},
		"nonzero exit":             {hidden: single, packagePass: "1", exit: "1", proofFor: "./a/b", why: "exit status 1"},
		"no package pass":          {hidden: single, exit: "0", proofFor: "./a/b", why: "a/b: no package pass event"},
		"colliding, second absent": {hidden: colliding, packagePass: "1", exit: "0", proofFor: "./a/b", why: "a_b: the hidden tests did not complete m.Run"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeGo(t)
			t.Setenv("FAKE_GO_PACKAGE_PASS", control.packagePass)
			t.Setenv("FAKE_GO_EXIT", control.exit)
			t.Setenv("FAKE_GO_PROOF_FOR", control.proofFor)
			repository := t.TempDir()
			item := benchmark.CaseFile{HiddenTests: control.hidden}
			if err := item.WriteHiddenTests(repository); err != nil {
				t.Fatal(err)
			}
			outcome, err := hiddenTestsOutcome(repository, item)
			if err != nil || outcome.Passed != (control.why == "") || !strings.Contains(outcome.Output, control.why) {
				t.Fatalf("hiddenTestsOutcome = %+v, %v; want failure %q", outcome, err, control.why)
			}
		})
	}
}
