package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #964: the worker's passed evidence with the guest's incomplete-output note is stored as sent, at the full message
// size, and it is not read back as a verification failure.
func TestProgressKeepsTheIncompleteOutputNoteOnVerificationEvidence(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	note := " (output incomplete: a background process still held the output when the command exited, " +
		"so later output was not collected)"
	message := "passed: sh -c " + strings.Repeat("x", workerapi.MaxEventMessageSize-len("passed: sh -c ")-len(note)) + note
	body, err := json.Marshal(workerapi.AgentRunProgress{Attempts: 1,
		Events: []workerapi.AgentRunEvent{{Kind: "verification", Message: message}}})
	if err != nil {
		t.Fatal(err)
	}
	response := harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/"+run.ID+"/progress",
		string(body))
	if response.Code != http.StatusOK {
		t.Fatalf("progress returned HTTP %d: %s", response.Code, response.Body.String())
	}
	var stored []agentRunEvent
	for _, event := range harness.events(run.ID, "") {
		if event.Kind == "verification" {
			stored = append(stored, event)
		}
	}
	if len(stored) != 1 || stored[0].Message != message {
		t.Fatalf("stored verification events = %+v", stored)
	}
	if failure := harness.store.verificationFailure(run.ID, 1); failure != "" {
		t.Fatalf("verification failure = %q, want none for a passed command", failure)
	}
}
