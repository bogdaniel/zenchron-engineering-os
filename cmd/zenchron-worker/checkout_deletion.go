package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// deletionStagingPrefix names the folder a checkout is moved to just before it is removed; discovery ignores it.
const deletionStagingPrefix = ".zenchron-delete-"

// deleter runs confirmed checkout deletions one at a time in the background so heartbeats continue meanwhile.
type deleter struct {
	root     string
	workerID string
	config   *workerConfig
	mu       sync.Mutex
	queue    []workerapi.DeletionCommand
	results  []workerapi.DeletionResult
	running  bool
	done     sync.WaitGroup
}

func (d *deleter) enqueue(ctx context.Context, commands []workerapi.DeletionCommand) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queue = append(d.queue, commands...)
	if d.running || len(d.queue) == 0 {
		return
	}
	d.running = true
	d.done.Add(1)
	go d.drain(ctx)
}

func (d *deleter) drain(ctx context.Context) {
	defer d.done.Done()
	for {
		d.mu.Lock()
		if len(d.queue) == 0 || ctx.Err() != nil {
			d.running = false
			d.mu.Unlock()
			return
		}
		command := d.queue[0]
		d.queue = d.queue[1:]
		d.mu.Unlock()
		result := workerapi.DeletionResult{DeletionID: command.DeletionID, AttemptID: command.AttemptID,
			Error: fitRunError(deleteCheckout(ctx, d.root, d.workerID, command, d.config))}
		d.mu.Lock()
		d.results = append(d.results, result)
		d.mu.Unlock()
	}
}

func (d *deleter) takeResults() []workerapi.DeletionResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	count := min(len(d.results), workerapi.MaxCloneResults)
	taken := d.results[:count:count]
	d.results = d.results[count:]
	return taken
}

func (d *deleter) returnResults(results []workerapi.DeletionResult) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.results = append(results, d.results...)
}

func (d *deleter) wait() { d.done.Wait() }

// deleteCheckout deletes one discovered checkout that is a direct child of the projects root, only when nothing in it
// would be lost from Git: no changes or untracked files, no stash, no commit missing from a remote, and no linked
// worktree. Ignored files (build output, local configuration) are deleted with it. It returns why it refused, or "".
// A checkout that no longer exists is reported as deleted, so a retry after a lost result settles honestly.
func deleteCheckout(ctx context.Context, root, workerID string, command workerapi.DeletionCommand, config *workerConfig) string {
	if !validID(command.DeletionID) || !validID(command.AttemptID) || !validID(command.ProjectID) {
		return "the deletion command is invalid"
	}
	projects, err := discoverServedProjects(root, workerID, config)
	if err != nil {
		return "the projects folder could not be read"
	}
	index := slices.IndexFunc(projects, func(project discoveredProject) bool { return project.ID == command.ProjectID })
	if index < 0 {
		return ""
	}
	path := projects[index].Path
	absoluteRoot, err := filepath.Abs(root)
	if err != nil || filepath.Dir(path) != absoluteRoot {
		return "only a checkout directly inside the projects folder can be deleted"
	}
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return "the checkout is not a plain folder; nothing was deleted"
	}
	if problem := unsavedWork(ctx, path); problem != "" {
		return problem + "; nothing was deleted"
	}
	// Move it out of the projects folder's discovered names first, so a partial removal is never served.
	staging := filepath.Join(absoluteRoot, deletionStagingPrefix+command.AttemptID)
	if err := os.Rename(path, staging); err != nil {
		return "the checkout could not be moved aside; nothing was deleted"
	}
	if err := os.RemoveAll(staging); err != nil {
		log.Printf("checkout deletion left %s: %v", staging, err)
		return fmt.Sprintf("the checkout was only partly deleted; inspect %s", filepath.Base(staging))
	}
	return ""
}

// unsavedWork names the first kind of work in the checkout that deleting it would lose, or returns "".
func unsavedWork(ctx context.Context, path string) string {
	checks := []struct {
		args    []string
		problem string
	}{
		{[]string{"status", "--porcelain", "--untracked-files=all"}, "the checkout has uncommitted changes or untracked files"},
		{[]string{"stash", "list"}, "the checkout has stashed changes"},
		{[]string{"rev-list", "--branches", "--not", "--remotes"}, "the checkout has commits that are not on any remote"},
	}
	for _, check := range checks {
		output, err := gitOutput(ctx, append([]string{"-C", path}, check.args...)...)
		if err != nil {
			return "Git could not check the checkout"
		}
		if strings.TrimSpace(output) != "" {
			return check.problem
		}
	}
	worktrees, err := gitOutput(ctx, "-C", path, "worktree", "list", "--porcelain")
	if err != nil {
		return "Git could not check the checkout"
	}
	if strings.Count(worktrees, "worktree ") != 1 {
		return "the checkout has linked worktrees"
	}
	return ""
}
