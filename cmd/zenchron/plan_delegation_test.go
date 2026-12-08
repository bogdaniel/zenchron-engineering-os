package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Plans are approved automatically only inside an explicit, active delegation, through the ordinary approval path.
func TestDelegatedApprovalApprovesOnlyPlansInsideTheDelegation(t *testing.T) {
	harness := newGraphHarness(t)
	flow := saveCompilableWorkflow(t, harness, "Delegated flow")
	products := harness.store.graphs.objectives.products
	products.workflows = harness.store.graphs.workflows
	productID := strings.Repeat("d", 32)
	now := time.Now().UTC()
	products.mu.Lock()
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	products.mu.Unlock()
	var item objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Payments","kind":"task","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil {
		t.Fatal(err)
	}
	harness.objectiveID = item.ID
	plan, proposed := harness.propose(`{"project_id":"` + testProjectID + `","workflow_id":"` + flow.ID + `"}`)
	if proposed.StatusCode != http.StatusCreated {
		t.Fatalf("propose = %d", proposed.StatusCode)
	}
	latest := func() objectivePlan {
		harness.store.graphs.mu.Lock()
		defer harness.store.graphs.mu.Unlock()
		plans := harness.store.graphs.plans[item.ID]
		return plans[len(plans)-1]
	}
	// Manual approval is the default: a worker asking for work approves nothing.
	harness.nothingToClaim()
	if latest().Status != planProposed {
		t.Fatal("a plan was approved without a delegation")
	}
	delegation := func(agentID string, paused bool) string {
		body, _ := json.Marshal(planDelegation{WorkflowIDs: []string{flow.ID}, AgentIDs: []string{agentID,
			harness.reviewer.ID},
			RepositoryIDs: []string{testProjectID}, MaxParallel: 4, MaxPlansPerItem: 2, MaxRunsPerMonth: 50, Paused: paused})
		return string(body)
	}
	// A delegation that excludes the plan's agent, or a paused one, still approves nothing.
	if code := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delegation", delegation(harness.second.ID,
		false)).Code; code != http.StatusOK {
		t.Fatalf("delegate = %d", code)
	}
	harness.nothingToClaim()
	harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delegation", delegation(harness.profile.ID, true))
	harness.nothingToClaim()
	if latest().Status != planProposed {
		t.Fatal("a plan outside an active delegation was approved")
	}
	// An unauthenticated remote client cannot delegate.
	if code := harness.callFrom("203.0.113.7:41000", http.MethodPut, "/api/v1/products/"+productID+"/delegation",
		delegation(harness.profile.ID, false)).Code; code != http.StatusForbidden {
		t.Fatalf("remote delegation = %d, want 403", code)
	}

	// Inside an active delegation the plan goes through the ordinary approval: source check, then the graph.
	harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delegation", delegation(harness.profile.ID, false))
	harness.answerSourceCheck(commit(9))
	build := harness.claim()
	approved := latest()
	if approved.Revision != plan.Revision || approved.Status != planApproved || approved.AutoApprovedBy == "" || build.ID == "" || build.VerifySource {
		t.Fatalf("delegated approval = %#v", approved)
	}
}
