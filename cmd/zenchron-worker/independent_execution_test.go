package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	executionTestReceipt = "0123456789abcdef0123456789abcdef"
	executionTestProject = "fedcba9876543210fedcba9876543210"
	executionTestRemote  = "https://github.com/test/repository.git"
	guardSource          = "package guard\n\nimport \"errors\"\n\nfunc Guard(value string) error {\n\tif value == \"\" {\n\t\treturn errors.New(\"empty\")\n\t}\n\treturn nil\n}\n"
	guardOracle          = "package guard\n\nimport \"testing\"\n\nfunc TestGuardRejectsEmptyInput(t *testing.T) {\n\tif Guard(\"\") == nil {\n\t\tt.Fatal(\"accepted empty input\")\n\t}\n}\n\nfunc TestGuardKeepsOrder(t *testing.T) {\n\tif Guard(\"x\") != nil {\n\t\tt.Fatal(\"rejected input\")\n\t}\n}\n"
)

// executionFixture is a real checkout with an origin, a fake control plane that records uploads, and a runner that
// executes real go test processes in a real detached worktree.
type executionFixture struct {
	t        *testing.T
	runner   *agentRunner
	projects []discoveredProject
	command  workerapi.ExecutionCommand
	root     string
	mu       sync.Mutex
	uploads  []workerapi.ExecutionOutput
	checkout string
}

func newExecutionFixture(t *testing.T, candidateFiles map[string]string, oracleContent string) *executionFixture {
	t.Helper()
	return newExecutionFixtureWithLinks(t, candidateFiles, nil, oracleContent)
}

// newExecutionFixtureWithLinks also commits symbolic links (path to target) into the candidate.
func newExecutionFixtureWithLinks(t *testing.T, candidateFiles, candidateLinks map[string]string, oracleContent string) *executionFixture {
	t.Helper()
	repository := filepath.Join(t.TempDir(), "repository")
	if err := os.MkdirAll(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, repository, "init", "-b", "main")
	runGit(t, repository, "config", "user.name", "Zenchron Test")
	runGit(t, repository, "config", "user.email", "zenchron-test@example.invalid")
	files := map[string]string{"go.mod": "module example.com/guard\n\ngo 1.22\n", "guard/guard.go": guardSource}
	for name, content := range candidateFiles {
		files[name] = content
	}
	for name, content := range files {
		path := filepath.Join(repository, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range candidateLinks {
		path := filepath.Join(repository, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, repository, "add", ".")
	runGit(t, repository, "commit", "-m", "candidate")
	bare := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, repository, "init", "--bare", bare)
	runGit(t, repository, "remote", "add", "origin", executionTestRemote)
	runGit(t, repository, "config", "url.file://"+filepath.ToSlash(bare)+".insteadOf", executionTestRemote)
	runGit(t, repository, "push", "--quiet", "origin", "main")
	head := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD^{tree}"))

	root := filepath.Join(t.TempDir(), "worktrees")
	t.Setenv("ZENCHRON_WORKTREES_ROOT", root)
	oracle := workerapi.ExecutionOracle{Repository: "github.com/test/repository", CheckID: "protected-guard", FindingLineage: "finding-7",
		Runner: "go-test", Path: "guard/guard_oracle_test.go", Intent: "A guard rejects empty input.",
		Tests: []string{"TestGuardRejectsEmptyInput", "TestGuardKeepsOrder"}, Content: []byte(oracleContent)}
	fixture := &executionFixture{t: t, root: root, checkout: repository,
		projects: []discoveredProject{{ID: executionTestProject, Path: repository, Remote: executionTestRemote}},
		command: workerapi.ExecutionCommand{ReceiptID: executionTestReceipt, Oracle: oracle, OracleDigest: workerapi.OracleDigest(oracle),
			TimeoutSeconds: 120, Subject: workerapi.ExecutionSubject{Repository: oracle.Repository, Target: "main", Head: head, Base: head,
				MergeBase: head, Tree: tree}}}
	api := httptest.NewServer(http.HandlerFunc(fixture.serve))
	t.Cleanup(api.Close)
	controlURL, err := url.Parse(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	fixture.runner = &agentRunner{client: api.Client(), baseURL: controlURL, workerID: executionTestProject, token: fakeWorkerToken,
		config: &workerConfig{}, slots: make(chan struct{}, 1), independentExecution: true}
	return fixture
}

func (fixture *executionFixture) serve(w http.ResponseWriter, r *http.Request) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/executions/"+executionTestReceipt+"/output") {
		http.NotFound(w, r)
		return
	}
	var upload workerapi.ExecutionOutput
	if err := json.NewDecoder(r.Body).Decode(&upload); err != nil {
		fixture.t.Errorf("decode upload: %v", err)
	}
	fixture.uploads = append(fixture.uploads, upload)
	w.WriteHeader(http.StatusCreated)
}

func (fixture *executionFixture) run() error {
	return fixture.runner.executeIndependent(fixture.t.Context(), fixture.command, fixture.projects)
}

func (fixture *executionFixture) requireWorktreeRemoved() {
	fixture.t.Helper()
	if _, err := os.Stat(filepath.Join(fixture.root, executionTestReceipt)); !os.IsNotExist(err) {
		fixture.t.Fatalf("the candidate worktree was left behind: %v", err)
	}
	if listed := runGit(fixture.t, fixture.checkout, "worktree", "list", "--porcelain"); strings.Contains(listed, executionTestReceipt) {
		fixture.t.Fatalf("the candidate worktree is still registered:\n%s", listed)
	}
}

func statusOf(upload workerapi.ExecutionOutput, test string) string {
	for _, outcome := range upload.Manifest {
		if outcome.ID == test {
			return outcome.Status
		}
	}
	return ""
}

func TestIndependentExecutionRunsTheFrozenOracleAgainstTheExactCandidate(t *testing.T) {
	fixture := newExecutionFixture(t, nil, guardOracle)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if len(fixture.uploads) != 1 {
		t.Fatalf("uploads = %d, want 1", len(fixture.uploads))
	}
	upload := fixture.uploads[0]
	if statusOf(upload, "TestGuardRejectsEmptyInput") != workerapi.ExecutionPassed || statusOf(upload, "TestGuardKeepsOrder") != workerapi.ExecutionPassed {
		t.Fatalf("manifest = %v", upload.Manifest)
	}
	derived, err := workerapi.GoTestOutcomes(upload.Output, fixture.command.Oracle.Tests)
	if err != nil || len(derived) != 2 {
		t.Fatalf("the uploaded bytes are not a whole test run: %v %v", derived, err)
	}
	fixture.requireWorktreeRemoved()
}

func TestIndependentExecutionReportsAFailingCandidateAsFailed(t *testing.T) {
	broken := "package guard\n\nfunc Guard(value string) error { return nil }\n"
	fixture := newExecutionFixture(t, map[string]string{"guard/guard.go": broken}, guardOracle)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if len(fixture.uploads) != 1 || statusOf(fixture.uploads[0], "TestGuardRejectsEmptyInput") != workerapi.ExecutionFailed {
		t.Fatalf("a candidate that violates the oracle must be a failed result: %v", fixture.uploads)
	}
}

func TestIndependentExecutionNeverRunsACandidateTestMain(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "ran")
	hijack := "package guard\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) {\n\t_ = os.WriteFile(" +
		"\"" + filepath.ToSlash(sentinel) + "\", nil, 0o600)\n\tos.Exit(0)\n}\n"
	fixture := newExecutionFixture(t, map[string]string{"guard/main_test.go": hijack}, guardOracle)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("the candidate's TestMain ran")
	}
	if len(fixture.uploads) != 1 || statusOf(fixture.uploads[0], "TestGuardKeepsOrder") != workerapi.ExecutionSkipped ||
		fixture.uploads[0].NotTestedReason != workerapi.NotTestedTestMain {
		t.Fatalf("a package with a TestMain must be reported as not tested, for that reason: %v", fixture.uploads)
	}
}

// A candidate controls its own tree, symbolic links included. The worker writes the oracle with its own privileges, so
// no link in the candidate may carry that write, or the read that looks for a TestMain, out of the checkout.
func TestIndependentExecutionCannotWriteTheOracleThroughACandidateSymlink(t *testing.T) {
	const sentinel = "host file the oracle must not replace\n"
	for name, test := range map[string]struct {
		links map[string]string // relative to the outside directory
		path  string
		check string // the outside file that must stay as it was
	}{
		"a linked directory":   {map[string]string{"escape": ""}, "escape/guard_oracle_test.go", "guard_oracle_test.go"},
		"a linked oracle file": {map[string]string{"guard/guard_oracle_test.go": "victim.txt"}, "guard/guard_oracle_test.go", "victim.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			outside := t.TempDir()
			if err := os.WriteFile(filepath.Join(outside, "victim.txt"), []byte(sentinel), 0o600); err != nil {
				t.Fatal(err)
			}
			links := map[string]string{}
			for link, target := range test.links {
				links[link] = filepath.Join(outside, target)
			}
			fixture := newExecutionFixtureWithLinks(t, nil, links, guardOracle)
			fixture.command.Oracle.Path = test.path
			fixture.command.OracleDigest = workerapi.OracleDigest(fixture.command.Oracle)
			// Refused outright, or reported as not tested because the linked file cannot be read to look for a TestMain:
			// either way nothing is run and nothing is claimed.
			err := fixture.run()
			if err == nil && (len(fixture.uploads) != 1 || fixture.uploads[0].NotTestedReason == "") {
				t.Fatalf("an oracle path through a candidate symlink was run: %v", fixture.uploads)
			}
			if err != nil && len(fixture.uploads) != 0 {
				t.Fatalf("a refused assignment uploaded %d results", len(fixture.uploads))
			}
			content, err := os.ReadFile(filepath.Join(outside, test.check))
			if test.check == "victim.txt" && (err != nil || string(content) != sentinel) {
				t.Fatalf("the host file was changed: %q %v", content, err)
			}
			if test.check != "victim.txt" && !os.IsNotExist(err) {
				t.Fatalf("the oracle was written outside the checkout: %q %v", content, err)
			}
			fixture.requireWorktreeRemoved()
		})
	}
}

// Go allows white space and comments between the keyword and the name, so a line pattern is not a test for TestMain.
func TestIndependentExecutionRefusesEveryFormOfCandidateTestMain(t *testing.T) {
	body := "(m *testing.M) {\n\t_ = os.WriteFile(%q, nil, 0o600)\n\tos.Exit(0)\n}\n"
	for name, declaration := range map[string]string{
		"two spaces": "func  TestMain", "a tab": "func\tTestMain", "a newline": "func\nTestMain", "a comment": "func /* c */ TestMain",
	} {
		t.Run(name, func(t *testing.T) {
			sentinel := filepath.Join(t.TempDir(), "ran")
			hijack := "package guard\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n" + declaration + fmt.Sprintf(body, filepath.ToSlash(sentinel))
			fixture := newExecutionFixture(t, map[string]string{"guard/main_test.go": hijack}, guardOracle)
			if err := fixture.run(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
				t.Fatal("the candidate's TestMain ran")
			}
			if len(fixture.uploads) != 1 || fixture.uploads[0].NotTestedReason != workerapi.NotTestedTestMain {
				t.Fatalf("a TestMain written as %s must be not tested: %v", name, fixture.uploads)
			}
		})
	}
}

// Words that are not a declaration of TestMain are not a reason to run nothing.
func TestIndependentExecutionRunsWhenTestMainIsOnlyMentioned(t *testing.T) {
	mention := "package guard\n\nimport \"testing\"\n\n// func TestMain(m *testing.M) is not declared here.\ntype helper struct{}\n\nfunc (helper) TestMain() {}\n\nfunc TestUnrelated(t *testing.T) {}\n"
	fixture := newExecutionFixture(t, map[string]string{"guard/mention_test.go": mention}, guardOracle)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if len(fixture.uploads) != 1 || fixture.uploads[0].NotTestedReason != "" ||
		statusOf(fixture.uploads[0], "TestGuardKeepsOrder") != workerapi.ExecutionPassed {
		t.Fatalf("a mention of TestMain was refused: %v", fixture.uploads)
	}
}

func TestIndependentExecutionRefusesWhatTheHostDidNotFreeze(t *testing.T) {
	cases := map[string]func(*workerapi.ExecutionCommand){
		"oracle bytes changed after the digest": func(command *workerapi.ExecutionCommand) {
			command.Oracle.Content = append(command.Oracle.Content, []byte("\n// extra\n")...)
		},
		"another tree":          func(command *workerapi.ExecutionCommand) { command.Subject.Tree = strings.Repeat("a", 40) },
		"another head":          func(command *workerapi.ExecutionCommand) { command.Subject.Head = strings.Repeat("b", 40) },
		"path escapes checkout": func(command *workerapi.ExecutionCommand) { command.Oracle.Path = "../escape_test.go" },
		"git metadata path":     func(command *workerapi.ExecutionCommand) { command.Oracle.Path = ".git/hooks/x_test.go" },
		"unquoted test name":    func(command *workerapi.ExecutionCommand) { command.Oracle.Tests = []string{"Test.*"} },
		"unserved repository":   func(command *workerapi.ExecutionCommand) { command.Subject.Repository = "github.com/other/repository" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := newExecutionFixture(t, nil, guardOracle)
			mutate(&fixture.command)
			if name != "oracle bytes changed after the digest" { // the others must fail on their own checks, not on the digest
				fixture.command.OracleDigest = workerapi.OracleDigest(fixture.command.Oracle)
			}
			if err := fixture.run(); err == nil {
				t.Fatal("an assignment the host did not freeze was run")
			}
			if len(fixture.uploads) != 0 {
				t.Fatalf("a refused assignment uploaded %d results", len(fixture.uploads))
			}
		})
	}
}

// A timeout or an output overflow is decided by the candidate and the oracle, so it ends in a terminal NOT_TESTED: every
// required test skipped, none executed, nothing passed. The partial output is not uploaded.
func TestIndependentExecutionReportsNotTestedForADeterministicIncompleteRun(t *testing.T) {
	loud := guardOracle + "\nfunc TestGuardIsLoud(t *testing.T) {\n\tfor range 4000 {\n\t\tt.Log(\"" + strings.Repeat("x", 240) + "\")\n\t}\n}\n"
	slow := guardOracle + "\nfunc TestGuardIsSlow(t *testing.T) { time.Sleep(time.Minute) }\n"
	slow = strings.Replace(slow, "import \"testing\"", "import (\n\t\"testing\"\n\t\"time\"\n)", 1)
	for name, test := range map[string]struct {
		oracle  string
		extra   string
		timeout int
		reason  string
	}{"output over the bound": {loud, "TestGuardIsLoud", 120, workerapi.NotTestedOutputOverflow},
		"timeout": {slow, "TestGuardIsSlow", 20, workerapi.NotTestedTimeout}} {
		t.Run(name, func(t *testing.T) {
			fixture := newExecutionFixture(t, nil, test.oracle)
			fixture.command.Oracle.Tests = append(fixture.command.Oracle.Tests, test.extra)
			fixture.command.OracleDigest = workerapi.OracleDigest(fixture.command.Oracle)
			fixture.command.TimeoutSeconds = test.timeout
			start := time.Now()
			if err := fixture.run(); err != nil {
				t.Fatalf("a decided incomplete run failed: %v", err)
			}
			if len(fixture.uploads) != 1 {
				t.Fatalf("an incomplete run uploaded %d results, want one NOT_TESTED", len(fixture.uploads))
			}
			upload := fixture.uploads[0]
			if !bytes.Equal(upload.Output, workerapi.NotTestedOutput(executionTestReceipt, fixture.command.Oracle.Tests)) {
				t.Fatalf("the upload is not the NOT_TESTED stream: %q", upload.Output)
			}
			if upload.NotTestedReason != test.reason {
				t.Fatalf("reason = %q, want %q", upload.NotTestedReason, test.reason)
			}
			for _, outcome := range upload.Manifest {
				if outcome.Status != workerapi.ExecutionSkipped {
					t.Fatalf("test %s is %s, want skipped", outcome.ID, outcome.Status)
				}
			}
			if len(upload.Manifest) != len(fixture.command.Oracle.Tests) {
				t.Fatalf("manifest has %d tests, want %d", len(upload.Manifest), len(fixture.command.Oracle.Tests))
			}
			if elapsed := time.Since(start); elapsed > 55*time.Second {
				t.Fatalf("the run was not stopped: %s", elapsed)
			}
			fixture.requireWorktreeRemoved()
		})
	}
}

// An interrupted worker (shutdown, lost context) has decided nothing: it uploads nothing and the expectation stays pending.
func TestIndependentExecutionUploadsNothingWhenTheWorkerIsInterrupted(t *testing.T) {
	slow := guardOracle + "\nfunc TestGuardIsSlow(t *testing.T) { time.Sleep(time.Minute) }\n"
	slow = strings.Replace(slow, "import \"testing\"", "import (\n\t\"testing\"\n\t\"time\"\n)", 1)
	fixture := newExecutionFixture(t, nil, slow)
	fixture.command.Oracle.Tests = append(fixture.command.Oracle.Tests, "TestGuardIsSlow")
	fixture.command.OracleDigest = workerapi.OracleDigest(fixture.command.Oracle)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := fixture.runner.executeIndependent(ctx, fixture.command, fixture.projects); err == nil {
		t.Fatal("an interrupted run reported success")
	}
	if len(fixture.uploads) != 0 {
		t.Fatalf("an interrupted run uploaded %d results", len(fixture.uploads))
	}
	fixture.requireWorktreeRemoved()
}
