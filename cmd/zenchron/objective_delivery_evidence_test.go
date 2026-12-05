package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// A completed child keeps the evidence of every delivery cycle: each graph, each published pull request once, and
// cost from each run once, with this month's cost separate from the all-time total.
func TestCompletedChildKeepsEvidenceAcrossDeliveryCycles(t *testing.T) {
	harness := newGraphHarness(t)
	create := func(body string) objective {
		t.Helper()
		var item objective
		response := harness.call(http.MethodPost, "/api/v1/objectives", body)
		if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create %s: HTTP %d %v", body, response.Code, err)
		}
		return item
	}
	epic := create(`{"title":"Checkout"}`)
	child := create(`{"title":"Payments","kind":"task","parent_id":"` + epic.ID + `"}`)
	harness.call(http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"status":"completed"}`)
	oldGraph, currentGraph := commit(31)[:32], commit(32)[:32]
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.plans[child.ID] = []objectivePlan{
		{ObjectiveID: child.ID, Revision: 1, Status: planApproved, GraphID: oldGraph},
		{ObjectiveID: child.ID, Revision: 2, Status: planApproved, GraphID: currentGraph},
	}
	graphs.graphs[oldGraph] = &workGraph{ID: oldGraph, ObjectiveID: child.ID, Status: graphFailed,
		Units: []workUnit{{Key: "integrate", PullRequestURL: "https://github.com/acme/shop/pull/1"}}}
	graphs.graphs[currentGraph] = &workGraph{ID: currentGraph, ObjectiveID: child.ID, Status: graphCompleted,
		Units: []workUnit{{Key: "api", PullRequestURL: "https://github.com/acme/shop/pull/2"},
			{Key: "integrate", PullRequestURL: "https://github.com/acme/shop/pull/2"}}}
	graphs.mu.Unlock()
	cost := func(value float64) *workerapi.Usage { return &workerapi.Usage{CostUSD: &value} }
	now := time.Now().UTC()
	runs := harness.store
	runs.mu.Lock()
	runs.items[commit(41)[:32]] = agentRun{ID: commit(41)[:32], GraphID: oldGraph, UnitKey: "integrate", Usage: cost(1), CreatedAt: now.AddDate(0, -2, 0)}
	runs.items[commit(42)[:32]] = agentRun{ID: commit(42)[:32], GraphID: currentGraph, UnitKey: "api", Usage: cost(2), CreatedAt: now}
	runs.items[commit(43)[:32]] = agentRun{ID: commit(43)[:32], GraphID: currentGraph, UnitKey: "integrate", CreatedAt: now}
	runs.mu.Unlock()

	rows := decodeList[childDelivery](t, harness.call(http.MethodGet, "/api/v1/objectives/"+epic.ID+"/delivery", ""))
	row := rows[0]
	if row.State != deliveryCompleted || row.GraphID != currentGraph || !slices.Equal(row.GraphIDs, []string{oldGraph, currentGraph}) ||
		!slices.Equal(row.PullRequestURLs, []string{"https://github.com/acme/shop/pull/1", "https://github.com/acme/shop/pull/2"}) ||
		row.CostUSD != 3 || row.CostKnownRuns != 2 || row.CostUnknownRuns != 1 || row.CostThisMonthUSD != 2 {
		t.Fatalf("completed child evidence = %#v", row)
	}
}
