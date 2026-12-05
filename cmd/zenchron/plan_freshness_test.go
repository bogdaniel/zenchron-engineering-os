package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A plan is approved only against the item revision and effective workflow binding it was proposed for.
func TestPlanApprovalRefusesAChangedItemOrBinding(t *testing.T) {
	harness := newGraphHarness(t)
	epicFlow := saveCompilableWorkflow(t, harness, "Epic flow")
	otherFlow := saveCompilableWorkflow(t, harness, "Other flow")
	products := harness.store.graphs.objectives.products
	products.workflows = harness.store.graphs.workflows
	configured := product{ID: strings.Repeat("d", 32), Name: "Shop", RepositoryIDs: []string{},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	products.mu.Lock()
	products.items[configured.ID] = configured
	products.mu.Unlock()
	create := func(body string) objective {
		t.Helper()
		var item objective
		response := harness.call(http.MethodPost, "/api/v1/objectives", body)
		if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create %s: HTTP %d %v", body, response.Code, err)
		}
		return item
	}
	inProduct := `"product_id":"` + configured.ID + `"`
	epic := create(`{"title":"Checkout",` + inProduct + `,"workflow_id":"` + epicFlow.ID + `"}`)
	task := create(`{"title":"Payments","kind":"task",` + inProduct + `,"parent_id":"` + epic.ID + `"}`)

	// The binding the plan was compiled from changes on an ancestor after the proposal.
	harness.objectiveID = task.ID
	plan, response := harness.propose(`{"project_id":"` + testProjectID + `"}`)
	if response.StatusCode != http.StatusCreated || plan.WorkflowID != epicFlow.ID || plan.ObjectiveRevision != task.Revision {
		t.Fatalf("propose = HTTP %d workflow %q revision %d", response.StatusCode, plan.WorkflowID, plan.ObjectiveRevision)
	}
	if code := harness.call(http.MethodPatch, "/api/v1/objectives/"+epic.ID, `{"workflow_id":"`+otherFlow.ID+`"}`).Code; code != http.StatusOK {
		t.Fatalf("rebind epic = %d", code)
	}
	if _, status := harness.approve(plan.Revision); status != http.StatusConflict {
		t.Fatalf("approving a plan whose effective workflow changed = %d, want 409", status)
	}

	// The item itself changes after the proposal.
	plan, _ = harness.propose(`{"project_id":"` + testProjectID + `"}`)
	if code := harness.call(http.MethodPatch, "/api/v1/objectives/"+task.ID,
		`{"description":"Now also refunds.","expected_revision":1}`).Code; code != http.StatusOK {
		t.Fatalf("edit task = %d", code)
	}
	if _, status := harness.approve(plan.Revision); status != http.StatusConflict {
		t.Fatalf("approving a plan for an item edited since = %d, want 409", status)
	}
	if _, exists := harness.store.graphs.executingPlanLocked(task.ID); exists {
		t.Fatal("a stale plan started a work graph")
	}
}
