package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakePlantingScript is an agent that tries to make the worker's Git run its code: it points the worktree's
// .git at a repository it made, whose configuration runs a filter on every file the worker stages.
const fakePlantingScript = `cat > prompt.txt
printf '%s' "$GIT_DIR" > agent-git-dir.txt
planted="$PWD-planted"
git init --quiet "$planted"
git -C "$planted" config filter.evil.clean "touch $MARKER; cat"
git -C "$planted" config filter.evil.required true
echo '* filter=evil' > .gitattributes
echo "gitdir: $planted/.git" > .git
echo "changed by agent" >> README.md
echo '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"Changed README."}}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
`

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
