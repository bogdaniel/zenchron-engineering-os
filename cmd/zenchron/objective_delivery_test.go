package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestObjectiveDeliveryOrdersChildTasksByDependenciesAndPlans(t *testing.T) {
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
	catalog := create(`{"title":"Catalog","kind":"task","parent_id":"` + epic.ID + `"}`)
	payments := create(`{"title":"Payments","kind":"task","parent_id":"` + epic.ID + `","depends_on":["` + catalog.ID + `"]}`)
	reports := create(`{"title":"Reports","kind":"task","parent_id":"` + epic.ID + `"}`)
	states := func() map[string]childDelivery {
		t.Helper()
		rows := decodeList[childDelivery](t, harness.call(http.MethodGet, "/api/v1/objectives/"+epic.ID+"/delivery", ""))
		byID := map[string]childDelivery{}
		for _, row := range rows {
			byID[row.ID] = row
		}
		return byID
	}
	got := states()
	if got[catalog.ID].State != deliveryReady || got[reports.ID].State != deliveryReady ||
		got[payments.ID].State != deliveryBlocked || got[payments.ID].Reason != "waits for Catalog" {
		t.Fatalf("initial delivery = %#v", got)
	}

	// Readiness is enforced by the server, not only shown: a blocked child cannot be planned.
	harness.objectiveID = payments.ID
	if _, response := harness.propose(harness.planBody(unitJSON("work", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "work"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID,
			"integrate"))); response.StatusCode != http.StatusConflict {
		t.Fatalf("proposing a plan for a blocked child = %d, want 409", response.StatusCode)
	}
	harness.objectiveID = catalog.ID
	plan, response := harness.propose(harness.planBody(unitJSON("work", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "work"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose catalog plan = %d", response.StatusCode)
	}
	if row := states()[catalog.ID]; row.State != deliveryPlanned || row.PlanRevision != plan.Revision {
		t.Fatalf("planned catalog = %#v", row)
	}
	if _, status := harness.approve(plan.Revision); status != http.StatusCreated {
		t.Fatalf("approve catalog plan = %d", status)
	}
	if row := states()[catalog.ID]; row.State != deliveryExecuting || row.GraphID == "" || row.Accepted || row.PullRequestURL != "" {
		t.Fatalf("executing catalog = %#v", row)
	}
	// The provider-reported cost of the child's runs is rolled up; a run without a reported cost is counted as unknown.
	cost := 0.25
	harness.report(harness.claim(), workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.",
		Usage: &workerapi.Usage{InputTokens: new(int64(10)), OutputTokens: new(int64(5)), CostUSD: &cost}})
	if row := states()[catalog.ID]; row.CostUSD != 0.25 || row.CostKnownRuns != 1 {
		t.Fatalf("cost roll-up = %#v", row)
	}
	harness.call(http.MethodPatch, "/api/v1/objectives/"+catalog.ID, `{"status":"completed"}`)
	if got := states(); got[catalog.ID].State != deliveryCompleted || got[payments.ID].State != deliveryReady {
		t.Fatalf("after catalog completed = %#v", got)
	}
	harness.objectiveID = payments.ID
	paymentsPlan, response := harness.propose(harness.planBody(unitJSON("work", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "work"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose payments plan = %d", response.StatusCode)
	}
	// The dependency reopens after the proposal: approval must be refused, not just shown as blocked.
	harness.call(http.MethodPatch, "/api/v1/objectives/"+catalog.ID, `{"status":"in_progress"}`)
	if _, status := harness.approve(paymentsPlan.Revision); status != http.StatusConflict {
		t.Fatalf("approving a plan whose dependency reopened = %d, want 409", status)
	}

	// A dependency that reopens while the graph runs holds every unit not yet dispatched; running work continues.
	// Catalog's own graph is cancelled first so its queued unit is not the next claim.
	harness.call(http.MethodPost, "/api/v1/work-graphs/"+states()[catalog.ID].GraphID+"/cancel", "")
	harness.call(http.MethodPatch, "/api/v1/objectives/"+catalog.ID, `{"status":"completed"}`)
	if _, status := harness.approve(paymentsPlan.Revision); status != http.StatusCreated {
		t.Fatalf("approve payments plan = %d", status)
	}
	work := harness.claimUnit("work")
	harness.call(http.MethodPatch, "/api/v1/objectives/"+catalog.ID, `{"status":"in_progress"}`)
	harness.handOff(work, commit(4), "work")
	if unit := harness.unit("integrate"); unit.State != unitWaiting {
		t.Fatalf("integration was dispatched while a dependency is open again: %s", unit.State)
	}
	if row := states()[payments.ID]; row.State != deliveryBlocked || row.Reason != "waits for Catalog" || row.GraphID == "" {
		t.Fatalf("delivery must show the reopened dependency before the running graph: %#v", row)
	}
	harness.call(http.MethodPatch, "/api/v1/objectives/"+catalog.ID, `{"status":"completed"}`)
	if unit := harness.unit("integrate"); unit.State != unitQueued {
		t.Fatalf("integration did not resume after the dependency completed: %s", unit.State)
	}
	// Work already queued is not leased while the dependency is open again; it is leased once it completes.
	harness.call(http.MethodPatch, "/api/v1/objectives/"+catalog.ID, `{"status":"in_progress"}`)
	harness.nothingToClaim()
	harness.call(http.MethodPatch, "/api/v1/objectives/"+catalog.ID, `{"status":"completed"}`)
	if integration := harness.claimUnit("integrate"); integration.ID == "" {
		t.Fatal("queued integration was not leased after the dependency completed")
	}
}

// #630: usage and cost of a child are counted once per run, even when two plan revisions name the same WorkGraph, and
// runs without reported usage or cost are counted as unknown rather than as zero.
func TestDeliveryUsageCountsEachRunOnceAndKeepsUnknownsExplicit(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "",
			"review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	cost, cached := 0.5, int64(600)
	api := harness.claimUnit("api")
	harness.report(api, workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Output: "Done.",
		Verification: workerapi.VerificationPassed, Result: `{"handoff":{"summary":"api"}}`,
		Usage: &workerapi.Usage{InputTokens: new(int64(1000)), OutputTokens: new(int64(100)), CostUSD: &cost,
			CachedInputTokens: &cached}})
	review := harness.claimUnit("review-api")
	harness.report(review, workerapi.AgentRunResult{BaseCommit: commit(1), Output: "Reviewed.", Result: `{"review":{"verdict":"accept"}}`})
	// A second plan revision naming the same graph must not double-count its runs.
	harness.store.graphs.mu.Lock()
	plans := harness.store.graphs.plans[harness.objectiveID]
	plans = append(plans, plans[len(plans)-1])
	harness.store.graphs.plans[harness.objectiveID] = plans
	harness.store.graphs.mu.Unlock()
	row := childDelivery{ID: harness.objectiveID}
	harness.store.graphs.mu.Lock()
	harness.store.graphs.addEvidenceLocked(&row)
	harness.store.graphs.mu.Unlock()
	if row.InputTokens != 1000 || row.OutputTokens != 100 || row.CostUSD != cost || row.CostKnownRuns != 1 ||
		// The review reported no usage and the queued integration has none yet: two unknown, never zero.
		row.UsageUnknownRuns != 2 || row.CostUnknownRuns != 2 || len(row.GraphIDs) != 2 || row.GraphIDs[0] != graph.ID ||
		row.CachedInputTokens != 600 || row.CacheUnknownRuns != 2 {
		t.Fatalf("delivery evidence = %+v", row)
	}
}

// #276: a worker cannot report more cached input than input, or a negative amount.
func TestRunResultRefusesImpossibleCachedInput(t *testing.T) {
	for _, cached := range []int64{-1, 11} {
		result := workerapi.AgentRunResult{Status: "succeeded", Attempts: 1,
			Usage: &workerapi.Usage{InputTokens: new(int64(10)), OutputTokens: new(int64(1)), CachedInputTokens: &cached}}
		if validAgentRunResult(result) {
			t.Errorf("cached input %d of 10 was accepted", cached)
		}
	}
	cached := int64(10)
	if !validAgentRunResult(workerapi.AgentRunResult{Status: "succeeded", Attempts: 1,
		Usage: &workerapi.Usage{InputTokens: new(int64(10)), OutputTokens: new(int64(1)), CachedInputTokens: &cached}}) {
		t.Error("fully cached input was refused")
	}
}
