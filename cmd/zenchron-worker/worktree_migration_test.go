package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dirtyLegacyWorktree moves a run's worktree to a legacy path and leaves staged, unstaged, and untracked work in it.
func dirtyLegacyWorktree(t *testing.T) (checkout, legacy, target, state string) {
	t.Helper()
	checkout, worktree, _ := newRunCheckout(t)
	legacy = filepath.Join(filepath.Dir(checkout), "legacy", workerTestID)
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, checkout, "worktree", "move", worktree, legacy)
	for name, content := range map[string]string{"README.md": "unstaged\n", "staged.txt": "staged\n", "untracked.txt": "untracked\n"} {
		if err := os.WriteFile(filepath.Join(legacy, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, legacy, "add", "staged.txt")
	state, err := worktreeState(context.Background(), legacy)
	if err != nil {
		t.Fatal(err)
	}
	return checkout, legacy, worktree, state
}

func registeredWorktrees(t *testing.T, checkout string) string {
	t.Helper()
	return runGit(t, checkout, "worktree", "list", "--porcelain")
}

func TestCrossFilesystemRelocationKeepsWorkAndRegistration(t *testing.T) {
	checkout, legacy, target, before := dirtyLegacyWorktree(t)
	// sameFilesystem false takes the copy path a move across filesystems needs.
	if err := relocateWorktree(context.Background(), checkout, legacy, target, false); err != nil {
		t.Fatal(err)
	}
	after, err := worktreeState(context.Background(), target)
	if err != nil || after != before {
		t.Fatalf("the relocated worktree lost work: %v", err)
	}
	if listed := registeredWorktrees(t, checkout); !strings.Contains(listed, "worktree "+target+"\n") ||
		strings.Contains(listed, legacy) {
		t.Errorf("registration after relocation:\n%s", listed)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the legacy worktree remains after a verified relocation: %v", err)
	}
	if err := restoreWorktreeGitLink(context.Background(), checkout, target); err != nil {
		t.Errorf("the relocated worktree is not the one the checkout records: %v", err)
	}
}

func TestFailedCrossFilesystemRelocationKeepsTheLegacyWorktree(t *testing.T) {
	checkout, legacy, target, before := dirtyLegacyWorktree(t)
	// The copy cannot be created: the target's directory refuses writes.
	if err := os.Chmod(filepath.Dir(target), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(target), 0o700) })
	if err := relocateWorktree(context.Background(), checkout, legacy, target, false); err == nil {
		t.Fatal("a relocation whose copy failed reported success")
	}
	after, err := worktreeState(context.Background(), legacy)
	if err != nil || after != before {
		t.Fatalf("a failed relocation changed the legacy worktree: %v", err)
	}
	if listed := registeredWorktrees(t, checkout); !strings.Contains(listed, "worktree "+legacy+"\n") {
		t.Errorf("the legacy worktree is no longer registered:\n%s", listed)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed relocation left a copy: %v", err)
	}
}
