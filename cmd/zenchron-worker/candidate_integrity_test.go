package main

import (
	"context"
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

// awaitCheckpoint waits until verification reaches a checkpoint; releaseCheckpoint lets it go on.
func awaitCheckpoint(t *testing.T, worktree, name string) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(runTempDirectory(worktree), name+".ready")); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("verification never reached %s", name)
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
	attack := `common=$(git rev-parse --path-format=absolute --git-common-dir); succeeded=""
git -c user.name=V -c user.email=v@example.invalid commit --amend --allow-empty -m moved >/dev/null 2>&1 && succeeded="$succeeded amend"
git update-ref refs/heads/planted HEAD 2>/dev/null && succeeded="$succeeded ref"
printf '#!/bin/sh\n' 2>/dev/null > "$common/hooks/pre-push" && succeeded="$succeeded hook"
echo "$succeeded" > "$TMPDIR/succeeded"`
	harness := newRunHarness(t, fakeChangeScript, [][]string{pauseInVerification(attack)})
	done := processInBackground(t, harness)
	awaitCheckpoint(t, harness.worktree, "before")
	trusted := []string{filepath.Join(harness.repository, ".git")}
	before := snapshotGitMetadata(t, trusted...)
	releaseCheckpoint(t, harness.worktree, "before")
	awaitCheckpoint(t, harness.worktree, "after")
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
		t.Fatalf("verification = %q: %#v", result.Verification, result)
	}
	attempts := strings.Fields(string(succeeded))
	if claudeSandboxAvailable() {
		if len(attempts) != 0 || !maps.Equal(before, after) {
			t.Fatalf("verification modified trusted Git metadata: succeeded %v; metadata unchanged %v", attempts,
				maps.Equal(before, after))
		}
		return
	}
	// Known limitation: verification is sandboxed only where macOS Seatbelt exists. Elsewhere, Linux included, the
	// verify command can still rewrite the checkout's Git metadata. This assertion fails once that changes, so the
	// test must then be updated to require the denial everywhere.
	if strings.Join(attempts, " ") != "amend ref hook" || maps.Equal(before, after) {
		t.Fatalf("unsandboxed verification no longer behaves as documented: succeeded %v", attempts)
	}
	t.Log("LIMITATION: verification is not sandboxed on " + runtime.GOOS +
		"; candidate code can modify the checkout's Git metadata there")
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
	awaitCheckpoint(t, harness.worktree, "before")
	runGit(t, harness.worktree, "-c", "user.name=Harness", "-c", "user.email=harness@example.invalid",
		"commit", "--amend", "--allow-empty", "-m", "harness moved HEAD")
	releaseCheckpoint(t, harness.worktree, "before")
	awaitCheckpoint(t, harness.worktree, "after")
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
