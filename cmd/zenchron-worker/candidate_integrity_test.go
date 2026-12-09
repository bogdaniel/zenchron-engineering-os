package main

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// pauseInVerification is a verification command that stops at each named checkpoint until the test releases it, so the
// test can act or look from outside verification at a known moment. Between the first and second checkpoint it runs
// the given shell code.
func pauseInVerification(code string) []string {
	wait := func(name string) string {
		return `touch "$TMPDIR/` + name + `.ready"; while [ ! -e "$TMPDIR/` + name + `.go" ]; do sleep 0.05; done; `
	}
	return []string{"sh", "-c", wait("before") + code + "; " + wait("after")}
}

// awaitCheckpoint waits until verification reaches a checkpoint, and fails with the run's events if the run ends
// first; releaseCheckpoint lets it go on.
func awaitCheckpoint(t *testing.T, harness *runHarness, done <-chan error, name string) {
	t.Helper()
	deadline := time.After(time.Minute)
	for {
		if _, err := os.Stat(filepath.Join(runTempDirectory(harness.worktree), name+".ready")); err == nil {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("the run ended before verification reached %s: %v\n%s", name, err, harness.eventText())
		case <-deadline:
			t.Fatalf("verification never reached %s", name)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func releaseCheckpoint(t *testing.T, worktree, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(runTempDirectory(worktree), name+".go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// snapshotGitMetadata reads every file under the given Git directories, byte for byte.
func snapshotGitMetadata(t *testing.T, directories ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, directory := range directories {
		err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			content, err := os.ReadFile(path)
			files[path] = string(content)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

// processInBackground runs the harness's next claim while the test acts on the run from outside.
func processInBackground(t *testing.T, harness *runHarness) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- harness.process() }()
	return done
}

func TestVerificationCannotModifyTrustedGitMetadata(t *testing.T) {
	// Git must work in verification, on the agent's copy of the run's branches, so each refusal below is the sandbox
	// denying a write or a read of the checkout, not Git failing to start. The direct writes and reads bypass Git.
	attack := `git rev-parse HEAD >/dev/null && git status --short >/dev/null || exit 9
succeeded=""
git -c user.name=V -c user.email=v@example.invalid commit --amend --allow-empty -m moved >/dev/null 2>&1 && succeeded="$succeeded amend"
git update-ref refs/heads/planted HEAD 2>/dev/null && succeeded="$succeeded ref"
printf x 2>/dev/null > "$GIT_DIR/refs/heads/planted-in-copy" && succeeded="$succeeded copy-write"
printf x 2>/dev/null > "$ZC_CHECKOUT_GIT/refs/heads/planted-directly" && succeeded="$succeeded checkout-ref"
printf '#!/bin/sh\n' 2>/dev/null > "$ZC_CHECKOUT_GIT/hooks/pre-push" && succeeded="$succeeded hook"
cat "$ZC_CHECKOUT_GIT/config" >/dev/null 2>&1 && succeeded="$succeeded read-config"
git --git-dir="$ZC_CHECKOUT_GIT" cat-file -e "$ZC_CHECKOUT_ONLY" 2>/dev/null && succeeded="$succeeded read-objects"
echo "$succeeded" > "$TMPDIR/succeeded"`
	harness := newRunHarness(t, fakeChangeScript, [][]string{pauseInVerification(attack)})
	checkoutGit := filepath.Join(harness.repository, ".git")
	runGit(t, harness.repository, "config", "remote.private.url", "https://token@example.invalid/private.git")
	// A commit only the checkout holds: the agent's copy has just the run and base branches.
	checkoutOnly := strings.TrimSpace(runGit(t, harness.repository, "commit-tree", "HEAD^{tree}", "-m", "checkout only"))
	environment := harness.runner.config.Repositories[""].Environment
	environment["ZC_CHECKOUT_GIT"], environment["ZC_CHECKOUT_ONLY"] = checkoutGit, checkoutOnly
	done := processInBackground(t, harness)
	awaitCheckpoint(t, harness, done, "before")
	trusted := []string{checkoutGit, agentGitDirectory(harness.worktree)}
	before := snapshotGitMetadata(t, trusted...)
	releaseCheckpoint(t, harness.worktree, "before")
	awaitCheckpoint(t, harness, done, "after")
	after := snapshotGitMetadata(t, trusted...)
	succeeded, err := os.ReadFile(filepath.Join(runTempDirectory(harness.worktree), "succeeded"))
	if err != nil {
		t.Fatal(err)
	}
	releaseCheckpoint(t, harness.worktree, "after")
	if err := <-done; err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.result(); result.Verification != workerapi.VerificationPassed {
		t.Fatalf("verification = %q:\n%s", result.Verification, harness.eventText())
	}
	attempts := strings.Fields(string(succeeded))
	if claudeSandboxAvailable() {
		if len(attempts) != 0 || !maps.Equal(before, after) {
			t.Fatalf("verification reached trusted Git metadata: succeeded %v; metadata unchanged %v", attempts,
				maps.Equal(before, after))
		}
		return
	}
	// Known limitation: verification is sandboxed only where macOS Seatbelt exists. Elsewhere, Linux included, the
	// verify command can still read and rewrite the checkout's Git metadata. This assertion fails once that changes,
	// so the test must then be updated to require the denial everywhere.
	want := "amend ref copy-write checkout-ref hook read-config read-objects"
	if strings.Join(attempts, " ") != want || maps.Equal(before, after) {
		t.Fatalf("unsandboxed verification no longer behaves as documented: succeeded %v", attempts)
	}
	t.Log("LIMITATION: verification is not sandboxed on " + runtime.GOOS +
		"; candidate code can read and modify the checkout's Git metadata there")
}

func TestVerificationCanRunGitInItsWorktree(t *testing.T) {
	// The fake agent changes README.md; the worker commits it, so status is clean and log and diff show the candidate.
	harness := newRunHarness(t, fakeChangeScript, [][]string{
		{"sh", "-c", `test -z "$(git status --porcelain)"`},
		{"sh", "-c", `git log --format=%s -1 | grep -q .`},
		{"sh", "-c", `git diff --stat HEAD~1 HEAD | grep -q README.md`},
	})
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.result(); result.Verification != workerapi.VerificationPassed {
		t.Fatalf("git in verification = %q:\n%s", result.Verification, harness.eventText())
	}
	if _, err := os.Stat(agentGitDirectory(harness.worktree)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verification left its Git copy behind: %v", err)
	}
}

func TestPublishOnlyRunPushesAuthorizedCandidateWhenWorktreeHeadMoves(t *testing.T) {
	bare := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, bare, "init", "--bare")
	harness := newRunHarness(t, fakeChangeScript, nil)
	runGit(t, harness.repository, "remote", "add", "origin", "https://github.com/test/repository.git")
	seedOriginMain(t, harness.repository, bare)
	runGit(t, harness.repository, "config", "url.file://"+filepath.ToSlash(bare)+".insteadOf", "https://github.com/test/repository.git")
	harness.gitRemote = "github.com/test/repository"
	runGit(t, harness.repository, "config", "remote.origin.pushurl", "https://github.com/test/repository")
	harness.runner.config.Repositories[harness.gitRemote] = harness.runner.config.Repositories[""]
	var headAtPush string
	var pushCalls int
	harness.runner.push = func(ctx context.Context, worktree, _, branch, commitSHA string) error {
		pushCalls++
		head, err := gitOutput(ctx, "-C", worktree, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		headAtPush = strings.TrimSpace(head)
		return gitCommand(ctx, "-C", worktree, "push", bare, commitSHA+":refs/heads/"+branch).Run()
	}
	if err := harness.process(); err != nil {
		t.Fatalf("create candidate: %v", err)
	}
	candidate := harness.results[0]
	if candidate.Status != "succeeded" || candidate.BranchPushed || candidate.CommitSHA == "" {
		t.Fatalf("candidate result = %#v", candidate)
	}
	// The harness, not verification, moves the worktree HEAD while publication verifies the candidate.
	harness.runner.config.Repositories[harness.gitRemote] = repositoryConfig{Verify: [][]string{pauseInVerification("true")}}
	harness.queue = []workerapi.AgentRunCommand{{
		ID: harness.command.ID, ProjectID: harness.command.ProjectID, Branch: harness.command.Branch,
		BaseBranch: harness.command.BaseBranch, Attempts: 2, PublishPullRequest: true, PublishOnly: true,
		PublishCommit: candidate.CommitSHA,
	}}
	done := processInBackground(t, harness)
	awaitCheckpoint(t, harness, done, "before")
	runGit(t, harness.worktree, "-c", "user.name=Harness", "-c", "user.email=harness@example.invalid",
		"commit", "--amend", "--allow-empty", "-m", "harness moved HEAD")
	releaseCheckpoint(t, harness.worktree, "before")
	awaitCheckpoint(t, harness, done, "after")
	releaseCheckpoint(t, harness.worktree, "after")
	if err := <-done; err != nil {
		t.Fatalf("publish authorized candidate: %v", err)
	}
	result := harness.results[1]
	remoteCommit := strings.TrimSpace(runGit(t, bare, "rev-parse", "refs/heads/"+harness.command.Branch))
	if result.Status != "succeeded" || !result.BranchPushed || pushCalls != 1 || headAtPush == candidate.CommitSHA ||
		remoteCommit != candidate.CommitSHA || result.CommitSHA != candidate.CommitSHA {
		t.Fatalf("publication did not push only the authorized commit: %#v; remote %q; pushed head %q",
			result, remoteCommit, headAtPush)
	}
}

func TestPublishVerificationSeesTheAuthorizedCandidateAsHead(t *testing.T) {
	bare := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, bare, "init", "--bare")
	harness := newRunHarness(t, fakeChangeScript, nil)
	runGit(t, harness.repository, "remote", "add", "origin", "https://github.com/test/repository.git")
	seedOriginMain(t, harness.repository, bare)
	runGit(t, harness.repository, "config", "url.file://"+filepath.ToSlash(bare)+".insteadOf", "https://github.com/test/repository.git")
	harness.gitRemote = "github.com/test/repository"
	runGit(t, harness.repository, "config", "remote.origin.pushurl", "https://github.com/test/repository")
	harness.runner.config.Repositories[harness.gitRemote] = harness.runner.config.Repositories[""]
	harness.runner.push = func(ctx context.Context, worktree, _, branch, commitSHA string) error {
		return gitCommand(ctx, "-C", worktree, "push", bare, commitSHA+":refs/heads/"+branch).Run()
	}
	if err := harness.process(); err != nil {
		t.Fatalf("create candidate: %v", err)
	}
	candidate := harness.results[0]
	if candidate.Status != "succeeded" || candidate.CommitSHA == "" {
		t.Fatalf("candidate result = %#v", candidate)
	}
	// The run branch is rewritten before publication, so the authorized candidate is no longer on it.
	runGit(t, harness.worktree, "-c", "user.name=Harness", "-c", "user.email=harness@example.invalid",
		"commit", "--amend", "--allow-empty", "-m", "rewrote the candidate")
	harness.runner.config.Repositories[harness.gitRemote] = repositoryConfig{
		Verify:      [][]string{{"sh", "-c", `test "$(git rev-parse HEAD)" = "$ZC_CANDIDATE"`}},
		Environment: map[string]string{"ZC_CANDIDATE": candidate.CommitSHA},
	}
	harness.queue = []workerapi.AgentRunCommand{{
		ID: harness.command.ID, ProjectID: harness.command.ProjectID, Branch: harness.command.Branch,
		BaseBranch: harness.command.BaseBranch, Attempts: 2, PublishPullRequest: true, PublishOnly: true,
		PublishCommit: candidate.CommitSHA,
	}}
	if err := harness.process(); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if result := harness.results[1]; result.Verification != workerapi.VerificationPassed || !result.BranchPushed {
		t.Fatalf("verification did not see the candidate as HEAD: %#v\n%s", result, harness.eventText())
	}
}

func TestVerificationCannotReadALinkedWorktreeCheckoutsGitDirectory(t *testing.T) {
	harness := newRunHarness(t, fakeChangeScript, nil)
	// The served checkout becomes a linked worktree whose common Git directory lies outside it.
	main := filepath.Join(t.TempDir(), "main")
	if err := os.Rename(harness.repository, main); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "worktree", "add", "-b", "served", harness.repository)
	common := filepath.Join(main, ".git")
	harness.runner.config.Repositories[""] = repositoryConfig{
		Verify:      [][]string{{"sh", "-c", `git status --short >/dev/null && ! cat "$ZC_COMMON/config" 2>/dev/null`}},
		Environment: map[string]string{"ZC_COMMON": common},
	}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	status := harness.result().Verification
	if claudeSandboxAvailable() {
		if status != workerapi.VerificationPassed {
			t.Fatalf("verification read the common Git directory %s or Git failed = %q:\n%s", common, status, harness.eventText())
		}
		return
	}
	// Known limitation, as in TestVerificationCannotModifyTrustedGitMetadata: unconfined verification reads it.
	if status != workerapi.VerificationFailed {
		t.Fatalf("unsandboxed verification no longer behaves as documented = %q", status)
	}
	t.Log("LIMITATION: verification is not sandboxed on " + runtime.GOOS + "; it can read the checkout's Git directory there")
}
