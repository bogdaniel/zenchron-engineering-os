package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	guardBase = "package auth\n\nfunc Allow(n int) bool {\n\treturn true\n}\n"
	// guardCandidate adds one if guard, on line 4.
	guardCandidate          = "package auth\n\nfunc Allow(n int) bool {\n\tif n > 10 {\n\t\treturn false\n\t}\n\treturn true\n}\n"
	multilineGuardBase      = "package auth\n\nfunc Allow(n int) bool {\n\tif n > 10 &&\n\t\tn < 20 {\n\t\treturn false\n\t}\n\treturn true\n}\n"
	multilineGuardCandidate = "package auth\n\nfunc Allow(n int) bool {\n\tif n > 10 &&\n\t\tn < 30 {\n\t\treturn false\n\t}\n\treturn true\n}\n"
	assertingTest           = "package auth\n\nimport \"testing\"\n\nfunc TestAllow(t *testing.T) {\n\tif Allow(11) {\n\t\tt.Fatal(\"allowed 11\")\n\t}\n}\n"
	vacuousTest             = "package auth\n\nimport \"testing\"\n\nfunc TestAllow(t *testing.T) {\n\t_ = Allow(11)\n}\n"
)

var goTest = [][]string{{"go", "test", "-count=1", "./..."}}

// guardFixture is a run worktree whose branch holds one candidate commit on top of main.
type guardFixture struct {
	checkout, commit string
	workspace        runWorkspace
	events           []string
}

// newGuardFixture commits the base files on main and the candidate files on the run branch, in a run worktree.
func newGuardFixture(t *testing.T, candidate map[string]string) *guardFixture {
	return newGuardFixtureWithBase(t, guardBase, candidate)
}

func newGuardFixtureWithBase(t *testing.T, baseSource string, candidate map[string]string) *guardFixture {
	t.Helper()
	temp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkout, worktree := filepath.Join(temp, "checkout"), filepath.Join(temp, "worktrees", verificationRunID)
	for _, directory := range []string{checkout, filepath.Dir(worktree)} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, checkout, map[string]string{"go.mod": "module probe\n\ngo 1.22\n", "auth/limit.go": baseSource})
	runGit(t, checkout, "init", "-q", "-b", "main")
	runGit(t, checkout, "config", "user.name", "Zenchron Test")
	runGit(t, checkout, "config", "user.email", "zenchron-test@example.invalid")
	runGit(t, checkout, "add", ".")
	runGit(t, checkout, "commit", "-q", "-m", "base")
	runGit(t, checkout, "worktree", "add", "-q", "-b", "run", worktree, "main")
	writeFiles(t, worktree, candidate)
	runGit(t, worktree, "add", ".")
	runGit(t, worktree, "commit", "-q", "-m", "candidate")
	if err := os.MkdirAll(runTempDirectory(worktree), 0o700); err != nil {
		t.Fatal(err)
	}
	owner, err := acquireWorktree(context.Background(), worktree, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.release)
	return &guardFixture{checkout: checkout, commit: strings.TrimSpace(runGit(t, worktree, "rev-parse", "HEAD")),
		workspace: runWorkspace{path: worktree, tempDir: runTempDirectory(worktree), owner: owner, environment: os.Environ()}}
}

func writeFiles(t *testing.T, directory string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func (fixture *guardFixture) verify(ctx context.Context, mode string, commands [][]string) (string,
	*workerapi.RiskVerification, error) {
	guard := newMutationGuard(ctx, fixture.workspace.path, mode, "main", fixture.commit)
	return verifyCandidate(ctx, fixture.checkout, workerapi.AgentRunCommand{Branch: "run", BaseBranch: "main"},
		fixture.workspace, verificationSplit{host: commands}, 5*time.Minute,
		func(_, message string) { fixture.events = append(fixture.events, message) }, guard)
}

// requireRestored fails unless the worktree holds exactly the candidate and no mutation journal.
func (fixture *guardFixture) requireRestored(t *testing.T) {
	t.Helper()
	if content, err := os.ReadFile(filepath.Join(fixture.workspace.path, "auth/limit.go")); err != nil ||
		string(content) != guardCandidate {
		t.Fatalf("the mutated file was not restored: %v\n%s", err, content)
	}
	if status := runGit(t, fixture.workspace.path, "status", "--porcelain"); status != "" {
		t.Fatalf("the worktree differs from the candidate after the guard:\n%s", status)
	}
	if _, err := os.Lstat(fixture.workspace.path + mutationJournalSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the mutation journal remains: %v", err)
	}
}

// requireGoToolchain skips where go is not on PATH; on macOS the guard's go test runs confined, elsewhere on the host.
func requireGoToolchain(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("needs the Go toolchain on PATH")
	}
}

func TestMutationGuardKillsInvertedGuard(t *testing.T) {
	requireGoToolchain(t)
	fixture := newGuardFixture(t, map[string]string{"auth/limit.go": guardCandidate, "auth/limit_test.go": assertingTest})
	status, risk, err := fixture.verify(context.Background(), workerapi.MutationGuardRequired, goTest)
	if err != nil || status != workerapi.VerificationPassed || risk == nil || risk.Guard != workerapi.GuardKilled {
		t.Fatalf("verify = %q, %+v, %v: %s", status, risk, err, strings.Join(fixture.events, "\n"))
	}
	want := []workerapi.GuardMutant{{File: "auth/limit.go", Line: 4, Killed: true}}
	if !slices.Equal(risk.Mutants, want) || risk.Commit != fixture.commit || !risk.Valid() ||
		!slices.Equal(risk.Domains, []workerapi.RiskDomain{{Name: workerapi.RiskSecurity, Path: "auth/limit.go"}}) {
		t.Fatalf("risk verification = %+v, want the security domain and mutants %v", risk, want)
	}
	fixture.requireRestored(t)
}

func TestMutationGuardSelectsChangedContinuationOfMultilineGuard(t *testing.T) {
	fixture := newGuardFixtureWithBase(t, multilineGuardBase, map[string]string{
		"auth/limit.go": multilineGuardCandidate,
	})
	guard := newMutationGuard(context.Background(), fixture.workspace.path, workerapi.MutationGuardAdvisory, "main",
		fixture.commit)
	sites, rewritten, err := guard.sites(context.Background(), fixture.workspace.path)
	if err != nil || rewritten != "" || len(sites) != 1 || sites[0].line != 4 {
		t.Fatalf("mutation sites = %+v, rewritten %q, %v; want the condition at line 4 for its changed line 5",
			sites, rewritten, err)
	}
}

func TestMutationGuardDetectsVacuousTest(t *testing.T) {
	requireGoToolchain(t)
	for mode, wantStatus := range map[string]string{workerapi.MutationGuardRequired: workerapi.VerificationFailed,
		workerapi.MutationGuardAdvisory: workerapi.VerificationPassed} {
		fixture := newGuardFixture(t, map[string]string{"auth/limit.go": guardCandidate, "auth/limit_test.go": vacuousTest})
		status, risk, err := fixture.verify(context.Background(), mode, goTest)
		if err != nil || status != wantStatus || risk == nil || risk.Guard != workerapi.GuardSurvived || !risk.Valid() {
			t.Fatalf("%s: verify = %q, %+v, %v; want %q and survived", mode, status, risk, err, wantStatus)
		}
		named := slices.ContainsFunc(fixture.events, func(event string) bool { return strings.Contains(event, "auth/limit.go:4") })
		if !named {
			t.Fatalf("%s: no event names the surviving mutant: %s", mode, strings.Join(fixture.events, "\n"))
		}
		fixture.requireRestored(t)
	}
}

func TestMutationGuardNotSelectedForLowRiskOrOff(t *testing.T) {
	documentation := newGuardFixture(t, map[string]string{"README.md": "notes\n"})
	status, risk, err := documentation.verify(context.Background(), workerapi.MutationGuardRequired, [][]string{{"true"}})
	if err != nil || status != workerapi.VerificationPassed || risk == nil || risk.Guard != workerapi.GuardNotSelected ||
		len(risk.Domains) != 0 || !risk.Valid() {
		t.Fatalf("documentation change: verify = %q, %+v, %v", status, risk, err)
	}
	off := newGuardFixture(t, map[string]string{"auth/limit.go": guardCandidate})
	status, risk, err = off.verify(context.Background(), workerapi.MutationGuardOff, [][]string{{"true"}})
	if err != nil || status != workerapi.VerificationPassed || risk == nil || risk.Guard != workerapi.GuardNotSelected ||
		len(risk.Mutants) != 0 || len(risk.Domains) == 0 || !risk.Valid() {
		t.Fatalf("mode off: verify = %q, %+v, %v", status, risk, err)
	}
}

func TestMutationGuardUnsupportedFailsRequired(t *testing.T) {
	noGuard := "package auth\n\nfunc Allow(n int) bool {\n\treturn n < 10\n}\n"
	fixture := newGuardFixture(t, map[string]string{"auth/limit.go": noGuard})
	status, risk, err := fixture.verify(context.Background(), workerapi.MutationGuardRequired, [][]string{{"true"}})
	if err != nil || status != workerapi.VerificationFailed || risk == nil || risk.Guard != workerapi.GuardUnsupported ||
		!risk.Valid() {
		t.Fatalf("verify = %q, %+v, %v; want failed and unsupported", status, risk, err)
	}
	status, risk, err = fixture.verify(context.Background(), workerapi.MutationGuardAdvisory, [][]string{{"true"}})
	if err != nil || status != workerapi.VerificationPassed || risk == nil || risk.Guard != workerapi.GuardUnsupported {
		t.Fatalf("advisory: verify = %q, %+v, %v; want passed and unsupported", status, risk, err)
	}
}

func TestMutationGuardRestoresAfterCancellation(t *testing.T) {
	fixture := newGuardFixture(t, map[string]string{"auth/limit.go": guardCandidate})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		risk *workerapi.RiskVerification
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		// The mutant's verification blocks until cancelled; the candidate's own passes at once.
		_, risk, err := fixture.verify(ctx, workerapi.MutationGuardRequired,
			[][]string{{"sh", "-c", "if grep -q '!(n' auth/limit.go; then sleep 60; fi"}})
		done <- outcome{risk, err}
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Lstat(fixture.workspace.path + mutationJournalSuffix); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the guard never started a mutant")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	result := <-done
	if result.err == nil || result.risk != nil {
		t.Fatalf("a cancelled guard = %+v, %v; want an error and no evidence", result.risk, result.err)
	}
	fixture.requireRestored(t)
}

func TestMutationGuardRefusesSymlinkSite(t *testing.T) {
	fixture := newGuardFixture(t, map[string]string{"README.md": "notes\n"})
	outside := filepath.Join(filepath.Dir(fixture.checkout), "outside.go")
	writeFiles(t, filepath.Dir(outside), map[string]string{"outside.go": guardCandidate})
	if err := os.Symlink(outside, filepath.Join(fixture.workspace.path, "auth/link.go")); err != nil {
		t.Fatal(err)
	}
	runGit(t, fixture.workspace.path, "add", ".")
	runGit(t, fixture.workspace.path, "commit", "-q", "-m", "link")
	fixture.commit = strings.TrimSpace(runGit(t, fixture.workspace.path, "rev-parse", "HEAD"))
	_, risk, err := fixture.verify(context.Background(), workerapi.MutationGuardAdvisory, [][]string{{"true"}})
	if err != nil || risk == nil || risk.Guard != workerapi.GuardUnsupported || len(risk.Mutants) != 0 {
		t.Fatalf("verify = %+v, %v; want unsupported with no mutant", risk, err)
	}
	if content, err := os.ReadFile(outside); err != nil || string(content) != guardCandidate {
		t.Fatalf("the guard wrote through a symlink: %v\n%s", err, content)
	}
}

func TestMutationGuardUnreadableChangeIsUnknown(t *testing.T) {
	fixture := newGuardFixture(t, map[string]string{"README.md": "notes\n"})
	guard := newMutationGuard(context.Background(), fixture.workspace.path, workerapi.MutationGuardAdvisory, "missing-base",
		fixture.commit)
	if !slices.Equal(guard.domains, []workerapi.RiskDomain{{Name: workerapi.RiskUnknown}}) {
		t.Fatalf("an unreadable change has domains %v, want unknown", guard.domains)
	}
}

func TestPrepareWorktreeRecoversInterruptedMutation(t *testing.T) {
	fixture := newGuardFixture(t, map[string]string{"auth/limit.go": guardCandidate})
	fixture.workspace.owner.release()
	worktree := fixture.workspace.path
	writeFiles(t, worktree, map[string]string{"auth/limit.go": strings.Replace(guardCandidate, "n > 10", "!(n > 10)", 1)})
	if err := os.WriteFile(worktree+mutationJournalSuffix, []byte("auth/limit.go"), 0o600); err != nil {
		t.Fatal(err)
	}
	project := projectAt(fixture.checkout, workerTestID)
	if err := prepareWorktree(context.Background(), filepath.Dir(worktree), project, verificationRunID, "run", "main", "",
		""); err != nil {
		t.Fatalf("prepareWorktree() = %v", err)
	}
	fixture.requireRestored(t)
	commit, err := commitAgentRunChanges(context.Background(), worktree, "main", verificationRunID, 2)
	if err != nil || commit != fixture.commit {
		t.Fatalf("the next attempt committed %q, %v; want the candidate %s unchanged", commit, err, fixture.commit)
	}
	// A journal naming a path outside the worktree is refused, never followed.
	if err := os.WriteFile(worktree+mutationJournalSuffix, []byte("../outside.go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepareWorktree(context.Background(), filepath.Dir(worktree), project, verificationRunID, "run", "main", "",
		""); err == nil {
		t.Fatal("prepareWorktree() followed a journal outside the worktree")
	}
}

// #1024: a changed Go file whose path the record cannot carry is classified and its record stays valid, in every mode;
// it is no mutation site, since a mutant must name its file.
func TestMutationGuardRecordStaysValidForLongPaths(t *testing.T) {
	long := "auth/" + strings.Repeat("a", 100) + "/" + strings.Repeat("b", 100) + "/" + strings.Repeat("c", 100) + "/limit.go"
	for _, mode := range []string{workerapi.MutationGuardOff, workerapi.MutationGuardRequired} {
		fixture := newGuardFixture(t, map[string]string{long: guardCandidate})
		_, risk, err := fixture.verify(context.Background(), mode, [][]string{{"true"}})
		if err != nil || risk == nil || !risk.Valid() || len(risk.Mutants) != 0 ||
			!slices.Equal(risk.Domains, []workerapi.RiskDomain{{Name: workerapi.RiskSecurity}}) {
			t.Fatalf("%s: verify = %+v, %v; want a valid record with the security domain and no mutants", mode, risk, err)
		}
	}
}

// #1024: the guard mutates the committed bytes only; a verify command that rewrote a changed file leaves it unsupported
// rather than labelling evidence about other bytes with the commit.
func TestMutationGuardBindsToTheCommittedSource(t *testing.T) {
	fixture := newGuardFixture(t, map[string]string{"auth/limit.go": guardCandidate})
	rewrite := [][]string{{"sh", "-c", "printf '\\n' >> auth/limit.go"}}
	status, risk, err := fixture.verify(context.Background(), workerapi.MutationGuardRequired, rewrite)
	if err != nil || status != workerapi.VerificationFailed || risk == nil || risk.Guard != workerapi.GuardUnsupported ||
		len(risk.Mutants) != 0 || !strings.Contains(risk.Reason, "auth/limit.go") || !risk.Valid() {
		t.Fatalf("verify = %q, %+v, %v; want failed and unsupported naming auth/limit.go", status, risk, err)
	}
}
