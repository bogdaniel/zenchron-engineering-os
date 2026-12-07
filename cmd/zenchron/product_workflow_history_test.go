package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decodeProduct(t *testing.T, response *httptest.ResponseRecorder, want int) product {
	t.Helper()
	var item product
	if response.Code != want || json.Unmarshal(response.Body.Bytes(), &item) != nil {
		t.Fatalf("HTTP %d, want %d: %s", response.Code, want, response.Body)
	}
	return item
}

func TestProductDefaultWorkflowHistoryAppendsOnlyRealChanges(t *testing.T) {
	harness := newGraphHarness(t)
	first := saveCompilableWorkflow(t, harness, "First default")
	second := saveCompilableWorkflow(t, harness, "Second default")
	harness.store.graphs.objectives.products.workflows = harness.store.graphs.workflows
	item := decodeProduct(t, harness.call(http.MethodPost, "/api/v1/products",
		`{"name":"Shop","repository_ids":[],"default_workflow_id":"`+first.ID+`"}`), http.StatusCreated)
	path := "/api/v1/products/" + item.ID
	decodeProduct(t, harness.call(http.MethodPut, path,
		`{"name":"Shop","repository_ids":[],"default_workflow_id":"`+second.ID+`"}`), http.StatusOK)
	// Edits that leave the default alone, by omission or by resending it, record nothing.
	decodeProduct(t, harness.call(http.MethodPut, path, `{"name":"Shop renamed","repository_ids":[]}`), http.StatusOK)
	decodeProduct(t, harness.call(http.MethodPut, path,
		`{"name":"Shop renamed","repository_ids":[],"default_workflow_id":"`+second.ID+`"}`), http.StatusOK)
	item = decodeProduct(t, harness.call(http.MethodPut, path,
		`{"name":"Shop renamed","repository_ids":[],"default_workflow_id":""}`), http.StatusOK)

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
	// A product created without a default has no history.
	bare := decodeProduct(t, harness.call(http.MethodPost, "/api/v1/products", `{"name":"Bare","repository_ids":[]}`),
		http.StatusCreated)
	if len(bare.WorkflowHistory) != 0 {
		t.Fatalf("product without a default recorded %#v", bare.WorkflowHistory)
	}
}

func TestProductDefaultWorkflowRefusalsRecordNothing(t *testing.T) {
	harness := newGraphHarness(t)
	flow := saveCompilableWorkflow(t, harness, "Owner default")
	other := saveCompilableWorkflow(t, harness, "Intruder default")
	harness.store.graphs.objectives.products.workflows = harness.store.graphs.workflows
	send := func(user, method, path, body string) *httptest.ResponseRecorder {
		policy := &accessFile{Users: map[string][]string{"alice": {}, "mallory": {}}}
		request := withRequestAccess(jsonRequest(method, path, strings.NewReader(body)),
			requestAccess{enforced: true, user: user, policy: policy})
		response := httptest.NewRecorder()
		harness.server.ServeHTTP(response, request)
		return response
	}
	item := decodeProduct(t, send("alice", http.MethodPost, "/api/v1/products",
		`{"name":"Alice shop","repository_ids":[],"default_workflow_id":"`+flow.ID+`"}`), http.StatusCreated)
	if len(item.WorkflowHistory) != 1 || item.WorkflowHistory[0].By != "alice" {
		t.Fatalf("creation history = %#v, want one entry by alice", item.WorkflowHistory)
	}
	path := "/api/v1/products/" + item.ID
	refusals := []struct {
		user, body string
		want       int
	}{
		{"mallory", `{"name":"Alice shop","repository_ids":[],"default_workflow_id":"` + other.ID + `"}`, http.StatusNotFound},
		{"alice", `{"name":"Alice shop","repository_ids":[],"default_workflow_id":"missing"}`, http.StatusBadRequest},
	}
	for _, refusal := range refusals {
		if response := send(refusal.user, http.MethodPut, path, refusal.body); response.Code != refusal.want {
			t.Fatalf("%s: HTTP %d, want %d", refusal.user, response.Code, refusal.want)
		}
	}
	var listed []product
	response := send("alice", http.MethodGet, "/api/v1/products", "")
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &listed) != nil || len(listed) != 1 {
		t.Fatalf("list products: HTTP %d %s", response.Code, response.Body)
	}
	if stored := listed[0]; stored.DefaultWorkflowID != flow.ID || len(stored.WorkflowHistory) != 1 {
		t.Fatalf("refused change altered the record: %#v", listed[0])
	}
}
