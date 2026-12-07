package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestWorkflowBindingPrefersNearestItemThenProductAndRejectsBrokenBindings(t *testing.T) {
	harness := newGraphHarness(t)
	productDefault := saveCompilableWorkflow(t, harness, "Product default")
	objectiveFlow := saveCompilableWorkflow(t, harness, "Objective flow")
	taskFlow := saveCompilableWorkflow(t, harness, "Task flow")
	products := harness.store.graphs.objectives.products
	products.workflows = harness.store.graphs.workflows
	configured := product{ID: strings.Repeat("d", 32), Name: "Shop", DefaultWorkflowID: productDefault.ID,
		RepositoryIDs: []string{}, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	products.mu.Lock()
	products.items[configured.ID] = configured
	products.mu.Unlock()
	create := func(body string) objective {
		t.Helper()
		response := harness.call(http.MethodPost, "/api/v1/objectives", body)
		var item objective
		if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create %s: HTTP %d %v", body, response.Code, err)
		}
		return item
	}
	product := `"product_id":"` + configured.ID + `"`
	epic := create(`{"title":"Checkout",` + product + `,"workflow_id":"` + objectiveFlow.ID + `"}`)
	inherited := create(`{"title":"Payments","kind":"task",` + product + `,"parent_id":"` + epic.ID + `"}`)
	overridden := create(`{"title":"Couriers","kind":"task",` + product + `,"parent_id":"` + epic.ID + `","workflow_id":"` + taskFlow.ID + `"}`)
	var discovery workflow
	created := harness.call(http.MethodPost, "/api/v1/workflows", `{"name":"Client discovery","description":"Interview","scope":"discovery"}`)
	if err := json.NewDecoder(created.Body).Decode(&discovery); err != nil || created.Code != http.StatusCreated || discovery.Scope != scopeDiscovery {
		t.Fatalf("create discovery workflow = %d %#v", created.Code, discovery)
	}
	if response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Wrong purpose","kind":"task",`+product+`,"workflow_id":"`+discovery.ID+`"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("binding a discovery workflow to engineering work = %d, want 400", response.Code)
	}
	if response := harness.call(http.MethodPost, "/api/v1/workflows", `{"name":"Odd","description":"","scope":"marketing"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("unknown workflow scope = %d, want 400", response.Code)
	}
	harness.objectiveID = epic.ID
	if response := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/plans",
		`{"project_id":"`+testProjectID+`","workflow_id":"`+discovery.ID+`"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("compiling a discovery workflow into a plan = %d, want 400", response.Code)
	}
	if response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Bad","kind":"task",`+product+`,"workflow_id":"missing-flow"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("binding an unsaved workflow = %d, want 400", response.Code)
	}
	broken := create(`{"title":"Reports","kind":"task",` + product + `,"parent_id":"` + epic.ID + `"}`)
	// A binding can still break later (for example restored state naming a removed workflow); proposals report it.
	objectives := harness.store.graphs.objectives
	objectives.mu.Lock()
	stale := objectives.items[broken.ID]
	stale.WorkflowID = "missing-flow"
	objectives.items[broken.ID] = stale
	objectives.mu.Unlock()
	standalone := create(`{"title":"Inventory","kind":"task",` + product + `}`)

	for _, want := range []struct {
		item     objective
		workflow string
		source   string
	}{
		{inherited, objectiveFlow.ID, `objective "Checkout"`},
		{overridden, taskFlow.ID, `task "Couriers"`},
		{standalone, productDefault.ID, "product default"},
	} {
		harness.objectiveID = want.item.ID
		plan, response := harness.propose(`{"project_id":"` + testProjectID + `"}`)
		if response.StatusCode != http.StatusCreated || plan.WorkflowID != want.workflow || plan.WorkflowSource != want.source {
			t.Fatalf("%s: HTTP %d workflow %q source %q, want %q from %s", want.item.Title, response.StatusCode,
				plan.WorkflowID, plan.WorkflowSource, want.workflow, want.source)
		}
	}
	harness.objectiveID = broken.ID
	response := harness.call(http.MethodPost, "/api/v1/objectives/"+broken.ID+"/plans", `{"project_id":"`+testProjectID+`"}`)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `task "Reports"`) {
		t.Fatalf("broken binding = HTTP %d %s; want an error naming the binding, not a fallback", response.Code, response.Body)
	}
}

// #626: a bound workflow cannot weaken the product's engineering policy. A binding resolved to a workflow without the
// reviews the policy requires is refused with the unmet obligation, exactly as an explicitly chosen workflow is.
func TestWorkflowBindingCannotWeakenEngineeringPolicy(t *testing.T) {
	harness := newGraphHarness(t)
	unreviewed := saveCompilableWorkflow(t, harness, "Build without review")
	products := harness.store.graphs.objectives.products
	products.workflows = harness.store.graphs.workflows
	shop := product{ID: strings.Repeat("d", 32), Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	products.mu.Lock()
	products.items[shop.ID] = shop
	products.mu.Unlock()
	if code := harness.call(http.MethodPut, "/api/v1/products/"+shop.ID+"/engineering-policy", `{"min_reviews":1}`).Code; code != http.StatusOK {
		t.Fatalf("save policy = %d", code)
	}
	response := harness.call(http.MethodPost, "/api/v1/objectives",
		`{"title":"Checkout","product_id":"`+shop.ID+`","workflow_id":"`+unreviewed.ID+`"}`)
	var bound objective
	if err := json.NewDecoder(response.Body).Decode(&bound); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create bound objective: HTTP %d %v", response.Code, err)
	}
	harness.objectiveID = bound.ID
	response = harness.call(http.MethodPost, "/api/v1/objectives/"+bound.ID+"/plans", `{"project_id":"`+testProjectID+`"}`)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "engineering policy v1 requires 1 review(s)") {
		t.Fatalf("plan from a binding weaker than policy = HTTP %d %s; want a refusal naming the obligation", response.Code, response.Body)
	}
	var plans []objectivePlan
	listed := harness.call(http.MethodGet, "/api/v1/objectives/"+bound.ID+"/plans", "")
	if err := json.NewDecoder(listed.Body).Decode(&plans); err != nil || len(plans) != 0 {
		t.Fatalf("refused binding persisted plans: %d %v (HTTP %d)", len(plans), err, listed.Code)
	}
}
