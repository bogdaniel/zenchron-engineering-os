package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// approveDecompositionTasks posts a batch approval of keys from the pass of runID shown at revision.
func approveDecompositionTasks(harness *graphHarness, objectiveID, runID string, revision int, keys ...string) int {
	body, _ := json.Marshal(map[string]any{"revision": revision, "task_keys": keys})
	return harness.call(http.MethodPost, "/api/v1/objectives/"+objectiveID+"/decomposition/"+runID+"/approval", string(body)).Code
}

// TestDecompositionBatchApprovalIsRevisionBoundAndCreatesOnlyChosenTasks proves a proposed pass creates nothing until
// a person approves a subset, that the approval is bound to the revision shown, and that a retry is idempotent (#627).
func TestDecompositionBatchApprovalIsRevisionBoundAndCreatesOnlyChosenTasks(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	var epic objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&epic); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		return len(decodeList[objective](t, harness.call(http.MethodGet, "/api/v1/objectives", "")))
	}
	before := count()
	decompose := func(result string) decompositionPass {
		t.Helper()
		if code := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition",
			`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusCreated {
			t.Fatalf("request decomposition = %d", code)
		}
		command := harness.claim()
		harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.", Result: result})
		count()
		current, _ := harness.store.graphs.objectives.get(epic.ID)
		return current.Decompositions[len(current.Decompositions)-1]
	}
	if invalid := decompose(`{"decomposition":{"tasks":[{"key":"a","title":"A","risk":"extreme"}]}}`); invalid.Status != "failed" ||
		!strings.Contains(invalid.Problems[0], "risk of low, medium or high") {
		t.Fatalf("an unknown risk estimate was proposed: %#v", invalid)
	}
	if invalid := decompose(`{"decomposition":{"tasks":[{"key":"a","title":"A","effort":"huge"}]}}`); invalid.Status != "failed" {
		t.Fatalf("an unknown effort estimate was proposed: %#v", invalid)
	}
	pass := decompose(`{"decomposition":{"tasks":[
		{"key":"catalog","title":"Catalog","risk":"low","effort":"s","subtasks":["Schema"]},
		{"key":"payments","title":"Payments","risk":"high","effort":"l","depends_on":["catalog"]},
		{"key":"docs","title":"Docs"}]}}`)
	if pass.Status != "proposed" || pass.Revision != 1 || count() != before || pass.Tasks[1].Risk != "high" ||
		pass.Tasks[1].Effort != "l" || pass.Tasks[0].ID != "" {
		t.Fatalf("proposed pass = %#v, items %d (want %d)", pass, count(), before)
	}
	approve := func(revision int, keys ...string) int {
		return approveDecompositionTasks(harness, epic.ID, pass.RunID, revision, keys...)
	}
	path := "/api/v1/objectives/" + epic.ID + "/decomposition/" + pass.RunID + "/approval"
	for _, attempt := range []struct{ path, body string }{
		{path, `{"revision":1,"task_keys":["docs"],"as_delegate":"zenchron-agent"}`},
		{path + "?as_delegate=zenchron-agent", `{"revision":1,"task_keys":["docs"]}`},
	} {
		if code := harness.call(http.MethodPost, attempt.path, attempt.body).Code; code != http.StatusForbidden {
			t.Fatalf("delegate approval via %s = %d, want 403", attempt.path, code)
		}
	}
	if code := harness.callFrom("203.0.113.10:41000", http.MethodPost, path, `{"revision":1,"task_keys":["docs"]}`).Code; code != http.StatusForbidden || count() != before {
		t.Fatalf("remote unauthenticated approval = %d, want 403", code)
	}
	if code := approve(1, "payments"); code != http.StatusConflict || count() != before {
		t.Fatalf("approving a Task without its unapproved dependency = %d, items %d", code, count())
	}
	// #624: the Objective was completed and accepted; approved Tasks reopen it.
	objectives := harness.store.graphs.objectives
	objectives.mu.Lock()
	completed := objectives.items[epic.ID]
	completed.Status, completed.Progress = "completed", 100
	completed.Acceptance = &objectiveAcceptance{AcceptedBy: "owner", AcceptedAt: now, Revision: completed.Revision}
	objectives.items[epic.ID] = completed
	objectives.mu.Unlock()
	if code := approve(1, "catalog", "docs"); code != http.StatusOK || count() != before+3 {
		t.Fatalf("subset approval = %d, items %d (want %d)", code, count(), before+3)
	}
	if reopened, _ := objectives.get(epic.ID); reopened.Status != "in_progress" || reopened.Acceptance != nil ||
		reopened.Revision != completed.Revision+1 {
		t.Fatalf("Objective after approving Tasks under it = %#v", reopened)
	}
	if code := approve(1, "catalog", "docs"); code != http.StatusOK || count() != before+3 {
		t.Fatalf("retried approval = %d, items %d", code, count())
	}
	if code := approve(1, "payments"); code != http.StatusConflict {
		t.Fatalf("approval at a superseded pass revision = %d, want 409", code)
	}
	current, _ := harness.store.graphs.objectives.get(epic.ID)
	approved := current.Decompositions[len(current.Decompositions)-1]
	if approved.Revision != 2 || approved.Tasks[0].ID == "" || approved.Tasks[0].ApprovedBy != "local" ||
		approved.Tasks[0].ApprovedAt == nil || approved.Tasks[1].ID != "" {
		t.Fatalf("approval record = %#v", approved.Tasks)
	}
	harness.call(http.MethodPatch, "/api/v1/objectives/"+epic.ID, `{"description":"Scope changed"}`)
	if code := approve(2, "payments"); code != http.StatusConflict || count() != before+3 {
		t.Fatalf("approval after the Objective changed = %d, want 409", code)
	}
}

// TestDecompositionApprovalDependsOnEarlierApprovedTask proves a later batch may depend on a Task an earlier batch created.
func TestDecompositionApprovalDependsOnEarlierApprovedTask(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	var epic objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&epic); err != nil {
		t.Fatal(err)
	}
	harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`)
	command := harness.claim()
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.",
		Result: `{"decomposition":{"tasks":[{"key":"catalog","title":"Catalog"},{"key":"payments","title":"Payments","depends_on":["catalog"]}]}}`})
	harness.call(http.MethodGet, "/api/v1/objectives", "")
	if code := approveDecompositionTasks(harness, epic.ID, command.ID, 1, "catalog"); code != http.StatusOK {
		t.Fatalf("first batch = %d", code)
	}
	before := len(decodeList[objective](t, harness.call(http.MethodGet, "/api/v1/objectives", "")))
	// The second batch repeats the approved key; it is a no-op and only the pending Task is created.
	if code := approveDecompositionTasks(harness, epic.ID, command.ID, 2, "catalog", "payments"); code != http.StatusOK {
		t.Fatalf("mixed second batch = %d", code)
	}
	if after := len(decodeList[objective](t, harness.call(http.MethodGet, "/api/v1/objectives", ""))); after != before+1 {
		t.Fatalf("mixed batch created %d items, want 1", after-before)
	}
	current, _ := harness.store.graphs.objectives.get(epic.ID)
	if current.Decompositions[0].Status != "approved" {
		t.Fatalf("fully approved pass status = %q, want approved", current.Decompositions[0].Status)
	}
	tasks := current.Decompositions[0].Tasks
	payments, _ := harness.store.graphs.objectives.get(tasks[1].ID)
	if len(payments.DependsOn) != 1 || payments.DependsOn[0] != tasks[0].ID {
		t.Fatalf("payments depends on %v, want [%s]", payments.DependsOn, tasks[0].ID)
	}
}

// TestDecompositionApprovalOfVanishedRunConflicts proves a pass whose run record is gone reports a conflict, not a
// permission failure.
func TestDecompositionApprovalOfVanishedRunConflicts(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	var epic objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&epic); err != nil {
		t.Fatal(err)
	}
	harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`)
	command := harness.claim()
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.",
		Result: `{"decomposition":{"tasks":[{"key":"catalog","title":"Catalog"}]}}`})
	harness.call(http.MethodGet, "/api/v1/objectives", "")
	runs := harness.store.graphs.objectives.runs
	runs.mu.Lock()
	delete(runs.items, command.ID)
	runs.mu.Unlock()
	body, _ := json.Marshal(map[string]any{"revision": 1, "task_keys": []string{"catalog"}})
	recorder := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition/"+command.ID+"/approval", string(body))
	if recorder.Code != http.StatusConflict || !strings.Contains(recorder.Body.String(), "no longer available") {
		t.Fatalf("approval of a vanished run = %d %q, want 409", recorder.Code, recorder.Body.String())
	}
}
