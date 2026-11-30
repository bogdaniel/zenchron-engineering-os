package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// pushedCheckout clones a bare origin into <root>/shop, so everything in it is on a remote.
func pushedCheckout(t *testing.T) (root, path string, command workerapi.DeletionCommand) {
	t.Helper()
	bare := bareRepository(t)
	root = t.TempDir()
	path = filepath.Join(root, "shop")
	runGit(t, root, "clone", "--quiet", bare, path)
	project := projectAt(path, cloneTestWorkerID)
	return root, path, workerapi.DeletionCommand{DeletionID: strings.Repeat("a", 32), AttemptID: strings.Repeat("e", 32), ProjectID: project.ID}
}

func TestDeleteCheckoutRemovesOnlyACleanFullyPushedCheckout(t *testing.T) {
	root, _, command := pushedCheckout(t)
	if problem := deleteCheckout(context.Background(), root, cloneTestWorkerID, command, nil); problem != "" {
		t.Fatalf("delete = %q", problem)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("left after deletion: %v", entries)
	}
	// A retry after a lost result finds nothing to delete and reports the checkout gone.
	if problem := deleteCheckout(context.Background(), root, cloneTestWorkerID, command, nil); problem != "" {
		t.Fatalf("repeat = %q", problem)
	}
}

func TestDeleteCheckoutRefusesWhenWorkWouldBeLost(t *testing.T) {
	commit := func(t *testing.T, path string) {
		runGit(t, path, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "local")
	}
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, path string)
		want    string
	}{
		{"untracked file", func(t *testing.T, path string) {
			if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "untracked"},
		{"unpushed commit", commit, "not on any remote"},
		{"local-only branch", func(t *testing.T, path string) {
			runGit(t, path, "checkout", "--quiet", "-b", "experiment")
			commit(t, path)
			runGit(t, path, "checkout", "--quiet", "main")
		}, "not on any remote"},
		{"stash", func(t *testing.T, path string) {
			if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
			runGit(t, path, "add", "notes.txt")
			runGit(t, path, "-c", "user.name=t", "-c", "user.email=t@example.com", "stash", "--quiet")
		}, "stashed"},
		{"linked worktree", func(t *testing.T, path string) {
			runGit(t, path, "worktree", "add", "--quiet", "--detach", filepath.Join(t.TempDir(), "wt"))
		}, "linked worktrees"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, path, command := pushedCheckout(t)
			test.prepare(t, path)
			if problem := deleteCheckout(context.Background(), root, cloneTestWorkerID, command, nil); !strings.Contains(problem, test.want) ||
				!strings.Contains(problem, "nothing was deleted") {
				t.Fatalf("delete = %q", problem)
			}
			if !isGitCheckout(path) {
				t.Fatal("refused deletion removed the checkout")
			}
		})
	}
}

func TestDeleteCheckoutRefusesTheProjectsRootItself(t *testing.T) {
	_, path, _ := pushedCheckout(t)
	command := workerapi.DeletionCommand{DeletionID: strings.Repeat("a", 32), AttemptID: strings.Repeat("e", 32),
		ProjectID: projectAt(path, cloneTestWorkerID).ID}
	if problem := deleteCheckout(context.Background(), path, cloneTestWorkerID, command, nil); !strings.Contains(problem, "directly inside") {
		t.Fatalf("delete of the root checkout = %q", problem)
	}
	if !isGitCheckout(path) {
		t.Fatal("root checkout removed")
	}
}
