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
// that already holds work (a later attempt of the same run) is left alone and reported as such (applied is false), so
// nothing is applied twice; on a first attempt, such a worktree is refused rather than trusted.
func admitCandidate(ctx context.Context, worktree, base, commit string, firstAttempt bool) (conflicts []string, applied bool, err error) {
	head, err := gitOutput(ctx, "-C", worktree, "rev-parse", "HEAD")
	if err != nil {
		return nil, false, fmt.Errorf("read HEAD: %w", err)
	}
	status, err := gitOutput(ctx, "-C", worktree, "status", "--porcelain")
	if err != nil {
		return nil, false, fmt.Errorf("read status: %w", err)
	}
	if strings.TrimSpace(status) != "" || strings.TrimSpace(head) != base {
		if firstAttempt {
			return nil, false, errors.New("the fresh run worktree already holds changes")
		}
		return nil, false, nil
	}
	if _, err := gitOutput(ctx, "-C", worktree, "cat-file", "-e", commit+"^{commit}"); err != nil {
		return nil, false, errCandidateMissing
	}
	_, mergeErr := gitOutput(ctx, "-C", worktree, "merge", "--squash", "--quiet", commit)
	unmerged, err := gitOutput(ctx, "-C", worktree, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, false, fmt.Errorf("list conflicts: %w", err)
	}
	if mergeErr != nil && strings.TrimSpace(unmerged) == "" {
		return nil, false, fmt.Errorf("squash merge: %w", mergeErr)
	}
	// The changes stay in the working tree only: the worker stages and commits the agent's final state itself.
	if _, err := gitOutput(ctx, "-C", worktree, "reset", "--quiet"); err != nil {
		return nil, false, fmt.Errorf("unstage the admitted changes: %w", err)
	}
	message, err := gitOutput(ctx, "-C", worktree, "rev-parse", "--path-format=absolute", "--git-path", "SQUASH_MSG")
	if err != nil {
		return nil, false, fmt.Errorf("locate the squash message: %w", err)
	}
	if err := os.Remove(strings.TrimSpace(message)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("remove the squash message: %w", err)
	}
	if strings.TrimSpace(unmerged) == "" {
		return nil, true, nil
	}
	return strings.Split(strings.TrimSpace(unmerged), "\n"), true, nil
}

// errCandidateMissing reports an admitted commit this checkout does not hold, such as one made on another worker.
var errCandidateMissing = errors.New("the admitted candidate commit is not in this checkout")
