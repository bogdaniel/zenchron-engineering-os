package main

import (
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #54: a read-only run (no code.write) that changes the workspace anyway fails and its change is never published.
func TestReadOnlyRunThatChangesFilesFailsWithoutPublishing(t *testing.T) {
	harness := newRunHarness(t, fakeChangeScript, [][]string{{"true"}})
	harness.command.Profile.Tools = []string{"code.search", "git.read"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.result()
	if result.Status != "failed" || result.TerminationReason != workerapi.TerminationWorkerError || result.BranchPushed ||
		result.Verification == workerapi.VerificationPassed || !strings.Contains(result.Error, "may not change files") {
		t.Fatalf("read-only run that changed files = %#v", result)
	}
}
