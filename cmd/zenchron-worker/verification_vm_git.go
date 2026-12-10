package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// candidateGitDirectory builds a fresh, minimal Git directory holding only the candidate commit, its tree and blobs
// (#868), so verify commands in the guest can run read-only Git inspection such as rev-parse, status, ls-files or
// diff against HEAD. It is a shallow repository with one branch, no remotes, no hooks and Git's default
// configuration. Nothing of the trusted checkout or other branches is copied. Only plumbing reads the run's Git
// directory: no fetch or upload-pack, and hooks disabled as for every worker Git call. ponytail: depth 1; deepen
// when verify commands need history.
func candidateGitDirectory(ctx context.Context, directory, gitDir, commit string) (string, error) {
	repository := filepath.Join(directory, "candidate-git")
	// No template and no global or system configuration: nothing of the host's Git setup reaches the guest.
	initialize := gitCommand(ctx, "init", "-q", "--template=", "--initial-branch=candidate", repository)
	initialize.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if err := initialize.Run(); err != nil {
		return "", fmt.Errorf("create the candidate's Git directory: %w", err)
	}
	git := filepath.Join(repository, ".git")
	if err := os.RemoveAll(filepath.Join(git, "hooks")); err != nil {
		return "", err
	}
	objects, err := gitOutput(ctx, "--git-dir="+gitDir, "rev-list", "--objects", "--no-walk", commit)
	if err != nil {
		return "", fmt.Errorf("list the candidate's objects: %w", err)
	}
	var names strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(objects), "\n") {
		name, _, _ := strings.Cut(line, " ")
		names.WriteString(name + "\n")
	}
	pack := gitCommand(ctx, "--git-dir="+gitDir, "pack-objects", "--stdout")
	pack.Stdin = strings.NewReader(names.String())
	packed, err := pack.Output()
	if err != nil {
		return "", fmt.Errorf("pack the candidate's objects: %w", err)
	}
	index := gitCommand(ctx, "--git-dir="+git, "index-pack", "--stdin")
	index.Stdin = strings.NewReader(string(packed))
	if err := index.Run(); err != nil {
		return "", fmt.Errorf("store the candidate's objects: %w", err)
	}
	// The parent commits are not included, so the repository is shallow at the candidate.
	if err := os.WriteFile(filepath.Join(git, "shallow"), []byte(commit+"\n"), 0o600); err != nil {
		return "", err
	}
	for _, args := range [][]string{
		{"--git-dir=" + git, "update-ref", "refs/heads/candidate", commit},
		{"--git-dir=" + git, "--work-tree=" + repository, "read-tree", "HEAD"},
	} {
		if _, err := gitOutput(ctx, args...); err != nil {
			return "", fmt.Errorf("prepare the candidate's Git directory: %w", err)
		}
	}
	return git, nil
}
