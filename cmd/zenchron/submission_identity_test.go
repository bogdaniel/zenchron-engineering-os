package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// restart reopens the run store from disk, as a restarted control plane does.
func restart(t *testing.T, harness *deliveryHarness) *agentRunStore {
	t.Helper()
	reopened, err := openAgentRunStore(harness.path, harness.store.registry, harness.store.agents)
	if err != nil {
		t.Fatal(err)
	}
	harness.store = reopened
	harness.server = newMuxWithStores(newObjectiveStore(newProductStore()), newWorkflowStore(), reopened.agents,
		newProductStore(), reopened.registry, reopened)
	return reopened
}

// A resubmission that carries the same id is the same run: concurrently, after a restart, and after archiving (#937).
func TestAgentRunSubmissionIsIdempotent(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	id := strings.Repeat("1", 32)
	body := func(id, task string) string {
		return `{"id":"` + id + `","agent_id":"` + harness.profile.ID + `","project_id":"` + testProjectID + `",` + task + `}`
	}
	var replays atomic.Int32 // responses that said they repeat an earlier submission
	submit := func(payload string) (string, int) {
		response := harness.call(http.MethodPost, "/api/v1/agent-runs", payload)
		var run struct {
			ID       string `json:"id"`
			Replayed bool   `json:"replayed"`
		}
		_ = json.NewDecoder(response.Body).Decode(&run)
		if run.Replayed {
			replays.Add(1)
		}
		return run.ID, response.Code
	}
	replayed := func(when, payload string) {
		t.Helper()
		before := replays.Load()
		if got, code := submit(payload); code != http.StatusAccepted || got != id || replays.Load() != before+1 {
			t.Fatalf("%s: resubmission = %q HTTP %d, want %q marked replayed", when, got, code, id)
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
	if got := replays.Load(); got != 1 {
		t.Fatalf("replayed responses = %d, want only the second of the two", got)
	}
	replayed("still queued", payload)
	if command := harness.claim(); command.ID != id {
		t.Fatalf("claimed %q, want %q", command.ID, id)
	}
	if response := harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/claim", ""); response.Code != http.StatusNoContent {
		t.Fatalf("second claim = HTTP %d, want nothing left to run", response.Code)
	}
	reopened := restart(t, harness)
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
	if got, code := submit(body(id, `"issue_number":7`)); code != http.StatusAccepted || got != id {
		t.Fatalf("issue run = %q HTTP %d, want %q", got, code, id)
	}
	replayed("issue run again", body(id, `"issue_number":7`))
}

// A resubmitted issue batch is the same batch, so up to 20 runs are not queued twice (#937).
func TestIssueBatchSubmissionIsIdempotent(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	id := strings.Repeat("4", 32)
	var replays atomic.Int32
	submit := func(numbers string) (issueBatchStatus, int) {
		response := harness.call(http.MethodPost, "/api/v1/issue-batches", `{"id":"`+id+`","agent_id":"`+harness.profile.ID+
			`","project_id":"`+testProjectID+`","issue_numbers":`+numbers+`}`)
		var batch issueBatchStatus
		_ = json.NewDecoder(response.Body).Decode(&batch)
		if batch.Replayed {
			replays.Add(1)
		}
		return batch, response.Code
	}
	replayed := func(when, numbers string) {
		t.Helper()
		if batch, code := submit(numbers); code != http.StatusCreated || !batch.Replayed || batch.ID != id || len(harness.store.items) > 2 {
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
	if got := replays.Load(); got != 1 {
		t.Errorf("replayed batches = %d, want only the second of the two", got)
	}
	replayed("reordered", `[9,7]`)
	for _, numbers := range []string{`[7]`, `[7,9,10]`, `[10]`} {
		if _, code := submit(numbers); code != http.StatusConflict {
			t.Errorf("same id, issues %s = HTTP %d, want 409", numbers, code)
		}
	}
	// The batch stays whole as its runs move to the archive, one at a time, and across a restart.
	archive := func(issue int) {
		t.Helper()
		for runID, run := range harness.store.items {
			if run.IssueNumber == issue {
				run.Status, run.UpdatedAt = "failed", time.Now().Add(-2*archiveIdle)
				harness.store.items[runID] = run
			}
		}
		if _, err := harness.store.archiveSettled(nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		restart(t, harness)
		batch, code := submit(`[7,9]`)
		if code != http.StatusCreated || !batch.Replayed || len(batch.Runs) != 2 || batch.Counts["failed"]+batch.Counts["queued"] != 2 {
			t.Errorf("after archiving #%d: batch = %#v HTTP %d", issue, batch, code)
		}
		response := harness.call(http.MethodGet, "/api/v1/issue-batches/"+id, "")
		var read issueBatchStatus
		_ = json.NewDecoder(response.Body).Decode(&read)
		if response.Code != http.StatusOK || len(read.Runs) != 2 {
			t.Errorf("after archiving #%d: GET = %#v HTTP %d, want both runs", issue, read, response.Code)
		}
		for _, numbers := range []string{`[7]`, `[9]`, `[10]`} {
			if _, code := submit(numbers); code != http.StatusConflict {
				t.Errorf("after archiving #%d: same id, issues %s = HTTP %d, want 409", issue, numbers, code)
			}
		}
	}
	archive(7)
	archive(9)
	if len(harness.store.items) != 0 {
		t.Fatalf("live runs = %d, want every run archived", len(harness.store.items))
	}
}

// A batch is stored in one write: one that cannot be stored whole leaves no run for a worker to claim and does not use
// up its id (#937).
func TestIssueBatchIsStoredWholeOrNotAtAll(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	id := strings.Repeat("5", 32)
	submit := func() int {
		return harness.call(http.MethodPost, "/api/v1/issue-batches", `{"id":"`+id+`","agent_id":"`+harness.profile.ID+
			`","project_id":"`+testProjectID+`","issue_numbers":[7,9]}`).Code
	}
	for index := range maxLiveRuns - 1 { // room for one run, not two
		harness.store.items[fmt.Sprintf("%032x", index+1)] = agentRun{}
	}
	if code := submit(); code != http.StatusInsufficientStorage || len(harness.store.items) != maxLiveRuns-1 {
		t.Fatalf("batch without room = HTTP %d, %d live runs, want 507 and none added", code, len(harness.store.items))
	}
	clear(harness.store.items)
	if code := submit(); code != http.StatusCreated || len(harness.store.items) != 2 {
		t.Fatalf("retry with room = HTTP %d, %d live runs, want the whole batch", code, len(harness.store.items))
	}
}
