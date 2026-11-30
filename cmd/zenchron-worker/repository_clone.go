package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// cloneTimeout bounds one clone of a newly created repository, which holds at most an initial commit.
const cloneTimeout = 2 * time.Minute

var (
	cloneOwnerPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	cloneNamePattern  = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,99}$`)
)

// cloneRepository clones a repository the owner created for a new product into <root>/<name> with this
// worker's own Git credentials. It never overwrites or adopts anything already at that path, and only keeps
// the clone when its origin is exactly the requested repository. It returns an error message, or "".
func cloneRepository(ctx context.Context, root string, command workerapi.CloneCommand, config *workerConfig) string {
	if !validID(command.RequestID) || !cloneOwnerPattern.MatchString(command.Owner) || !cloneNamePattern.MatchString(command.Name) ||
		strings.HasSuffix(strings.ToLower(command.Name), ".git") {
		return "the clone command is invalid"
	}
	remote := "github.com/" + command.Owner + "/" + command.Name
	if !config.serves(remote) {
		return fmt.Sprintf("this worker's configuration does not list %s; add it to worker.json", remote)
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return "the projects folder could not be resolved"
	}
	if info, err := os.Stat(absoluteRoot); err != nil || !info.IsDir() || isGitCheckout(absoluteRoot) {
		return "the projects folder is not a folder of checkouts"
	}
	target := filepath.Join(absoluteRoot, command.Name)
	if info, err := os.Lstat(target); err == nil {
		if info.IsDir() && isGitCheckout(target) && strings.EqualFold(gitRemote(target), remote) {
			return "" // Already cloned; its checkout appears in the next heartbeat.
		}
		return fmt.Sprintf("the projects folder already has %s; nothing was overwritten", command.Name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "the clone destination could not be inspected"
	}
	// Clone beside the target and move it in only once verified, so a failed clone leaves nothing at the target.
	staging := filepath.Join(absoluteRoot, ".zenchron-clone-"+command.RequestID)
	if err := os.RemoveAll(staging); err != nil {
		return "a previous clone attempt could not be removed"
	}
	cloneCtx, cancel := context.WithTimeout(ctx, cloneTimeout)
	defer cancel()
	clone := gitCommand(cloneCtx, "clone", "--quiet", "--", "https://"+remote+".git", staging)
	clone.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if output, err := clone.CombinedOutput(); err != nil {
		_ = os.RemoveAll(staging)
		return "git clone failed: " + strings.TrimSpace(lastLine(string(output)))
	}
	if !strings.EqualFold(gitRemote(staging), remote) {
		_ = os.RemoveAll(staging)
		return "the clone's origin is not the created repository"
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		_ = os.RemoveAll(staging)
		return fmt.Sprintf("the projects folder already has %s; nothing was overwritten", command.Name)
	}
	if err := os.Rename(staging, target); err != nil {
		_ = os.RemoveAll(staging)
		return "the clone could not be moved into the projects folder"
	}
	return ""
}

func lastLine(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	return lines[len(lines)-1]
}

// runClones runs the heartbeat's clone commands and returns the failures to report on the next heartbeat.
func runClones(ctx context.Context, root string, commands []workerapi.CloneCommand, config *workerConfig) []workerapi.CloneResult {
	results := []workerapi.CloneResult{}
	for _, command := range commands {
		if len(results) == workerapi.MaxCloneResults {
			break
		}
		if problem := cloneRepository(ctx, root, command, config); problem != "" {
			results = append(results, workerapi.CloneResult{RequestID: command.RequestID, Error: fitRunError(problem)})
		}
	}
	return results
}
