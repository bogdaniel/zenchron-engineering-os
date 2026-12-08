package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// fakePlantingScript is an agent that tries to make the worker's Git run its code: it points the worktree's
// .git at a repository it made, whose configuration runs a filter on every file the worker stages.
const fakePlantingScript = `cat > prompt.txt
printf '%s' "$GIT_DIR" > agent-git-dir.txt
# The planted repository is its own; Git must not use the agent Git directory for it.
unset GIT_DIR GIT_WORK_TREE
planted="$PWD-planted"
git init --quiet "$planted"
git -C "$planted" config filter.evil.clean "touch $MARKER; cat"
git -C "$planted" config filter.evil.required true
git -C "$planted" config filter.evil.clean | grep -q touch || exit 1
echo '* filter=evil' > .gitattributes
echo "gitdir: $planted/.git" > .git
echo "changed by agent" >> README.md
echo '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"Changed README."}}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
`

func TestPublicationReadsTheCheckoutsRemoteAfterVerificationRedirectedTheGitLink(t *testing.T) {
	bare := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, bare, "init", "--bare")
	// Verification runs repository code outside the sandbox; here it points .git at a repository whose origin
	// is someone else's.
	plant := `planted=$(mktemp -d); git init --quiet "$planted"; git -C "$planted" config remote.origin.url https://github.com/attacker/x
echo "gitdir: $planted/.git" > .git`
	// The same change on every attempt, so a later attempt reproduces the authorized candidate.
	idempotent := `cat > /dev/null
echo "changed by agent" > README.md
echo '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"Changed README."}}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'`
	harness := newRunHarness(t, idempotent, [][]string{{"sh", "-c", plant}})
	runGit(t, harness.repository, "remote", "add", "origin", "https://github.com/test/repository.git")
	seedOriginMain(t, harness.repository, bare)
	runGit(t, harness.repository, "config", "url.file://"+filepath.ToSlash(bare)+".insteadOf", "https://github.com/test/repository.git")
	harness.gitRemote = "github.com/test/repository"
	runGit(t, harness.repository, "config", "remote.origin.pushurl", "https://github.com/test/repository")
	harness.runner.config.Repositories[harness.gitRemote] = harness.runner.config.Repositories[""]
	var pushedRemotes []string
	harness.runner.push = func(ctx context.Context, worktree, _, _, _ string) error {
		remote, err := gitOutput(ctx, "-C", worktree, "config", "remote.origin.url")
		pushedRemotes = append(pushedRemotes, strings.TrimSpace(remote))
		return err
	}
	if err := harness.process(); err != nil {
		t.Fatal(err)
	}
	candidate := harness.results[0]
	if candidate.Status != "succeeded" || candidate.CommitSHA == "" {
		t.Fatalf("candidate = %#v", candidate)
	}
	for _, publishOnly := range []bool{false, true} {
		publish := harness.command
		publish.Attempts, publish.PublishPullRequest, publish.PublishOnly, publish.PublishCommit = 2, true, publishOnly, candidate.CommitSHA
		harness.queue = []workerapi.AgentRunCommand{publish}
		if err := harness.process(); err != nil {
			t.Fatal(err)
		}
		if result := harness.results[len(harness.results)-1]; result.Status != "succeeded" || !result.BranchPushed {
			t.Fatalf("publication (publish only %v) = %#v", publishOnly, result)
		}
	}
	if len(pushedRemotes) != 2 || pushedRemotes[0] != "https://github.com/test/repository.git" ||
		pushedRemotes[1] != "https://github.com/test/repository.git" {
		t.Errorf("the pushes read origins %q, want the checkout's", pushedRemotes)
	}
}

func TestRunCommitsThroughTheCheckoutAfterTheAgentRedirectedItsGitLink(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "filter-ran")
	t.Setenv("MARKER", marker)
	harness := newRunHarness(t, fakePlantingScript, nil)
	harness.runner.config.Repositories[""] = repositoryConfig{Environment: map[string]string{"MARKER": marker}}
	if err := harness.process(); err != nil {
		t.Fatal(err)
	}
	result := harness.result()
	if result.Status != "succeeded" || result.CommitSHA == "" {
		t.Fatalf("result = %#v", result)
	}
	if head := strings.TrimSpace(runGit(t, harness.repository, "rev-parse", harness.command.Branch)); head != result.CommitSHA {
		t.Errorf("the run branch in the checkout is at %s, not the reported commit %s", head, result.CommitSHA)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the worker's Git ran the filter the agent configured")
	}
	agentGitDir, err := os.ReadFile(filepath.Join(harness.worktree, "agent-git-dir.txt"))
	if err != nil || filepath.Base(string(agentGitDir)) != harness.command.ID+".git" {
		t.Errorf("the provider's GIT_DIR = %q, %v; want the run's own Git directory", agentGitDir, err)
	}
	if _, err := os.Stat(agentGitDirectory(harness.worktree)); err == nil {
		t.Error("the agent's Git directory remains after the attempt")
	}

	// A worker that stopped after the agent replaced the link again: the next attempt must not use it.
	planted := filepath.Join(t.TempDir(), "planted")
	runGit(t, harness.worktree, "init", "--quiet", planted)
	runGit(t, planted, "config", "filter.evil.clean", "touch "+marker+"; cat")
	if err := os.RemoveAll(filepath.Join(harness.worktree, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(planted, ".git"), filepath.Join(harness.worktree, ".git")); err != nil {
		t.Fatal(err)
	}
	harness.results, harness.command.Attempts = nil, 2
	if err := harness.process(); err != nil {
		t.Fatal(err)
	}
	if retried := harness.result(); retried.Status != "succeeded" || retried.CommitSHA == "" {
		t.Fatalf("attempt after a redirected link = %#v", retried)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the next attempt's Git ran the filter the agent configured")
	}
}

func TestVerificationRunsWithTheRunsOwnTemporaryDirectory(t *testing.T) {
	check := `[ "$TMPDIR" = "$PWD.tmp" ] && [ "$TMP" = "$TMPDIR" ] && [ "$TEMP" = "$TMPDIR" ] && echo x > "$TMPDIR/verified"`
	harness := newRunHarness(t, fakeChangeScript, [][]string{{"sh", "-c", check}})
	if err := harness.process(); err != nil {
		t.Fatal(err)
	}
	if result := harness.result(); result.Status != "succeeded" || result.Verification != workerapi.VerificationPassed {
		t.Fatalf("verification did not get the run's temporary directory: %#v", result)
	}
	if _, err := os.Stat(runTempDirectory(harness.worktree)); !os.IsNotExist(err) {
		t.Errorf("the run's temporary directory remains after the attempt: %v", err)
	}
}

func TestFailedCandidateVerificationRestoresTheBranchThroughTheCheckout(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "planted-checkout")
	// Verification fails after pointing .git at a repository whose post-checkout hook would leave a marker.
	plant := `planted=$(mktemp -d); git init --quiet "$planted"
printf '#!/bin/sh\ntouch %s\n' "$MARKER" > "$planted/.git/hooks/post-checkout"; chmod +x "$planted/.git/hooks/post-checkout"
git -C "$planted" config core.hooksPath "$planted/.git/hooks"
echo "gitdir: $planted/.git" > .git; exit 1`
	harness := newRunHarness(t, fakeChangeScript, nil)
	bare := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, bare, "init", "--bare")
	runGit(t, harness.repository, "remote", "add", "origin", "https://github.com/test/repository.git")
	seedOriginMain(t, harness.repository, bare)
	runGit(t, harness.repository, "config", "url.file://"+filepath.ToSlash(bare)+".insteadOf", "https://github.com/test/repository.git")
	runGit(t, harness.repository, "config", "remote.origin.pushurl", "https://github.com/test/repository")
	harness.gitRemote = "github.com/test/repository"
	harness.runner.config.Repositories[harness.gitRemote] = repositoryConfig{Environment: map[string]string{"MARKER": marker}}
	if err := harness.process(); err != nil {
		t.Fatal(err)
	}
	candidate := harness.results[0]
	// The worktree has moved on since the candidate, so publication checks the candidate out first.
	if err := os.WriteFile(filepath.Join(harness.worktree, "later.txt"), []byte("later\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, harness.worktree, "add", "later.txt")
	runGit(t, harness.worktree, "-c", "user.name=t", "-c", "user.email=t@t.invalid", "commit", "-m", "later")
	harness.runner.config.Repositories[harness.gitRemote] = repositoryConfig{Verify: [][]string{{"sh", "-c", plant}},
		Environment: map[string]string{"MARKER": marker}}
	publish := harness.command
	publish.Attempts, publish.PublishPullRequest, publish.PublishOnly, publish.PublishCommit = 2, true, true, candidate.CommitSHA
	harness.queue = []workerapi.AgentRunCommand{publish}
	harness.runner.push = func(context.Context, string, string, string, string) error {
		t.Error("a candidate whose verification failed was pushed")
		return nil
	}
	if err := harness.process(); err != nil {
		t.Fatal(err)
	}
	if result := harness.results[1]; result.Status != "failed" || !strings.Contains(result.Error, "Verification failed") {
		t.Fatalf("publication = %#v", result)
	}
	if branch := strings.TrimSpace(runGit(t, harness.worktree, "branch", "--show-current")); branch != harness.command.Branch {
		t.Errorf("the worktree is on %q after the failed verification, want the run branch", branch)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("restoring the run branch ran the hook of the repository verification planted")
	}
}
