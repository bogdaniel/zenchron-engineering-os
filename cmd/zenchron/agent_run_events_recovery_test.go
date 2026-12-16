package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestTransientEventFileReadFailurePreservesHistoryAndSequence(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 0200 does not prevent root reads")
	}
	dir := t.TempDir()
	store, err := openAgentRunStore(filepath.Join(dir, "runs.json"), newWorkerRegistry(), newAgentProfileStore())
	if err != nil {
		t.Fatal(err)
	}
	runID := strings.Repeat("a", 32)
	store.items[runID] = agentRun{ID: runID, Status: "running"}

	// Record five events for the run.
	for i := 1; i <= 5; i++ {
		store.appendEvents(runID, 1, workerapi.AgentRunEvent{Kind: "status", Message: fmt.Sprintf("event %d", i)})
	}
	eventPath := filepath.Join(store.eventDir, runID+".json")
	beforeBytes, err := os.ReadFile(eventPath)
	if err != nil {
		t.Fatal(err)
	}

	// Make just the existing events file unreadable while keeping its directory writable.
	if err := os.Chmod(eventPath, 0o200); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(eventPath, 0o600) })

	// Appending while unreadable must preserve the existing bytes and not reset sequence to 1.
	store.appendEvents(runID, 1, workerapi.AgentRunEvent{Kind: "status", Message: "during read failure"})

	// Listing events while unreadable must report an error instead of returning an empty list.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent-runs/"+runID+"/events?after=5", nil)
	req.SetPathValue("id", runID)
	store.listEvents(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("listEvents while unreadable = HTTP %d (%s), want 500", rec.Code, rec.Body.String())
	}

	// Restore read permissions and verify original bytes survived untouched.
	if err := os.Chmod(eventPath, 0o600); err != nil {
		t.Fatal(err)
	}
	afterFailureBytes, err := os.ReadFile(eventPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeBytes, afterFailureBytes) {
		t.Fatalf("event file was overwritten during transient read failure:\nbefore=%s\nafter=%s", beforeBytes, afterFailureBytes)
	}

	// Next append after recovery must continue cleanly at sequence 6.
	store.appendEvents(runID, 1, workerapi.AgentRunEvent{Kind: "status", Message: "event 6"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent-runs/"+runID+"/events?after=5", nil)
	req.SetPathValue("id", runID)
	store.listEvents(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("listEvents after recovery = HTTP %d (%s)", rec.Code, rec.Body.String())
	}
	var newer []agentRunEvent
	if err := json.NewDecoder(rec.Body).Decode(&newer); err != nil {
		t.Fatal(err)
	}
	if len(newer) != 1 || newer[0].Sequence != 6 || newer[0].Message != "event 6" {
		t.Fatalf("events after=5 = %#v, want single event at sequence 6", newer)
	}

	// Incompatible version or corrupt file must also not be overwritten.
	corruptRunID := strings.Repeat("b", 32)
	corruptPath := filepath.Join(store.eventDir, corruptRunID+".json")
	corruptPayload := []byte(`{"version":999,"events":[]}`)
	if err := os.WriteFile(corruptPath, corruptPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	store.appendEvents(corruptRunID, 1, workerapi.AgentRunEvent{Kind: "status", Message: "should not overwrite"})
	gotCorrupt, err := os.ReadFile(corruptPath)
	if err != nil || !bytes.Equal(gotCorrupt, corruptPayload) {
		t.Fatalf("incompatible event file was overwritten: got %q (%v)", gotCorrupt, err)
	}

	// Retention of newest 300 events remains intact.
	retainRunID := strings.Repeat("c", 32)
	store.items[retainRunID] = agentRun{ID: retainRunID, Status: "running"}
	batch := make([]workerapi.AgentRunEvent, maxAgentRunEvents+10)
	for i := range batch {
		batch[i] = workerapi.AgentRunEvent{Kind: "status", Message: fmt.Sprintf("e-%d", i+1)}
	}
	store.appendEvents(retainRunID, 1, batch...)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent-runs/"+retainRunID+"/events", nil)
	req.SetPathValue("id", retainRunID)
	store.listEvents(rec, req)
	var retained []agentRunEvent
	if rec.Code != http.StatusOK || json.NewDecoder(rec.Body).Decode(&retained) != nil ||
		len(retained) != maxAgentRunEvents || retained[0].Sequence != 11 || retained[len(retained)-1].Sequence != maxAgentRunEvents+10 {
		t.Fatalf("retained = HTTP %d, %d events, want %d events seq 11..%d", rec.Code, len(retained), maxAgentRunEvents, maxAgentRunEvents+10)
	}
}
