package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decodeObjective(t *testing.T, response *httptest.ResponseRecorder, want int) objective {
	t.Helper()
	var item objective
	if response.Code != want || json.Unmarshal(response.Body.Bytes(), &item) != nil {
		t.Fatalf("HTTP %d, want %d: %s", response.Code, want, response.Body)
	}
	return item
}

func TestWorkflowBindingHistoryAppendsEachChangeInOrder(t *testing.T) {
	harness := newGraphHarness(t)
	first := saveCompilableWorkflow(t, harness, "First flow")
	second := saveCompilableWorkflow(t, harness, "Second flow")
	harness.store.graphs.objectives.products.workflows = harness.store.graphs.workflows
	item := decodeObjective(t, harness.call(http.MethodPost, "/api/v1/objectives",
		`{"title":"Bound","workflow_id":"`+first.ID+`"}`), http.StatusCreated)
	path := "/api/v1/objectives/" + item.ID
	decodeObjective(t, harness.call(http.MethodPatch, path, `{"workflow_id":"`+second.ID+`"}`), http.StatusOK)
	// An edit that leaves the binding alone records nothing.
	decodeObjective(t, harness.call(http.MethodPatch, path, `{"title":"Bound again"}`), http.StatusOK)
	item = decodeObjective(t, harness.call(http.MethodPatch, path, `{"workflow_id":""}`), http.StatusOK)

	want := []workflowBindingChange{{To: first.ID, Version: first.Version},
		{From: first.ID, To: second.ID, Version: second.Version}, {From: second.ID}}
	if len(item.WorkflowHistory) != len(want) {
		t.Fatalf("history = %#v, want %d entries", item.WorkflowHistory, len(want))
	}
	for index, change := range item.WorkflowHistory {
		if change.From != want[index].From || change.To != want[index].To || change.Version != want[index].Version ||
			change.At.IsZero() || (index > 0 && change.At.Before(item.WorkflowHistory[index-1].At)) {
			t.Fatalf("history[%d] = %#v, want %#v in time order", index, change, want[index])
		}
	}
	if want[0].Version == 0 || want[1].Version == 0 {
		t.Fatalf("saved workflows must carry a version: %#v", want)
	}
	// The history is part of the persisted record, not only the response.
	objectives := harness.store.graphs.objectives
	objectives.mu.RLock()
	stored := len(objectives.items[item.ID].WorkflowHistory)
	objectives.mu.RUnlock()
	if stored != len(want) {
		t.Fatalf("stored history has %d entries, want %d", stored, len(want))
	}
}

func TestWorkflowBindingChangeByAnotherUserIsRefusedAndNotRecorded(t *testing.T) {
	harness := newGraphHarness(t)
	flow := saveCompilableWorkflow(t, harness, "Owner flow")
	other := saveCompilableWorkflow(t, harness, "Intruder flow")
	harness.store.graphs.objectives.products.workflows = harness.store.graphs.workflows
	send := func(user, method, path, body string) *httptest.ResponseRecorder {
		policy := &accessFile{Users: map[string][]string{"alice": {}, "mallory": {}}}
		request := withRequestAccess(jsonRequest(method, path, strings.NewReader(body)),
			requestAccess{enforced: true, user: user, policy: policy})
		response := httptest.NewRecorder()
		harness.server.ServeHTTP(response, request)
		return response
	}
	item := decodeObjective(t, send("alice", http.MethodPost, "/api/v1/objectives",
		`{"title":"Alice's work","workflow_id":"`+flow.ID+`"}`), http.StatusCreated)
	if len(item.WorkflowHistory) != 1 || item.WorkflowHistory[0].By != "alice" {
		t.Fatalf("creation history = %#v, want one entry by alice", item.WorkflowHistory)
	}
	if response := send("mallory", http.MethodPatch, "/api/v1/objectives/"+item.ID,
		`{"workflow_id":"`+other.ID+`"}`); response.Code != http.StatusNotFound {
		t.Fatalf("override by a user without access = HTTP %d, want 404", response.Code)
	}
	objectives := harness.store.graphs.objectives
	objectives.mu.RLock()
	stored := objectives.items[item.ID]
	objectives.mu.RUnlock()
	if stored.WorkflowID != flow.ID || len(stored.WorkflowHistory) != 1 {
		t.Fatalf("refused override changed the record: %q %#v", stored.WorkflowID, stored.WorkflowHistory)
	}
}

func TestWorkflowBindingTieResolvesDeterministicallyAndPinsTheVersion(t *testing.T) {
	harness := newGraphHarness(t)
	itemFlow := saveCompilableWorkflow(t, harness, "Item flow")
	requestFlow := saveCompilableWorkflow(t, harness, "Request flow")
	productFlow := saveCompilableWorkflow(t, harness, "Product flow")
	products := harness.store.graphs.objectives.products
	products.workflows = harness.store.graphs.workflows
	shop := product{ID: strings.Repeat("e", 32), Name: "Tie shop", DefaultWorkflowID: productFlow.ID,
		RepositoryIDs: []string{}, CreatedAt: itemFlow.UpdatedAt, UpdatedAt: itemFlow.UpdatedAt}
	products.mu.Lock()
	products.items[shop.ID] = shop
	products.mu.Unlock()
	item := decodeObjective(t, harness.call(http.MethodPost, "/api/v1/objectives",
		`{"title":"Both bound","product_id":"`+shop.ID+`","workflow_id":"`+itemFlow.ID+`"}`), http.StatusCreated)
	harness.objectiveID = item.ID
	// Item and product both bind: the item wins, every time.
	for attempt := range 3 {
		plan, response := harness.propose(`{"project_id":"` + testProjectID + `"}`)
		if response.StatusCode != http.StatusCreated || plan.WorkflowID != itemFlow.ID ||
			plan.WorkflowSource != `objective "Both bound"` || plan.WorkflowVersion != itemFlow.Version {
			t.Fatalf("attempt %d: HTTP %d %q from %q v%d, want the item binding v%d", attempt, response.StatusCode,
				plan.WorkflowID, plan.WorkflowSource, plan.WorkflowVersion, itemFlow.Version)
		}
	}
	// An explicit request outranks every stored binding and says so.
	plan, response := harness.propose(`{"project_id":"` + testProjectID + `","workflow_id":"` + requestFlow.ID + `"}`)
	if response.StatusCode != http.StatusCreated || plan.WorkflowID != requestFlow.ID || plan.WorkflowSource != "request" {
		t.Fatalf("explicit request = HTTP %d %q from %q", response.StatusCode, plan.WorkflowID, plan.WorkflowSource)
	}
}
