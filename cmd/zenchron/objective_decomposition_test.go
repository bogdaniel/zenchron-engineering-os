package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestObjectiveDecompositionCreatesOrderedBacklogOnceAndRejectsInvalidResults(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	var epic objective
	if err := json.NewDecoder(response.Body).Decode(&epic); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: HTTP %d %v", response.Code, err)
	}
	path := "/api/v1/objectives/" + epic.ID + "/decomposition"
	before := len(decodeList[objective](t, harness.call(http.MethodGet, "/api/v1/objectives", "")))
	request := func() int {
		return harness.call(http.MethodPost, path, `{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`).Code
	}
	if code := harness.call(http.MethodPost, path, `{"agent_id":"`+harness.profile.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusConflict {
		t.Fatalf("decomposition with a code-writing profile = %d, want 409", code)
	}
	if code := request(); code != http.StatusCreated {
		t.Fatalf("request decomposition = %d", code)
	}
	if code := request(); code != http.StatusConflict {
		t.Fatalf("second concurrent decomposition = %d, want 409", code)
	}
	list := func() []objective {
		t.Helper()
		return decodeList[objective](t, harness.call(http.MethodGet, "/api/v1/objectives", ""))
	}

	command := harness.claim()
	if !strings.Contains(command.Prompt, "Checkout") || !strings.Contains(command.Prompt, `"decomposition"`) {
		t.Fatalf("decomposition prompt lacks the objective or contract:\n%s", command.Prompt)
	}
	result := `{"decomposition":{"tasks":[
		{"key":"catalog","title":"Product catalog","description":"Read models","subtasks":["Schema","API"]},
		{"key":"payments","title":"Payments","depends_on":["catalog"]}]}}`
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.", Result: result})
	if got := len(list()); got != before {
		t.Fatalf("a proposed pass created %d items before approval", got-before)
	}
	if code := approveDecompositionTasks(harness, epic.ID, command.ID, 1, "catalog", "payments"); code != http.StatusOK {
		t.Fatalf("approve all = %d", code)
	}
	items := list()
	byTitle := map[string]objective{}
	for _, item := range items {
		byTitle[item.Title] = item
	}
	catalog, payments, schema := byTitle["Product catalog"], byTitle["Payments"], byTitle["Schema"]
	if catalog.Kind != kindTask || catalog.ParentID != epic.ID || catalog.ProductID != productID ||
		schema.Kind != kindSubtask || schema.ParentID != catalog.ID || len(payments.DependsOn) != 1 ||
		payments.DependsOn[0] != catalog.ID || catalog.DecomposedByRun != command.ID || catalog.Owner != "" {
		t.Fatalf("backlog = %#v", byTitle)
	}
	if len(items) != before+4 || len(list()) != before+4 {
		t.Fatalf("backlog was not admitted exactly once: %d items", len(items))
	}

	if code := request(); code != http.StatusCreated {
		t.Fatalf("second decomposition = %d", code)
	}
	second := harness.claim()
	harness.report(second, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.",
		Result: `{"decomposition":{"tasks":[{"key":"a","title":"Orphan","depends_on":["missing"]}]}}`})
	if got := len(list()); got != before+4 {
		t.Fatalf("an invalid result created items: %d", got)
	}
	reloaded, _ := harness.store.graphs.objectives.get(epic.ID)
	if last := reloaded.Decompositions[len(reloaded.Decompositions)-1]; last.Status != "failed" || len(last.Problems) == 0 {
		t.Fatalf("invalid pass = %#v", last)
	}
}
