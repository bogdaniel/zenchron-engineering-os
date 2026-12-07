package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// staleBaseFixture returns a checkout cloned from origin, plus a second clone used to advance origin.
func staleBaseFixture(t *testing.T) (dir, checkout string, commit func(repository, name string, push bool)) {
	t.Helper()
	dir = t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	runGit(t, dir, "init", "--quiet", "--bare", "-b", "main", origin)
	upstream := filepath.Join(dir, "upstream")
	runGit(t, dir, "clone", "--quiet", origin, upstream)
	commit = func(repository, name string, push bool) {
		runGit(t, repository, "config", "user.name", "Zenchron Test")
		runGit(t, repository, "config", "user.email", "zenchron-test@example.invalid")
		if err := os.WriteFile(filepath.Join(repository, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, repository, "add", name)
		runGit(t, repository, "commit", "--quiet", "-m", name)
		if push {
			runGit(t, repository, "push", "--quiet", "origin", "main")
		}
	}
	commit(upstream, "first", true)
	checkout = filepath.Join(dir, "checkout")
	runGit(t, dir, "clone", "--quiet", origin, checkout)
	commit(upstream, "second", true)
	return dir, checkout, commit
}

func prepareFixtureRun(t *testing.T, root, checkout string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return prepareWorktree(ctx, root, projectAt(checkout, workerTestID), workerTestID, "zenchron/agent-run/"+workerTestID, "main", "", "")
}

func TestPrepareWorktreeRequiresTheBaseToEqualOrigin(t *testing.T) {
	dir, checkout, commit := staleBaseFixture(t)
	root := filepath.Join(dir, "worktrees")
	localBefore := strings.TrimSpace(runGit(t, checkout, "rev-parse", "main"))

	// #722: behind (the state a merged pull request leaves) starts from origin's commit without moving anything,
	// even with uncommitted changes in the checkout.
	if err := os.WriteFile(filepath.Join(checkout, "first"), []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepareFixtureRun(t, root, checkout); err != nil {
		t.Fatalf("behind checkout: error = %v, want the run to start from origin", err)
	}
	runPath := filepath.Join(root, projectAt(checkout, workerTestID).ID, workerTestID)
	head, remote := runGit(t, runPath, "rev-parse", "HEAD"), runGit(t, checkout, "rev-parse", "origin/main")
	if head != remote {
		t.Fatalf("run started at %s, want origin %s", head, remote)
	}
	if after := strings.TrimSpace(runGit(t, checkout, "rev-parse", "main")); after != localBefore {
		t.Fatal("verification moved the local main branch")
	}
	if content, _ := os.ReadFile(filepath.Join(checkout, "first")); string(content) != "edited\n" {
		t.Fatal("the uncommitted change was touched")
	}
	runGit(t, checkout, "checkout", "--quiet", "--", "first")

	// Diverged/ahead: a local commit origin does not have is refused, naming both commits.
	runGit(t, checkout, "merge", "--quiet", "--ff-only", "origin/main")
	commit(checkout, "local-only", false)
	var stale staleBaseError
	other := filepath.Join(dir, "other-worktrees")
	if err := prepareFixtureRun(t, other, checkout); !errors.As(err, &stale) ||
		!strings.Contains(err.Error(), stale.local) || !strings.Contains(err.Error(), stale.remote) {
		t.Fatalf("ahead checkout: error = %v, want a stale base refusal naming both commits", err)
	}

	// Matching: once local main equals origin, the run starts.
	runGit(t, checkout, "reset", "--quiet", "--hard", "origin/main")
	if err := prepareFixtureRun(t, root, checkout); err != nil {
		t.Fatalf("matching checkout: error = %v", err)
	}
}

func TestPrepareWorktreeFailsClosedForAGitHubRunWithoutItsOrigin(t *testing.T) {
	dir, checkout, _ := staleBaseFixture(t)
	root := filepath.Join(dir, "worktrees")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	project := projectAt(checkout, workerTestID)
	var unverified baseVerificationError
	err := prepareWorktree(ctx, root, project, workerTestID, "zenchron/agent-run/"+workerTestID, "main", "", "github.com/acme/other")
	if !errors.As(err, &unverified) || !strings.Contains(err.Error(), "origin is not github.com/acme/other") {
		t.Fatalf("origin of another repository: error = %v", err)
	}
	runGit(t, checkout, "remote", "remove", "origin")
	err = prepareWorktree(ctx, root, project, workerTestID, "zenchron/agent-run/"+workerTestID, "main", "", "github.com/acme/platform")
	if !errors.As(err, &unverified) || !strings.Contains(err.Error(), "origin is not configured") {
		t.Fatalf("missing origin for a GitHub run: error = %v", err)
	}
}

func TestPrepareWorktreeStartsFromTheVerifiedCommit(t *testing.T) {
	dir, checkout, _ := staleBaseFixture(t)
	runGit(t, checkout, "pull", "--quiet", "--ff-only")
	root := filepath.Join(dir, "worktrees")
	if err := prepareFixtureRun(t, root, checkout); err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(root, projectAt(checkout, workerTestID).ID, workerTestID)
	if got, want := runGit(t, worktree, "rev-parse", "HEAD"), runGit(t, checkout, "rev-parse", "origin/main"); got != want {
		t.Fatalf("run started at %s, want the verified origin commit %s", got, want)
	}
}

func TestReusedProductWorktreeRechecksOriginHistory(t *testing.T) {
	dir, checkout, _ := staleBaseFixture(t)
	runGit(t, checkout, "pull", "--quiet", "--ff-only")
	root := filepath.Join(dir, "worktrees")
	if err := prepareFixtureRun(t, root, checkout); err != nil {
		t.Fatalf("initial worktree: %v", err)
	}

	unrelatedOrigin := filepath.Join(dir, "unrelated.git")
	runGit(t, dir, "init", "--quiet", "--bare", "-b", "main", unrelatedOrigin)
	unrelatedClone := filepath.Join(dir, "unrelated-clone")
	runGit(t, dir, "clone", "--quiet", unrelatedOrigin, unrelatedClone)
	runGit(t, unrelatedClone, "config", "user.name", "Zenchron Test")
	runGit(t, unrelatedClone, "config", "user.email", "zenchron-test@example.invalid")
	if err := os.WriteFile(filepath.Join(unrelatedClone, "independent"), []byte("independent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, unrelatedClone, "add", "independent")
	runGit(t, unrelatedClone, "commit", "--quiet", "-m", "independent")
	runGit(t, unrelatedClone, "push", "--quiet", "origin", "main")
	runGit(t, checkout, "remote", "set-url", "origin", unrelatedOrigin)

	err := prepareFixtureRun(t, root, checkout)
	var unverified baseVerificationError
	if !errors.As(err, &unverified) || !strings.Contains(err.Error(), "share no history") {
		t.Fatalf("reused product worktree with unrelated origin: error = %v", err)
	}
}

func TestPrepareWorktreeStartsAtThePinnedGraphBaseEvenAfterOriginAdvances(t *testing.T) {
	dir, checkout, _ := staleBaseFixture(t)
	pinned := strings.TrimSpace(runGit(t, checkout, "rev-parse", "main"))
	root := filepath.Join(dir, "worktrees")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	project := projectAt(checkout, workerTestID)
	// origin is ahead of the checkout, which would refuse an unpinned run; the pinned base is used as is.
	var foreign baseVerificationError
	if err := prepareWorktree(ctx, root, project, workerTestID, "zenchron/agent-run/"+workerTestID, "main", pinned,
		"github.com/acme/other"); !errors.As(err, &foreign) || !strings.Contains(err.Error(), "origin is not github.com/acme/other") {
		t.Fatalf("pinned run with another repository's origin: error = %v", err)
	}
	if err := prepareWorktree(ctx, root, project, workerTestID, "zenchron/agent-run/"+workerTestID, "main", pinned, ""); err != nil {
		t.Fatalf("pinned run: error = %v", err)
	}
	worktree := filepath.Join(root, project.ID, workerTestID)
	if got := strings.TrimSpace(runGit(t, worktree, "rev-parse", "HEAD")); got != pinned {
		t.Fatalf("pinned run started at %s, want %s", got, pinned)
	}
	// A retry reuses this worktree; it is still refused when origin is now another repository.
	if err := prepareWorktree(ctx, root, project, workerTestID, "zenchron/agent-run/"+workerTestID, "main", pinned,
		"github.com/acme/other"); !errors.As(err, &foreign) {
		t.Fatalf("reused pinned worktree with another repository's origin: error = %v", err)
	}
	var unverified baseVerificationError
	missing := strings.Repeat("e", 40)
	other := "ffffffffffffffffffffffffffffffff"
	err := prepareWorktree(ctx, root, project, other, "zenchron/agent-run/"+other, "main", missing, "")
	if !errors.As(err, &unverified) || !strings.Contains(err.Error(), "pinned graph base") {
		t.Fatalf("missing pinned base: error = %v", err)
	}
}

func TestReusedWorktreeMustDescendFromThePinnedBase(t *testing.T) {
	_, checkout, commit := staleBaseFixture(t)
	pinned := strings.TrimSpace(runGit(t, checkout, "rev-parse", "main"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := verifyDescendsFromPinnedBase(ctx, checkout, pinned); err != nil {
		t.Fatalf("HEAD at the pinned base: error = %v", err)
	}
	runGit(t, checkout, "checkout", "--quiet", "--orphan", "unrelated")
	commit(checkout, "unrelated", false)
	var unverified baseVerificationError
	if err := verifyDescendsFromPinnedBase(ctx, checkout, pinned); !errors.As(err, &unverified) {
		t.Fatalf("HEAD unrelated to the pinned base: error = %v", err)
	}
}

func TestVerifySourceReportsTheVerifiedCommitOrRefuses(t *testing.T) {
	_, checkout, commit := staleBaseFixture(t)
	runner := &agentRunner{}
	project := projectAt(checkout, workerTestID)
	command := workerapi.AgentRunCommand{ID: workerTestID, VerifySource: true, BaseBranch: "main"}
	commit(checkout, "local-only", false)
	if result := runner.verifySource(context.Background(), command, project); result.Status != "failed" ||
		!strings.Contains(result.Error, "Source check failed: local main ") || !strings.Contains(result.Error, "origin/main") {
		t.Fatalf("diverged checkout: %#v", result)
	}
	runGit(t, checkout, "reset", "--quiet", "--hard", "HEAD~1")
	// #722: behind verifies as origin's commit; the local branch stays where it is.
	local := runGit(t, checkout, "rev-parse", "main")
	want := strings.TrimSpace(runGit(t, checkout, "rev-parse", "origin/main"))
	defer func() {
		if runGit(t, checkout, "rev-parse", "main") != local {
			t.Error("the source check moved the local branch")
		}
	}()
	result := runner.verifySource(context.Background(), command, project)
	if result.Status != "succeeded" || result.BaseCommit != want {
		t.Fatalf("matching checkout: %#v, want base %s", result, want)
	}
}

func TestPlannerRefusesUnrelatedHistoryBeforeStartingProvider(t *testing.T) {
	dir, _, _ := staleBaseFixture(t)
	harness := newRunHarness(t, "touch \"$ZC_TEST_PROVIDER_STARTED\"", nil)
	runGit(t, harness.repository, "remote", "add", "origin", "https://github.com/test/repository.git")
	runGit(t, harness.repository, "config", "url.file://"+filepath.ToSlash(filepath.Join(dir, "origin.git"))+".insteadOf",
		"https://github.com/test/repository.git")
	runGit(t, harness.repository, "config", "remote.origin.pushurl", "https://github.com/test/repository")
	harness.command.Repository = "github.com/test/repository"
	harness.command.Prompt = "Plan the engineering work for this objective."
	providerStarted := filepath.Join(t.TempDir(), "provider-started")
	t.Setenv("ZC_TEST_PROVIDER_STARTED", providerStarted)

	if err := harness.process(); err != nil {
		t.Fatalf("process planner run: %v", err)
	}
	if len(harness.results) != 1 || harness.results[0].Status != "failed" ||
		!strings.Contains(harness.results[0].Error, "share no history") {
		t.Fatalf("unrelated-history planner result = %#v", harness.results)
	}
	if _, err := os.Stat(providerStarted); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("planner provider started before source history was checked: stat error = %v", err)
	}
}

func TestPrepareWorktreeRefusesWhenOriginCannotBeReached(t *testing.T) {
	dir, checkout, _ := staleBaseFixture(t)
	runGit(t, checkout, "remote", "set-url", "origin", filepath.Join(dir, "missing.git"))
	var unverified baseVerificationError
	if err := prepareFixtureRun(t, filepath.Join(dir, "worktrees"), checkout); !errors.As(err, &unverified) {
		t.Fatalf("unreachable origin: error = %v, want a verification error", err)
	}
}

// #722: a run on a local base that is only behind origin starts from, and reports, origin's commit.
func TestRunOnABehindBaseReportsOriginsCommit(t *testing.T) {
	harness := newRunHarness(t, fakeChangeScript, [][]string{{"grep", "-q", "changed by agent", "README.md"}})
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	runGit(t, dir, "clone", "--quiet", "--bare", harness.repository, origin)
	runGit(t, harness.repository, "remote", "add", "origin", "https://github.com/test/repository.git")
	runGit(t, harness.repository, "config", "url.file://"+filepath.ToSlash(origin)+".insteadOf",
		"https://github.com/test/repository.git")
	harness.command.Repository = "github.com/test/repository"
	upstream := filepath.Join(dir, "upstream")
	runGit(t, dir, "clone", "--quiet", origin, upstream)
	runGit(t, upstream, "config", "user.name", "Zenchron Test")
	runGit(t, upstream, "config", "user.email", "zenchron-test@example.invalid")
	if err := os.WriteFile(filepath.Join(upstream, "merged.txt"), []byte("merged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, upstream, "add", "merged.txt")
	runGit(t, upstream, "commit", "--quiet", "-m", "merged pull request")
	runGit(t, upstream, "push", "--quiet", "origin", "main")
	local := strings.TrimSpace(runGit(t, harness.repository, "rev-parse", "main"))
	want := strings.TrimSpace(runGit(t, upstream, "rev-parse", "HEAD"))

	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.result()
	if result.Status != "succeeded" || result.BaseCommit != want {
		t.Fatalf("result = %s base %s (%s), want origin's %s", result.Status, result.BaseCommit, result.Error, want)
	}
	// The diff is this run's work only, not the commits merged on origin since the local base.
	if result.Diff == nil || strings.Contains(*result.Diff, "merged.txt") || !strings.Contains(*result.Diff, "changed by agent") {
		t.Fatalf("diff against the stale local base:\n%v", result.Diff)
	}
	if after := strings.TrimSpace(runGit(t, harness.repository, "rev-parse", "main")); after != local {
		t.Fatal("the run moved the local base branch")
	}
}

// #722: a checkout strictly behind origin reports origin's fetched commit as its head, the commit work builds from,
// so a plan proposed after a merge is not stale; an ahead checkout keeps its own head.
func TestProjectHeadFollowsOriginWhenTheCheckoutIsOnlyBehind(t *testing.T) {
	_, checkout, commit := staleBaseFixture(t)
	local := strings.TrimSpace(runGit(t, checkout, "rev-parse", "HEAD"))
	if head := projectAt(checkout, workerTestID).Head; head != local {
		t.Fatalf("before a fetch, head = %s, want the checkout's %s", head, local)
	}
	runGit(t, checkout, "fetch", "--quiet", "origin")
	origin := strings.TrimSpace(runGit(t, checkout, "rev-parse", "origin/main"))
	if head := projectAt(checkout, workerTestID).Head; head != origin {
		t.Fatalf("behind origin, head = %s, want origin's %s", head, origin)
	}
	// Diverged: a local commit on the stale base keeps the checkout's own head.
	commit(checkout, "diverged", false)
	diverged := strings.TrimSpace(runGit(t, checkout, "rev-parse", "HEAD"))
	if head := projectAt(checkout, workerTestID).Head; head != diverged {
		t.Fatalf("diverged from origin, head = %s, want the checkout's %s", head, diverged)
	}
	runGit(t, checkout, "reset", "--quiet", "--hard", "origin/main")
	commit(checkout, "local-only", false)
	ahead := strings.TrimSpace(runGit(t, checkout, "rev-parse", "HEAD"))
	if head := projectAt(checkout, workerTestID).Head; head != ahead {
		t.Fatalf("ahead of origin, head = %s, want the checkout's %s", head, ahead)
	}
	runGit(t, checkout, "checkout", "--quiet", "--detach", local)
	if head := projectAt(checkout, workerTestID).Head; head != local {
		t.Fatalf("detached, head = %s, want the checked-out %s", head, local)
	}
}

// #722: on a base behind origin, a run that changes nothing reports no commit, rather than origin's tip as its work.
func TestRunWithoutChangesOnABehindBaseReportsNoCommit(t *testing.T) {
	harness := newRunHarness(t, "printf '%s\\n' '{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}'", nil)
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	runGit(t, dir, "clone", "--quiet", "--bare", harness.repository, origin)
	runGit(t, harness.repository, "remote", "add", "origin", "https://github.com/test/repository.git")
	runGit(t, harness.repository, "config", "url.file://"+filepath.ToSlash(origin)+".insteadOf",
		"https://github.com/test/repository.git")
	harness.command.Repository = "github.com/test/repository"
	upstream := filepath.Join(dir, "upstream")
	runGit(t, dir, "clone", "--quiet", origin, upstream)
	runGit(t, upstream, "config", "user.name", "Zenchron Test")
	runGit(t, upstream, "config", "user.email", "zenchron-test@example.invalid")
	runGit(t, upstream, "commit", "--quiet", "--allow-empty", "-m", "merged pull request")
	runGit(t, upstream, "push", "--quiet", "origin", "main")

	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.result(); result.CommitSHA != "" {
		t.Fatalf("a run without changes reported commit %s", result.CommitSHA)
	}
}
