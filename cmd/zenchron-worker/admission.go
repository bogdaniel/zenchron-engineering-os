package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// admitCandidate applies the changes of a finished candidate to a fresh run worktree before its agent starts (#723),
// as a squash merge: three-way against the current base, nothing committed and no merge in progress. A conflicting
// file keeps its conflict markers in the working tree for the agent to resolve; the files are returned. A worktree
// that already holds work (a later attempt of the same run) is left alone, so nothing is applied twice.
func admitCandidate(ctx context.Context, worktree, base, commit string) ([]string, error) {
	head, err := gitOutput(ctx, "-C", worktree, "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("read HEAD: %w", err)
	}
	status, err := gitOutput(ctx, "-C", worktree, "status", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("read status: %w", err)
	}
	if strings.TrimSpace(status) != "" || strings.TrimSpace(head) != base {
		return nil, nil
	}
	if _, err := gitOutput(ctx, "-C", worktree, "cat-file", "-e", commit+"^{commit}"); err != nil {
		return nil, fmt.Errorf("the candidate is not in this checkout: %w", err)
	}
	_, mergeErr := gitOutput(ctx, "-C", worktree, "merge", "--squash", "--quiet", commit)
	conflicts, err := gitOutput(ctx, "-C", worktree, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, fmt.Errorf("list conflicts: %w", err)
	}
	if mergeErr != nil && strings.TrimSpace(conflicts) == "" {
		return nil, fmt.Errorf("squash merge: %w", mergeErr)
	}
	// The changes stay in the working tree only: the worker stages and commits the agent's final state itself.
	if _, err := gitOutput(ctx, "-C", worktree, "reset", "--quiet"); err != nil {
		return nil, fmt.Errorf("unstage the admitted changes: %w", err)
	}
	message, err := gitOutput(ctx, "-C", worktree, "rev-parse", "--path-format=absolute", "--git-path", "SQUASH_MSG")
	if err != nil {
		return nil, fmt.Errorf("locate the squash message: %w", err)
	}
	if err := os.Remove(strings.TrimSpace(message)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove the squash message: %w", err)
	}
	if strings.TrimSpace(conflicts) == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSpace(conflicts), "\n"), nil
}
