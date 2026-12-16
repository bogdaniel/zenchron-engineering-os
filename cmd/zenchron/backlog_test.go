package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// #59/#269: under a delegation that advances the backlog, Zenchron proposes the highest-priority unblocked item without
// a person choosing it, respects the active-item limit, and proposes a dependent item once its dependency completes.
// Nothing is proposed outside such a delegation, and an item is never proposed twice.
func TestApprovedBacklogAdvancesInPriorityOrderAndUnblocksDependents(t *testing.T) {
	harness := newGraphHarness(t)
	flow := saveCompilableWorkflow(t, harness, "Backlog flow")
	products := harness.store.graphs.objectives.products
	products.workflows = harness.store.graphs.workflows
	productID := strings.Repeat("d", 32)
	now := time.Now().UTC()
	products.mu.Lock()
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		DefaultWorkflowID: flow.ID, CreatedAt: now, UpdatedAt: now}
	products.mu.Unlock()
	create := func(title, due string, dependsOn ...string) objective {
		body, _ := json.Marshal(map[string]any{"title": title, "kind": "task", "product_id": productID, "due_date": due,
			"depends_on": dependsOn})
		var item objective
		response := harness.call(http.MethodPost, "/api/v1/objectives", string(body))
		if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create %s: HTTP %d %v", title, response.Code, err)
		}
		return item
	}
	schema := create("Schema", "2026-12-11")
	api := create("API", "2026-12-12", schema.ID)
	docs := create("Docs", "2026-12-30")
	graphs := harness.store.graphs
	pass := func() { graphs.advanceBacklog(requestAccess{}) }
	plansOf := func(id string) []objectivePlan {
		graphs.mu.Lock()
		defer graphs.mu.Unlock()
		return graphs.plans[id]
	}
	backlog := func() map[string]backlogEntry {
		var entries []backlogEntry
		response := harness.call(http.MethodGet, "/api/v1/products/"+productID+"/backlog", "")
		if err := json.NewDecoder(response.Body).Decode(&entries); err != nil || response.Code != http.StatusOK {
			t.Fatalf("backlog: HTTP %d %v", response.Code, err)
		}
		byID := map[string]backlogEntry{}
		for _, entry := range entries {
			byID[entry.ItemID] = entry
		}
		return byID
	}

	// A plan-approval delegation alone selects no work: issue or item existence is not execution authorization.
	delegate := func(advance bool, maxActive int) {
		body, _ := json.Marshal(planDelegation{WorkflowIDs: []string{flow.ID}, AgentIDs: []string{harness.profile.ID,
			harness.reviewer.ID}, RepositoryIDs: []string{testProjectID}, MaxParallel: 4, MaxPlansPerItem: 2,
			MaxRunsPerMonth: 50, AdvanceBacklog: advance, MaxActiveItems: maxActive})
		if code := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delegation", string(body)).Code; code != http.StatusOK {
			t.Fatalf("delegate = %d", code)
		}
	}
	delegate(false, 0)
	pass()
	if len(plansOf(schema.ID)) != 0 || len(backlog()) != 0 {
		t.Fatal("work was selected without a backlog delegation")
	}
	if code := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delegation",
		`{"workflow_ids":["`+flow.ID+`"],"agent_ids":["`+harness.profile.ID+`"],"repository_ids":["`+testProjectID+
			`"],"max_parallel":1,"max_plans_per_item":1,"max_runs_per_month":1,"advance_backlog":true}`).Code; code != http.StatusBadRequest {
		t.Fatalf("advance_backlog without max_active_items = %d, want 400", code)
	}

	// One active item at a time: the earliest-due unblocked item is proposed; its dependent is blocked.
	delegate(true, 1)
	pass()
	pass() // a repeated pass proposes nothing twice
	if plans := plansOf(schema.ID); len(plans) != 1 || plans[0].AutoProposedBy != localOperator ||
		plans[0].WorkflowID != flow.ID || plans[0].Status != planProposed {
		t.Fatalf("schema plans = %#v", plans)
	}
	state := backlog()
	if state[schema.ID].State != backlogActive || state[api.ID].State != backlogBlocked ||
		!strings.Contains(state[api.ID].Reason, `"Schema"`) || state[docs.ID].State != backlogDeferred ||
		state[docs.ID].Reason != "the delegation's active-item limit is reached (1 of 1)" ||
		len(plansOf(docs.ID)) != 0 {
		t.Fatalf("backlog = %#v", state)
	}

	// Completing the dependency (as delivery reconciliation does after an authorized merge) unblocks API, which is
	// due before Docs and is selected next without a person choosing it.
	objectives := graphs.objectives
	objectives.mu.Lock()
	completed := objectives.items[schema.ID]
	completed.Status, completed.Progress = "completed", 100
	objectives.items[schema.ID] = completed
	objectives.mu.Unlock()
	pass()
	if plans := plansOf(api.ID); len(plans) != 1 || plans[0].AutoProposedBy == "" {
		t.Fatalf("api plans after its dependency completed = %#v", plans)
	}
	if state := backlog(); state[schema.ID].State != backlogCompleted || state[api.ID].State != backlogActive ||
		state[docs.ID].State != backlogDeferred ||
		state[docs.ID].Reason != "the delegation's active-item limit is reached (1 of 1)" {
		t.Fatalf("backlog after completion = %#v", state)
	}
	// The worker's claim carries the selected plan on through the ordinary delegated approval to execution.
	graphs.mu.Lock()
	graphs.plans[schema.ID][0].Status = planSuperseded // the completed item's plan is no longer in the way
	graphs.mu.Unlock()
	harness.answerSourceCheck(commit(9))
	build := harness.claim()
	if plans := plansOf(api.ID); plans[0].Status != planApproved || plans[0].AutoApprovedBy == "" || build.ID == "" ||
		build.VerifySource {
		t.Fatalf("api plan after a worker claim = %#v, build %#v", plans[0], build)
	}
}

// A planned item is never re-proposed automatically: a failed or cancelled graph waits for a person.
func TestBacklogLeavesFailedPlansToAPerson(t *testing.T) {
	cases := map[string]struct {
		plan        objectivePlan
		graphStatus string
		want        string
	}{
		"proposed":  {objectivePlan{Revision: 1, Status: planProposed}, "", backlogActive},
		"executing": {objectivePlan{Revision: 1, Status: planApproved}, graphActive, backlogActive},
		"merging":   {objectivePlan{Revision: 1, Status: planApproved}, graphCompleted, backlogActive},
		"failed":    {objectivePlan{Revision: 2, Status: planApproved}, graphFailed, backlogNeedsHand},
		"cancelled": {objectivePlan{Revision: 1, Status: planApproved}, graphCancelled, backlogNeedsHand},
		"archived":  {objectivePlan{Revision: 1, Status: planApproved}, "", backlogNeedsHand},
		"invalid":   {objectivePlan{Revision: 1, Status: planInvalid, Problems: []string{"x"}}, "", backlogNeedsHand},
	}
	for name, test := range cases {
		if state, reason := backlogPlannedState(test.plan, test.graphStatus); state != test.want || reason == "" {
			t.Errorf("%s = %s %q, want %s", name, state, reason, test.want)
		}
	}
}

// A refused automatic proposal is retried after backlogRetryAfter, and its text, produced with the delegating
// person's rights, is shown only to that person (#883 review).
func TestBacklogRefusalIsRetriedAndShownOnlyToTheDelegator(t *testing.T) {
	harness := newGraphHarness(t)
	flow := saveCompilableWorkflow(t, harness, "Backlog flow")
	products := harness.store.graphs.objectives.products
	products.workflows = harness.store.graphs.workflows
	productID := strings.Repeat("d", 32)
	now := time.Now().UTC()
	products.mu.Lock()
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		AccessRepositories: map[string]string{testProjectID: "github.com/acme/platform"}, DefaultWorkflowID: flow.ID, CreatedAt: now, UpdatedAt: now,
		Delegation: &planDelegation{DelegatedBy: "owner", DelegatedAt: now, WorkflowIDs: []string{flow.ID},
			AgentIDs: []string{harness.profile.ID}, RepositoryIDs: []string{testProjectID}, MaxParallel: 1,
			MaxPlansPerItem: 1, MaxRunsPerMonth: 10, AdvanceBacklog: true, MaxActiveItems: 1}}
	products.mu.Unlock()
	objectives := harness.store.graphs.objectives
	itemID := strings.Repeat("e", 32)
	objectives.mu.Lock()
	objectives.items[itemID] = objective{ID: itemID, Title: "Schema", Kind: "task", ProductID: productID,
		Status: "on_track", CreatedAt: now, UpdatedAt: now, Revision: 1}
	objectives.mu.Unlock()
	graphs := harness.store.graphs
	refuse := func(at time.Time) {
		graphs.mu.Lock()
		graphs.backlogRefusals = map[string]backlogRefusal{itemID: {reason: "secret checkout detail", at: at}}
		graphs.mu.Unlock()
	}
	read := func(user string) backlogEntry {
		access := requestAccess{enforced: true, user: user, repositories: []string{"github.com/acme/platform"}}
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/products/"+productID+"/backlog", nil)
		request.SetPathValue("id", productID)
		graphs.listBacklog(response, withRequestAccess(request, access))
		var entries []backlogEntry
		if err := json.NewDecoder(response.Body).Decode(&entries); err != nil || len(entries) != 1 {
			t.Fatalf("backlog for %s: HTTP %d %v %d entries", user, response.Code, err, len(entries))
		}
		return entries[0]
	}
	refuse(time.Now())
	if viewer := read("viewer"); viewer.State != backlogDeferred || strings.Contains(viewer.Reason, "secret") {
		t.Fatalf("viewer sees %#v", viewer)
	}
	if owner := read("owner"); !strings.Contains(owner.Reason, "secret checkout detail") {
		t.Fatalf("delegator sees %#v", owner)
	}
	refuse(time.Now().Add(-backlogRetryAfter))
	if retried := read("owner"); retried.State != backlogEligible {
		t.Fatalf("after the retry delay = %#v, want eligible again", retried)
	}
}

// #956: an item held back by the delegation's monthly run limit is reported as deferred with that limit, not as
// eligible, and is proposed once the limit is raised.
func TestBacklogReportsTheMonthlyRunLimit(t *testing.T) {
	harness := newGraphHarness(t)
	flow := saveCompilableWorkflow(t, harness, "Backlog flow")
	graphs := harness.store.graphs
	objectives := graphs.objectives
	objectives.products.workflows = graphs.workflows
	productID := strings.Repeat("d", 32)
	now := time.Now().UTC()
	objectives.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		DefaultWorkflowID: flow.ID, CreatedAt: now, UpdatedAt: now}
	item := objectives.items[harness.objectiveID]
	item.ProductID = productID
	objectives.items[harness.objectiveID] = item
	body, _ := json.Marshal(map[string]any{"title": "Docs", "kind": "task", "product_id": productID})
	var docs objective
	if response := harness.call(http.MethodPost, "/api/v1/objectives", string(body)); response.Code != http.StatusCreated ||
		json.NewDecoder(response.Body).Decode(&docs) != nil {
		t.Fatalf("create docs: HTTP %d", response.Code)
	}
	delegate := func(maxRuns int) {
		body, _ := json.Marshal(planDelegation{WorkflowIDs: []string{flow.ID}, AgentIDs: []string{harness.profile.ID,
			harness.reviewer.ID}, RepositoryIDs: []string{testProjectID}, MaxParallel: 1, MaxPlansPerItem: 1,
			MaxRunsPerMonth: maxRuns, AdvanceBacklog: true, MaxActiveItems: 2})
		if code := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delegation", string(body)).Code; code != http.StatusOK {
			t.Fatalf("delegate = %d", code)
		}
	}
	docsEntry := func() backlogEntry {
		var entries []backlogEntry
		response := harness.call(http.MethodGet, "/api/v1/products/"+productID+"/backlog", "")
		if err := json.NewDecoder(response.Body).Decode(&entries); err != nil || response.Code != http.StatusOK {
			t.Fatalf("backlog: HTTP %d %v", response.Code, err)
		}
		for _, entry := range entries {
			if entry.ItemID == docs.ID {
				return entry
			}
		}
		t.Fatal("docs is not in the backlog")
		return backlogEntry{}
	}
	plansOf := func() int {
		graphs.mu.Lock()
		defer graphs.mu.Unlock()
		return len(graphs.plans[docs.ID])
	}

	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	api := harness.claimUnit("api")
	delegate(2)
	snapshot := graphs.backlogEntries(productID)
	// A run starting after the snapshot, as another worker's claim would, makes its eligibility stale.
	runs := harness.store
	runs.mu.Lock()
	runs.items[strings.Repeat("e", 32)] = runs.items[api.ID]
	runs.mu.Unlock()
	if count := graphs.monthRunsOfProduct(productID); count != 2 {
		t.Fatalf("monthly runs = %d, want 2", count)
	}
	graphs.proposeEligible(requestAccess{}, snapshot)
	if plansOf() != 0 {
		t.Fatal("a stale eligible snapshot proposed docs past the monthly run limit")
	}

	delegate(1)
	graphs.advanceBacklog(requestAccess{})
	if entry := docsEntry(); entry.State != backlogDeferred || entry.Reason != "the delegation's monthly run limit is reached (2 of 1)" ||
		plansOf() != 0 {
		t.Fatalf("capped docs = %#v with %d plans", entry, plansOf())
	}
	delegate(5)
	if entry := docsEntry(); entry.State != backlogEligible {
		t.Fatalf("docs under a raised limit = %#v", entry)
	}
	graphs.advanceBacklog(requestAccess{})
	if plansOf() != 1 {
		t.Fatal("docs was not proposed after the limit was raised")
	}
}

// #956: an item held back only by max_active_items is reported as deferred with that limit, not as eligible, and
// becomes eligible and is proposed once the active-item limit is raised.
func TestBacklogReportsTheActiveItemLimit(t *testing.T) {
	harness := newGraphHarness(t)
	flow := saveCompilableWorkflow(t, harness, "Backlog flow")
	graphs := harness.store.graphs
	objectives := graphs.objectives
	objectives.products.workflows = graphs.workflows
	productID := strings.Repeat("d", 32)
	now := time.Now().UTC()
	objectives.products.mu.Lock()
	objectives.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		DefaultWorkflowID: flow.ID, CreatedAt: now, UpdatedAt: now}
	objectives.products.mu.Unlock()
	create := func(title, due string) objective {
		body, _ := json.Marshal(map[string]any{"title": title, "kind": "task", "product_id": productID, "due_date": due})
		var item objective
		response := harness.call(http.MethodPost, "/api/v1/objectives", string(body))
		if response.Code != http.StatusCreated || json.NewDecoder(response.Body).Decode(&item) != nil {
			t.Fatalf("create %s: HTTP %d", title, response.Code)
		}
		return item
	}
	first := create("Schema", "2026-12-11")
	second := create("Docs", "2026-12-30")
	delegate := func(maxActive int) {
		body, _ := json.Marshal(planDelegation{WorkflowIDs: []string{flow.ID}, AgentIDs: []string{harness.profile.ID,
			harness.reviewer.ID}, RepositoryIDs: []string{testProjectID}, MaxParallel: 2, MaxPlansPerItem: 2,
			MaxRunsPerMonth: 50, AdvanceBacklog: true, MaxActiveItems: maxActive})
		if code := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delegation", string(body)).Code; code != http.StatusOK {
			t.Fatalf("delegate = %d", code)
		}
	}
	entryOf := func(id string) backlogEntry {
		var entries []backlogEntry
		response := harness.call(http.MethodGet, "/api/v1/products/"+productID+"/backlog", "")
		if err := json.NewDecoder(response.Body).Decode(&entries); err != nil || response.Code != http.StatusOK {
			t.Fatalf("backlog: HTTP %d %v", response.Code, err)
		}
		for _, entry := range entries {
			if entry.ItemID == id {
				return entry
			}
		}
		t.Fatalf("item %s is not in the backlog", id)
		return backlogEntry{}
	}
	plansOf := func(id string) int {
		graphs.mu.Lock()
		defer graphs.mu.Unlock()
		return len(graphs.plans[id])
	}

	delegate(1)
	graphs.advanceBacklog(requestAccess{})
	if entry := entryOf(first.ID); entry.State != backlogActive || plansOf(first.ID) != 1 {
		t.Fatalf("first = %#v with %d plans", entry, plansOf(first.ID))
	}
	if entry := entryOf(second.ID); entry.State != backlogDeferred ||
		entry.Reason != "the delegation's active-item limit is reached (1 of 1)" || plansOf(second.ID) != 0 {
		t.Fatalf("capped second = %#v with %d plans", entry, plansOf(second.ID))
	}

	delegate(2)
	if entry := entryOf(second.ID); entry.State != backlogEligible {
		t.Fatalf("second under raised active-item limit = %#v, want eligible", entry)
	}
	graphs.advanceBacklog(requestAccess{})
	if plansOf(second.ID) != 1 {
		t.Fatal("second was not proposed after max_active_items was raised")
	}
}
