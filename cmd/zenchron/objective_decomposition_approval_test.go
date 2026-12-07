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
	body := `{"revision":1,"task_keys":["docs"],"as_delegate":"zenchron-agent"}`
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition/"+pass.RunID+"/approval", body).Code; code != http.StatusForbidden {
		t.Fatalf("delegate approval = %d, want 403", code)
	}
	if code := approve(1, "payments"); code != http.StatusConflict || count() != before {
		t.Fatalf("approving a Task without its unapproved dependency = %d, items %d", code, count())
	}
	if code := approve(1, "catalog", "docs"); code != http.StatusOK || count() != before+3 {
		t.Fatalf("subset approval = %d, items %d (want %d)", code, count(), before+3)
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
	if code := approveDecompositionTasks(harness, epic.ID, command.ID, 2, "payments"); code != http.StatusOK {
		t.Fatalf("second batch = %d", code)
	}
	current, _ := harness.store.graphs.objectives.get(epic.ID)
	tasks := current.Decompositions[0].Tasks
	payments, _ := harness.store.graphs.objectives.get(tasks[1].ID)
	if len(payments.DependsOn) != 1 || payments.DependsOn[0] != tasks[0].ID {
		t.Fatalf("payments depends on %v, want [%s]", payments.DependsOn, tasks[0].ID)
	}
}
