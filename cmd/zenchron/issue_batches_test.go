package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// A batch queues one ordinary run per issue only when every issue is acceptable, and reports their aggregate status.
func TestIssueBatchIsAllOrNothingAndReportsAggregateStatus(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	prefix := `{"agent_id":"` + harness.profile.ID + `","project_id":"` + testProjectID + `","issue_numbers":`
	queued := func() int {
		harness.store.mu.Lock()
		defer harness.store.mu.Unlock()
		return len(harness.store.items)
	}
	if code := harness.call(http.MethodPost, "/api/v1/issue-batches", prefix+`[7,10]}`).Code; code != http.StatusForbidden || queued() != 0 {
		t.Fatalf("batch with an outsider's issue = %d, %d runs queued; want 403 and none", code, queued())
	}
	if code := harness.call(http.MethodPost, "/api/v1/issue-batches", prefix+`[7,7]}`).Code; code != http.StatusBadRequest {
		t.Fatalf("duplicate issue numbers = %d, want 400", code)
	}
	response := harness.call(http.MethodPost, "/api/v1/issue-batches", prefix+`[7]}`)
	var created issueBatchStatus
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated ||
		len(created.Runs) != 1 || created.Runs[0].IssueNumber != 7 || created.Counts["queued"] != 1 {
		t.Fatalf("batch = %d %#v %v", response.Code, created, err)
	}
	status := harness.call(http.MethodGet, "/api/v1/issue-batches/"+created.ID, "")
	var read issueBatchStatus
	if err := json.NewDecoder(status.Body).Decode(&read); err != nil || status.Code != http.StatusOK || read.Runs[0].RunID != created.Runs[0].RunID {
		t.Fatalf("batch status = %d %#v %v", status.Code, read, err)
	}
	// The run is asked for a typed handoff; a success without one is not counted as delivered.
	command := harness.claim()
	if !strings.Contains(command.Prompt, `"handoff"`) {
		t.Fatalf("batch run prompt lacks the handoff contract:\n%s", command.Prompt)
	}
	if _, code := harness.finish(command.ID, strings.Replace(pushedResult, `"branch_pushed":true`, `"branch_pushed":false`, 1)); code != http.StatusOK {
		t.Fatalf("finish = %d", code)
	}
	status = harness.call(http.MethodGet, "/api/v1/issue-batches/"+created.ID, "")
	read = issueBatchStatus{}
	_ = json.NewDecoder(status.Body).Decode(&read)
	if !read.Runs[0].NeedsHandoff || read.Counts["needs_handoff"] != 1 {
		t.Fatalf("a success without a handoff counted as delivered: %#v", read)
	}
	if code := harness.call(http.MethodGet, "/api/v1/issue-batches/"+testProjectID, "").Code; code != http.StatusNotFound {
		t.Fatalf("unknown batch = %d, want 404", code)
	}
}
