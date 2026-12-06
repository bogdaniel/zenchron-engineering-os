package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #632: a person can delegate publication to a named delegate. The delegate's authorization is recorded as the
// delegate acting under that person's grant, never as the person, and only an active grant for the repository counts.
func TestDeliveryDelegationRecordsTheDelegateNotThePerson(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	withoutPush := strings.Replace(pushedResult, `"branch_pushed":true`, `"branch_pushed":false`, 1)
	if _, status := harness.finish(run.ID, withoutPush); status != http.StatusOK {
		t.Fatalf("candidate result returned HTTP %d", status)
	}
	publish := func() *http.Response {
		return harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/publish",
			`{"candidate_sha":"`+testCommit+`","as_delegate":"Claude Code (agent)"}`).Result()
	}
	if code := publish().StatusCode; code != http.StatusForbidden {
		t.Fatalf("publishing as a delegate without a grant = %d, want 403", code)
	}
	productID := strings.Repeat("f", 32)
	products := harness.store.graphs.objectives.products
	products.mu.Lock()
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	products.mu.Unlock()
	grant := func(extra string) int {
		return harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delivery-delegation",
			`{"delegate":"Claude Code (agent)","source":"owner instruction in a working session","repository_ids":["`+
				testProjectID+`"],"publish":true,"merge":true,"expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"`+extra+`}`).Code
	}
	if code := grant(`,"paused":true`); code != http.StatusOK {
		t.Fatalf("paused grant = %d", code)
	}
	if code := publish().StatusCode; code != http.StatusForbidden {
		t.Fatalf("publishing under a paused grant = %d, want 403", code)
	}
	if code := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delivery-delegation",
		`{"delegate":"x","repository_ids":["`+testProjectID+`"],"publish":true,"expires_at":"2001-01-01T00:00:00Z"}`).Code; code != http.StatusBadRequest {
		t.Fatalf("an expired grant was accepted: %d", code)
	}
	grant("")
	response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/publish",
		`{"candidate_sha":"`+testCommit+`","as_delegate":"Claude Code (agent)"}`)
	var published agentRun
	if err := json.NewDecoder(response.Body).Decode(&published); err != nil || response.Code != http.StatusAccepted {
		t.Fatalf("delegated publication = %d %s", response.Code, response.Body.String())
	}
	last := published.PublicationAuthorizations[len(published.PublicationAuthorizations)-1]
	if last.By != "delegate:Claude Code (agent)" || last.DelegatedBy != localOperator || last.CommitSHA != testCommit {
		t.Fatalf("authorization = %#v, want the delegate acting under the local operator's grant", last)
	}
}

// #632: a delegate approving a plan under the product's grant is recorded as the delegate acting for the person.
func TestDelegatedPlanApprovalIsRecordedAsTheDelegate(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	products := harness.store.graphs.objectives.products
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	var created objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Payments","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: HTTP %d, %v", response.Code, err)
	}
	harness.objectiveID = created.ID
	plan, _ := harness.propose(harness.reviewedPlan())
	approve := harness.approvePath(plan.Revision) + "?as_delegate=Claude%20Code%20(agent)"
	if code := harness.call(http.MethodPost, approve, "").Code; code != http.StatusForbidden {
		t.Fatalf("delegated approval without a grant = %d, want 403", code)
	}
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delivery-delegation", `{"delegate":"Claude Code (agent)",
		"repository_ids":["`+testProjectID+`"],"publish":true,"approve_plans":true,"expires_at":"`+expires+`"}`)
	if code := harness.call(http.MethodPost, approve, "").Code; code == http.StatusAccepted {
		harness.answerSourceCheck(commit(9))
	}
	if code := harness.call(http.MethodPost, approve, "").Code; code != http.StatusCreated {
		t.Fatalf("delegated approval = %d", code)
	}
	approved := harness.store.graphs.plans[created.ID][plan.Revision-1]
	if approved.ApprovedBy != "delegate:Claude Code (agent)" || approved.AutoApprovedBy != localOperator {
		t.Fatalf("approval recorded as %q under %q", approved.ApprovedBy, approved.AutoApprovedBy)
	}
}
