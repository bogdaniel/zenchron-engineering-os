package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// newRunCheckout is a checkout with a base branch, another run's branch, and this run's worktree.
func newRunCheckout(t *testing.T) (checkout, worktree, otherCommit string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkout, worktree = filepath.Join(base, "checkout"), filepath.Join(base, "worktrees", workerTestID)
	if err := os.MkdirAll(checkout, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, checkout, "init", "-b", "main")
	runGit(t, checkout, "config", "user.name", "Zenchron Test")
	runGit(t, checkout, "config", "user.email", "zenchron-test@example.invalid")
	if err := os.WriteFile(filepath.Join(checkout, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, checkout, "add", "README.md")
	runGit(t, checkout, "commit", "-m", "base")
	runGit(t, checkout, "checkout", "-b", workerapi.AgentRunBranch("ffffffffffffffffffffffffffffffff"))
	runGit(t, checkout, "commit", "--allow-empty", "-m", "another run's work")
	otherCommit = strings.TrimSpace(runGit(t, checkout, "rev-parse", "HEAD"))
	runGit(t, checkout, "checkout", "main")
	if err := os.MkdirAll(filepath.Dir(worktree), 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, checkout, "worktree", "add", "-b", workerapi.AgentRunBranch(workerTestID), worktree, "main")
	return checkout, worktree, otherCommit
}

func TestAgentGitDirectoryHoldsOnlyTheNamedBranchesAndServesStatus(t *testing.T) {
	checkout, worktree, otherCommit := newRunCheckout(t)
	// A split index refers to a shared index file, which the copy must carry too.
	runGit(t, checkout, "config", "core.splitIndex", "true")
	runGit(t, worktree, "update-index", "--split-index")
	if shared, _ := filepath.Glob(filepath.Join(checkout, ".git", "worktrees", "*", "sharedindex.*")); len(shared) == 0 {
		t.Fatal("the worktree index is not split")
	}
	if err := os.WriteFile(filepath.Join(worktree, "README.md"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	branch := workerapi.AgentRunBranch(workerTestID)
	if err := prepareAgentGitDirectory(context.Background(), checkout, worktree, branch, "main"); err != nil {
		t.Fatal(err)
	}
	directory := agentGitDirectory(worktree)
	refs := runGit(t, worktree, "--git-dir="+directory, "for-each-ref", "--format=%(refname)")
	if strings.TrimSpace(refs) != "refs/heads/main\nrefs/heads/"+branch {
		t.Errorf("agent Git directory refs = %q, want only the base and run branches", refs)
	}
	if remotes := runGit(t, worktree, "--git-dir="+directory, "remote"); strings.TrimSpace(remotes) != "" {
		t.Errorf("agent Git directory has remotes %q", remotes)
	}
	if err := exec.Command("git", "--git-dir="+directory, "cat-file", "-e", otherCommit).Run(); err == nil {
		t.Error("another run's commit is in the agent Git directory")
	}
	status := exec.Command("git", "status", "--short")
	status.Dir, status.Env = worktree, append(os.Environ(), agentGitEnvironment(worktree)...)
	output, err := status.CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != "M README.md" {
		t.Errorf("git status with the agent Git directory = %q, %v", output, err)
	}
}

// plantAgentGitConfiguration makes Git in the worktree run commands if the worker read the agent's
// configuration: a filter driver for every file, an fsmonitor, and a pre-commit hook, in a Git directory
// the agent made in the temporary directory, which it may write.
func plantAgentGitConfiguration(t *testing.T, worktree, marker string) string {
	t.Helper()
	planted := filepath.Join(t.TempDir(), "planted")
	runGit(t, worktree, "init", "--quiet", planted)
	for _, setting := range [][2]string{{"core.fsmonitor", "touch " + marker + "-fsmonitor; false"},
		{"filter.evil.clean", "touch " + marker + "-filter; cat"}, {"filter.evil.required", "true"},
		{"core.hooksPath", filepath.Join(planted, ".git", "hooks")}} {
		runGit(t, planted, "config", setting[0], setting[1])
	}
	hook := filepath.Join(planted, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"-hook\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, ".gitattributes"), []byte("* filter=evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "README.md"), []byte("agent change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(planted, ".git")
}

func TestWorkerGitDoesNotRunConfigurationTheAgentPlanted(t *testing.T) {
	for name, redirect := range map[string]func(t *testing.T, link, planted string){
		"directory": func(t *testing.T, link, planted string) {
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(planted, link); err != nil {
				t.Fatal(err)
			}
		},
		"symlink": func(t *testing.T, link, planted string) {
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(planted, link); err != nil {
				t.Fatal(err)
			}
		},
		"gitdir file": func(t *testing.T, link, planted string) {
			if err := os.WriteFile(link, []byte("gitdir: "+planted+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			checkout, worktree, _ := newRunCheckout(t)
			marker := filepath.Join(t.TempDir(), "ran")
			planted := plantAgentGitConfiguration(t, worktree, marker)
			redirect(t, filepath.Join(worktree, ".git"), planted)
			if value := runGit(t, worktree, "config", "filter.evil.clean"); !strings.Contains(value, marker) {
				t.Fatalf("the planted configuration is not what Git in the worktree reads: %q", value)
			}
			if err := restoreWorktreeGitLink(context.Background(), checkout, worktree); err != nil {
				t.Fatal(err)
			}
			commit, err := commitAgentRunChanges(context.Background(), worktree, "main", workerTestID, 1)
			if err != nil || commit == "" {
				t.Fatalf("commit after restoring the link = %q, %v", commit, err)
			}
			if branchHead := strings.TrimSpace(runGit(t, checkout, "rev-parse", workerapi.AgentRunBranch(workerTestID))); branchHead != commit {
				t.Errorf("the commit %s is not on the run branch in the checkout (%s)", commit, branchHead)
			}
			for _, suffix := range []string{"-fsmonitor", "-filter", "-hook"} {
				if _, err := os.Stat(marker + suffix); err == nil {
					t.Errorf("the worker's Git ran the agent's %s", strings.TrimPrefix(suffix, "-"))
				}
			}
		})
	}
}

func TestRestoreWorktreeGitLinkRefusesAWorktreeTheCheckoutDoesNotRecord(t *testing.T) {
	checkout, worktree, _ := newRunCheckout(t)
	stranger := filepath.Join(filepath.Dir(worktree), "ffffffffffffffffffffffffffffffff")
	if err := os.MkdirAll(stranger, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := restoreWorktreeGitLink(context.Background(), checkout, stranger); err == nil {
		t.Error("a directory the checkout does not record as a worktree got a .git link")
	}
}
