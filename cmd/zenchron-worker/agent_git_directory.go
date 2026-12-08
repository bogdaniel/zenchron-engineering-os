package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// agentGitDirectory is where the sandboxed agent's own Git directory lives, beside its worktree.
func agentGitDirectory(worktree string) string { return worktree + ".git" }

// prepareAgentGitDirectory gives the sandboxed agent a Git directory of its own, so git status and git diff
// work without reading the operator's checkout. It is a copy that holds only the run branch and the base
// branch the command names, with their history and the worktree's index, and no remote. The sandbox lets
// the agent read it, not write it; the worker commits in the checkout as before.
// ponytail: a full copy of the two branches' history per attempt (seconds for this repository); a
// partial clone would cut it if checkouts grow large.
func prepareAgentGitDirectory(ctx context.Context, checkout, worktree, branch, baseBranch string) error {
	directory := agentGitDirectory(worktree)
	if err := os.RemoveAll(directory); err != nil {
		return fmt.Errorf("remove the previous agent Git directory: %w", err)
	}
	if _, err := gitOutput(ctx, "clone", "--quiet", "--bare", "--no-local", "--no-tags", "--single-branch",
		"--branch", branch, "--", checkout, directory); err != nil {
		return fmt.Errorf("copy the run branch for the agent: %w", err)
	}
	steps := [][]string{{"remote", "remove", "origin"}, {"config", "core.bare", "false"}}
	if baseBranch != "" && baseBranch != branch {
		steps = append([][]string{{"fetch", "--quiet", "--no-tags", "--", checkout,
			"refs/heads/" + baseBranch + ":refs/heads/" + baseBranch}}, steps...)
	}
	for _, step := range steps {
		if _, err := gitOutput(ctx, append([]string{"--git-dir=" + directory}, step...)...); err != nil {
			return fmt.Errorf("prepare the agent Git directory (%s): %w", step[0], err)
		}
	}
	index, err := gitOutput(ctx, "-C", worktree, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return fmt.Errorf("find the worktree index: %w", err)
	}
	data, err := os.ReadFile(strings.TrimSpace(index))
	if err != nil {
		return fmt.Errorf("read the worktree index: %w", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "index"), data, 0o600); err != nil {
		return fmt.Errorf("copy the worktree index: %w", err)
	}
	// With core.splitIndex the index refers to a shared index file beside it.
	shared, err := filepath.Glob(filepath.Join(filepath.Dir(strings.TrimSpace(index)), "sharedindex.*"))
	if err != nil {
		return fmt.Errorf("find the shared index: %w", err)
	}
	for _, path := range shared {
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read the shared index: %w", err)
		}
		if err := os.WriteFile(filepath.Join(directory, filepath.Base(path)), data, 0o600); err != nil {
			return fmt.Errorf("copy the shared index: %w", err)
		}
	}
	return nil
}

// agentGitEnvironment points Git in the sandbox at the agent's own Git directory instead of the worktree's
// .git link into the operator's checkout, which the sandbox does not let it read.
func agentGitEnvironment(worktree string) []string {
	return []string{"GIT_DIR=" + agentGitDirectory(worktree), "GIT_WORK_TREE=" + worktree}
}

// restoreWorktreeGitLink rewrites the worktree's .git link from the checkout's own record before the worker
// runs Git there. The worktree is agent-writable: a .git replaced by a directory, a symbolic link, or a link
// to another Git directory would make the worker's Git, which runs outside the sandbox, read the agent's
// configuration and run its filters, fsmonitor, or hooks.
func restoreWorktreeGitLink(ctx context.Context, checkout, worktree string) error {
	common, err := gitOutput(ctx, "-C", checkout, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return fmt.Errorf("find the checkout's Git directory: %w", err)
	}
	administrative := filepath.Join(strings.TrimSpace(common), "worktrees", filepath.Base(worktree))
	recorded, err := os.ReadFile(filepath.Join(administrative, "gitdir"))
	if err != nil {
		return fmt.Errorf("read the checkout's record of the worktree: %w", err)
	}
	// Git may record the worktree under its resolved path; the worktree directory itself is the worker's.
	recordedPath := filepath.Clean(strings.TrimSpace(string(recorded)))
	recordedParent, parentErr := filepath.EvalSymlinks(filepath.Dir(recordedPath))
	resolvedWorktree, worktreeErr := filepath.EvalSymlinks(worktree)
	if parentErr != nil || worktreeErr != nil || filepath.Base(recordedPath) != ".git" || recordedParent != resolvedWorktree {
		return errors.New("the checkout's record of the worktree names another path")
	}
	link := filepath.Join(worktree, ".git")
	if err := os.RemoveAll(link); err != nil {
		return fmt.Errorf("remove the worktree's .git: %w", err)
	}
	if err := os.WriteFile(link, []byte("gitdir: "+administrative+"\n"), 0o644); err != nil {
		return fmt.Errorf("restore the worktree's .git link: %w", err)
	}
	return nil
}
