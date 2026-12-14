package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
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
		{"fast oversized console", 0, "0", "its console exceeded the output limit"},
	}
	for _, test := range cases {
		worktree := t.TempDir()
		owner, err := acquireWorktree(context.Background(), worktree, nil)
		if err != nil {
			t.Fatal(err)
		}
		console, results := filepath.Join(worktree, "console.log"), filepath.Join(worktree, "results.log")
		script := fmt.Sprintf("head -c %d /dev/zero > %s; sleep %s", test.size, results, test.sleep)
		if test.size == 0 {
			script = fmt.Sprintf("head -c %d /dev/zero > %s", vmConsoleLimit+1, console)
		}
		reason, exitErr, err := runGuest(context.Background(), runWorkspace{path: worktree, owner: owner},
			[]string{"/bin/sh", "-c", script}, console, results)
		owner.release()
		if err != nil || reason != test.want || (test.want == "" && exitErr != nil) {
			t.Errorf("%s: reason %q, exit %v, err %v; want %q", test.name, reason, exitErr, err, test.want)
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
	for _, exit := range []string{"0", "1"} {
		script := "head -c 2048 /dev/zero > " + cache + "/zip; exit " + exit
		command := owner.command(context.Background(), []string{"/bin/sh", "-c", script})
		if err := runWithSizeCap(owner, command, cache, 1024); !errors.Is(err, errVMInputRejected) {
			t.Fatalf("exit %s: err = %v, want the input rejected", exit, err)
		}
	}
}

// #964: the guest's output_incomplete note survives the host decoder and the reporter's bounded event message, even
// for a command whose label alone would fill the message, so the persisted verification evidence carries it.
func TestIncompleteOutputNoteSurvivesIntoTheReportedEvent(t *testing.T) {
	long := strings.Repeat("x", workerapi.MaxEventMessageSize)
	manifest := vmManifest{Nonce: "n1", Run: "r1", Commit: "c1", Commands: [][]string{{"sh", "-c", long}}}
	// The line as cmd/zenchron-verify-guest encodes it.
	results := `{"nonce":"n1","run":"r1","commit":"c1","command":0,"exit":0,"output":"ready\n","output_incomplete":true}
{"nonce":"n1","run":"r1","commit":"c1","done":true}
`
	reporter := &progressReporter{redactor: newRedactor(t.TempDir())}
	status, err := judgeVMResults([]byte(results), manifest, nil, reporter.emit)
	if err != nil || status != workerapi.VerificationPassed || len(reporter.pending) != 1 {
		t.Fatalf("status %q, %v, events %+v", status, err, reporter.pending)
	}
	event := reporter.pending[0]
	if event.Kind != "verification" || !strings.HasPrefix(event.Message, "passed") ||
		!strings.Contains(event.Message, "output incomplete") || len(event.Message) > workerapi.MaxEventMessageSize {
		t.Fatalf("reported event = %+v, want a passed verification that keeps the incomplete-output note", event)
	}
}
