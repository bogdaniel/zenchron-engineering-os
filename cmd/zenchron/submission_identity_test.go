package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// A resubmission that carries the same id is the same run: concurrently, after a restart, and after archiving (#937).
func TestAgentRunSubmissionIsIdempotent(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	id := strings.Repeat("1", 32)
	body := func(id, task string) string {
		return `{"id":"` + id + `","agent_id":"` + harness.profile.ID + `","project_id":"` + testProjectID + `",` + task + `}`
	}
	submit := func(payload string) (string, int) {
		response := harness.call(http.MethodPost, "/api/v1/agent-runs", payload)
		var run agentRun
		_ = json.NewDecoder(response.Body).Decode(&run)
		return run.ID, response.Code
	}
	replayed := func(when, payload string) {
		t.Helper()
		if got, code := submit(payload); code != http.StatusAccepted || got != id {
			t.Fatalf("%s: resubmission = %q HTTP %d, want %q", when, got, code, id)
		}
	}
	payload := body(id, `"prompt":"Add a feature"`)
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if got, code := submit(payload); code != http.StatusAccepted || got != id {
				t.Errorf("concurrent submission = %q HTTP %d, want %q", got, code, id)
			}
		})
	}
	group.Wait()
	if command := harness.claim(); command.ID != id {
		t.Fatalf("claimed %q, want %q", command.ID, id)
	}
	if response := harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/claim", ""); response.Code != http.StatusNoContent {
		t.Fatalf("second claim = HTTP %d, want nothing left to run", response.Code)
	}
	reopened, err := openAgentRunStore(harness.path, harness.store.registry, harness.store.agents)
	if err != nil {
		t.Fatal(err)
	}
	harness.store = reopened
	harness.server = newMuxWithStores(newObjectiveStore(newProductStore()), newWorkflowStore(), reopened.agents,
		newProductStore(), reopened.registry, reopened)
	replayed("after restart", payload)
	if _, code := submit(body(id, `"prompt":"Another task"`)); code != http.StatusConflict {
		t.Fatalf("same id, other prompt = HTTP %d, want 409", code)
	}
	if got, code := submit(body(strings.Repeat("2", 32), `"prompt":"Add a feature"`)); code != http.StatusAccepted || got == id {
		t.Fatalf("new id, same text = %q HTTP %d, want a second run", got, code)
	}
	if _, code := submit(body("nope", `"prompt":"Add a feature"`)); code != http.StatusBadRequest {
		t.Fatalf("malformed id = HTTP %d, want 400", code)
	}

	reopened.mu.Lock()
	run := reopened.items[id]
	run.Status, run.UpdatedAt = "failed", time.Now().Add(-2*archiveIdle)
	reopened.items[id] = run
	reopened.mu.Unlock()
	if _, err := reopened.archiveSettled(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	replayed("after archiving", payload)

	// An issue run without a prompt stores a generated one; its resubmission still matches.
	id = strings.Repeat("3", 32)
	replayed("issue run", body(id, `"issue_number":7`))
	replayed("issue run again", body(id, `"issue_number":7`))
}

// A resubmitted issue batch is the same batch, so up to 20 runs are not queued twice (#937).
func TestIssueBatchSubmissionIsIdempotent(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	id := strings.Repeat("4", 32)
	submit := func(numbers string) (issueBatchStatus, int) {
		response := harness.call(http.MethodPost, "/api/v1/issue-batches", `{"id":"`+id+`","agent_id":"`+harness.profile.ID+
			`","project_id":"`+testProjectID+`","issue_numbers":`+numbers+`}`)
		var batch issueBatchStatus
		_ = json.NewDecoder(response.Body).Decode(&batch)
		return batch, response.Code
	}
	replayed := func(when, numbers string) {
		t.Helper()
		if batch, code := submit(numbers); code != http.StatusCreated || batch.ID != id || len(harness.store.items) > 2 {
			t.Errorf("%s: batch = %#v HTTP %d, %d live runs", when, batch, code, len(harness.store.items))
		}
	}
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if batch, code := submit(`[7,9]`); code != http.StatusCreated || len(batch.Runs) != 2 {
				t.Errorf("concurrent batch = %#v HTTP %d", batch, code)
			}
		})
	}
	group.Wait()
	replayed("reordered", `[9,7]`)
	for _, numbers := range []string{`[7]`, `[7,9,10]`, `[10]`} {
		if _, code := submit(numbers); code != http.StatusConflict {
			t.Errorf("same id, issues %s = HTTP %d, want 409", numbers, code)
		}
	}
	for runID, run := range harness.store.items {
		run.Status, run.UpdatedAt = "failed", time.Now().Add(-2*archiveIdle)
		harness.store.items[runID] = run
	}
	if _, err := harness.store.archiveSettled(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	replayed("after archiving", `[7,9]`)
}
