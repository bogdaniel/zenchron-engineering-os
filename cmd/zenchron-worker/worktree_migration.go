package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// moveLegacyWorktree moves a run's worktree from where earlier versions kept it, <root>/<project id>/<run id>
// in the old default root inside the home directory or in the current root, to <root>/<run id> on its next
// attempt. Processes an earlier attempt left there are stopped first.
func moveLegacyWorktree(ctx context.Context, legacyRoot, root string, project discoveredProject, runID string, guard []string) error {
	if !validID(project.ID) || !validID(runID) {
		return nil
	}
	target, legacy := filepath.Join(root, runID), ""
	for _, candidateRoot := range []string{root, legacyRoot} {
		candidate := filepath.Join(candidateRoot, project.ID, runID)
		if candidateRoot == "" || candidate == target {
			continue
		}
		if _, err := os.Lstat(candidate); err == nil {
			legacy = candidate
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect the legacy worktree: %w", err)
		}
	}
	if legacy == "" {
		return nil
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return errors.New("the run has a worktree in both the legacy and the current root")
	}
	owner, err := acquireWorktree(ctx, legacy, guard)
	if err != nil {
		return fmt.Errorf("claim the legacy worktree: %w", err)
	}
	owner.release()
	if err := restoreWorktreeGitLink(ctx, project.Path, legacy); err != nil {
		return err
	}
	sameFilesystem, err := onSameFilesystem(legacy, filepath.Dir(target))
	if err != nil {
		return err
	}
	if err := relocateWorktree(ctx, project.Path, legacy, target, sameFilesystem); err != nil {
		return err
	}
	return removeWorktreeOwnershipFiles(legacy)
}

func onSameFilesystem(first, second string) (bool, error) {
	var a, b syscall.Stat_t
	if err := syscall.Stat(first, &a); err != nil {
		return false, fmt.Errorf("inspect %s: %w", first, err)
	}
	if err := syscall.Stat(second, &b); err != nil {
		return false, fmt.Errorf("inspect %s: %w", second, err)
	}
	return a.Dev == b.Dev, nil
}

// relocateWorktree moves a worktree and its Git registration. Git moves it within one filesystem. Across
// filesystems Git cannot, so the worktree is copied, the registration pointed at the copy, and the copy
// compared with the original (HEAD, status, and diff, untracked files included); only then is the original
// removed. When anything fails, the copy is removed and the registration points at the original again,
// which stays as it was.
func relocateWorktree(ctx context.Context, checkout, from, to string, sameFilesystem bool) error {
	if sameFilesystem {
		// A crashed attempt leaves the worktree locked; the doubled force moves a locked worktree.
		if _, err := gitOutput(ctx, "-C", checkout, "worktree", "move", "--force", "--force", from, to); err != nil {
			return fmt.Errorf("move the legacy worktree: %w", err)
		}
		return nil
	}
	before, err := worktreeState(ctx, from)
	if err != nil {
		return fmt.Errorf("record the legacy worktree: %w", err)
	}
	if output, err := exec.CommandContext(ctx, "cp", "-pPR", from, to).CombinedOutput(); err != nil {
		return errors.Join(fmt.Errorf("copy the legacy worktree: %w: %s", err, strings.TrimSpace(string(output))), os.RemoveAll(to))
	}
	undo := func(cause error) error {
		_, repairErr := gitOutput(context.WithoutCancel(ctx), "-C", checkout, "worktree", "repair", from)
		return errors.Join(cause, repairErr, os.RemoveAll(to))
	}
	if _, err := gitOutput(ctx, "-C", checkout, "worktree", "repair", to); err != nil {
		return undo(fmt.Errorf("register the copied worktree: %w", err))
	}
	after, err := worktreeState(ctx, to)
	if err != nil || after != before {
		return undo(fmt.Errorf("the copied worktree does not match the legacy worktree: %v", err))
	}
	if err := restoreWorktreeGitLink(ctx, checkout, to); err != nil {
		return undo(err)
	}
	return os.RemoveAll(from)
}

// worktreeState is what a move must keep: the checked-out commit and branch, and every change, staged,
// unstaged, or untracked.
func worktreeState(ctx context.Context, worktree string) (string, error) {
	var state strings.Builder
	for _, arguments := range [][]string{{"rev-parse", "HEAD"}, {"branch", "--show-current"},
		{"status", "--porcelain=v2", "-z", "--untracked-files=all"}, {"diff", "--binary", "HEAD"},
		{"diff", "--binary", "--cached", "HEAD"}} {
		output, err := gitOutput(ctx, append([]string{"-C", worktree}, arguments...)...)
		if err != nil {
			return "", fmt.Errorf("git %s: %w", arguments[0], err)
		}
		state.WriteString(output + "\x00")
	}
	// Untracked files are in no diff; compare their content by hash.
	untracked, err := gitOutput(ctx, "-C", worktree, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", fmt.Errorf("git ls-files: %w", err)
	}
	for _, name := range strings.Split(strings.TrimSuffix(untracked, "\x00"), "\x00") {
		if name == "" {
			continue
		}
		hash, err := gitOutput(ctx, "-C", worktree, "hash-object", "--no-filters", "--", name)
		if err != nil {
			return "", fmt.Errorf("hash %s: %w", name, err)
		}
		state.WriteString(name + " " + hash)
	}
	return state.String(), nil
}
