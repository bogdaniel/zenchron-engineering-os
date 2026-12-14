package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// #969: an oversized log fails the session whether the guest exits at once or after the next size poll.
func TestGuestLogLimitIsTheSamePolicyForFastAndDelayedExit(t *testing.T) {
	cases := []struct {
		name  string
		size  int64
		sleep string
		want  string
	}{
		{"fast oversized", vmResultLimit + 1, "0", "its result channel exceeded the output limit"},
		{"delayed oversized", vmResultLimit + 1, "0.5", "its result channel exceeded the output limit"},
		{"fast at limit", vmResultLimit, "0", ""},
	}
	for _, test := range cases {
		worktree := t.TempDir()
		owner, err := acquireWorktree(context.Background(), worktree, nil)
		if err != nil {
			t.Fatal(err)
		}
		console, results := filepath.Join(worktree, "console.log"), filepath.Join(worktree, "results.log")
		script := fmt.Sprintf("head -c %d /dev/zero > %s; sleep %s", test.size, results, test.sleep)
		reason, exitErr, err := runGuest(context.Background(), runWorkspace{path: worktree, owner: owner},
			[]string{"/bin/sh", "-c", script}, console, results)
		owner.release()
		if err != nil || reason != test.want || (test.want == "" && exitErr != nil) {
			t.Errorf("%s: reason %q, exit %v, err %v; want %q", test.name, reason, exitErr, err, test.want)
		}
		if _, statErr := os.Stat(results); statErr != nil {
			t.Fatal(statErr)
		}
	}
}

// The module cache limit has the same rule: a download that finishes before the next poll is still measured.
func TestModuleCacheLimitAppliesWhenTheDownloadExitsAtOnce(t *testing.T) {
	worktree := t.TempDir()
	owner, err := acquireWorktree(context.Background(), worktree, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.release()
	cache := filepath.Join(worktree, "cache")
	if err := os.Mkdir(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	command := owner.command(context.Background(), []string{"/bin/sh", "-c", "head -c 2048 /dev/zero > " + cache + "/zip"})
	if err := runWithSizeCap(owner, command, cache, 1024); !errors.Is(err, errVMInputRejected) {
		t.Fatalf("err = %v, want the input rejected", err)
	}
}
