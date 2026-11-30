package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// deletionStagingPrefix names the folder a checkout is moved to just before it is removed; discovery ignores it.
const deletionStagingPrefix = ".zenchron-delete-"

// deleter runs confirmed checkout deletions one at a time in the background so heartbeats continue meanwhile.
type deleter struct {
	root      string
	worktrees string
	workerID  string
	config    *workerConfig
	mu        sync.Mutex
	queue     []workerapi.DeletionCommand
	results   []workerapi.DeletionResult
	running   bool
	done      sync.WaitGroup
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
			Error: fitRunError(deleteCheckout(ctx, d.root, d.worktrees, d.workerID, command, d.config))}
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

// deleteCheckout deletes the checkout the owner confirmed, and nothing else. It holds the project's worktree
// lifecycle lock from the first check to the removal, so no run can add a worktree in between. The folder must still
// be <root>/<name> with the confirmed project ID, origin, and commit, and deleting it must lose nothing in Git: no
// changes or untracked files, no stash, no commit (on any ref, detached HEAD, or reflog) missing from a remote, no
// linked worktree, and no submodule. Ignored files go with it. It returns why it refused, or "" once the folder and
// this deletion's staging folder are confirmed absent, so a retry after a lost or partial result settles honestly.
func deleteCheckout(ctx context.Context, root, worktrees, workerID string, command workerapi.DeletionCommand, config *workerConfig) string {
	if !validID(command.DeletionID) || !validID(command.AttemptID) || !validID(command.ProjectID) || !validCheckoutName(command.Name) ||
		!validCommitHash(command.Head) || command.Remote == "" {
		return "the deletion command is invalid"
	}
	if !config.serves(command.Remote) {
		return "this worker's worker.json no longer serves the checkout; nothing was deleted"
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil || isGitCheckout(absoluteRoot) {
		return "only a checkout directly inside a projects folder can be deleted"
	}
	lock, err := lockWorktreeLifecycle(ctx, worktrees, command.ProjectID)
	if err != nil {
		return "the checkout's worktrees could not be locked; nothing was deleted"
	}
	defer lock.Close()
	path := filepath.Join(absoluteRoot, command.Name)
	staging := filepath.Join(absoluteRoot, deletionStagingPrefix+command.DeletionID)
	_, stagingErr := os.Lstat(staging)
	if stagingErr != nil && !errors.Is(stagingErr, os.ErrNotExist) {
		return "an earlier deletion folder could not be inspected"
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist) && stagingErr == nil:
		// An earlier attempt moved the checkout aside but did not finish removing it; that folder is this deletion's.
		if err := os.RemoveAll(staging); err != nil {
			return fmt.Sprintf("the checkout is only partly deleted; inspect %s", filepath.Base(staging))
		}
		return ""
	case errors.Is(err, os.ErrNotExist):
		return ""
	case err != nil:
		return "the checkout could not be inspected; nothing was deleted"
	case stagingErr == nil:
		return fmt.Sprintf("both the checkout and %s exist; inspect them, nothing was deleted", filepath.Base(staging))
	case info.Mode()&os.ModeSymlink != 0 || !info.IsDir():
		return "the checkout is not a plain folder; nothing was deleted"
	}
	project := projectAt(path, workerID)
	if project.ID != command.ProjectID || !strings.EqualFold(project.Remote, command.Remote) || project.Head != command.Head {
		return "the folder is not the checkout that was confirmed (its origin or commit changed); nothing was deleted"
	}
	if problem := unsavedWork(ctx, path); problem != "" {
		return problem + "; nothing was deleted"
	}
	// Move it out of the discovered names first, so a partial removal is never served.
	if err := os.Rename(path, staging); err != nil {
		return "the checkout could not be moved aside; nothing was deleted"
	}
	if err := os.RemoveAll(staging); err != nil {
		log.Printf("checkout deletion left %s: %v", staging, err)
		return fmt.Sprintf("the checkout is only partly deleted; inspect %s", filepath.Base(staging))
	}
	return ""
}

func validCheckoutName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && !strings.HasPrefix(name, ".zenchron-")
}

func validCommitHash(value string) bool {
	return len(value) == 40 && strings.Trim(value, "0123456789abcdef") == ""
}

// unsavedWork names the first kind of work in the checkout that deleting it would lose, or returns "".
func unsavedWork(ctx context.Context, path string) string {
	for _, submodules := range []string{".gitmodules", filepath.Join(".git", "modules")} {
		if _, err := os.Lstat(filepath.Join(path, submodules)); !errors.Is(err, os.ErrNotExist) {
			return "the checkout has submodules, whose history is not checked"
		}
	}
	checks := []struct {
		args    []string
		problem string
	}{
		{[]string{"status", "--porcelain", "--untracked-files=all"}, "the checkout has uncommitted changes or untracked files"},
		{[]string{"stash", "list"}, "the checkout has stashed changes"},
		// --all covers every local ref (branches, tags, detached HEAD); --reflog covers commits only a reflog keeps.
		{[]string{"rev-list", "--all", "--reflog", "--not", "--remotes"}, "the checkout has commits that are not on any remote"},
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
