package main

import (
	"encoding/json"
	"net/http"
	"slices"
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
	events := harness.call(http.MethodGet, "/api/v1/agent-runs/"+run.ID+"/events", "").Body.String()
	if want := "Delegate Claude Code (agent) (delegated by " + localOperator + ") authorized pull request creation for candidate " +
		testCommit; !strings.Contains(events, want) || strings.Contains(events, "A person authorized") {
		t.Fatalf("events = %s, want %q", events, want)
	}
	// #875: re-publishing the preauthorized candidate names its original authorizer, never the new caller.
	harness.claim()
	harness.mu.Lock()
	harness.failPullCreate = true
	harness.mu.Unlock()
	if _, status := harness.finish(run.ID, strings.Replace(pushedResult, `"attempts":1`, `"attempts":2`, 1)); status != http.StatusOK {
		t.Fatalf("pushed publication result = HTTP %d", status)
	}
	harness.mu.Lock()
	harness.failPullCreate = false
	harness.mu.Unlock()
	if again := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/publish",
		`{"candidate_sha":"`+testCommit+`"}`); again.Code != http.StatusOK {
		t.Fatalf("re-publication = %d %s", again.Code, again.Body.String())
	}
	events = harness.call(http.MethodGet, "/api/v1/agent-runs/"+run.ID+"/events", "").Body.String()
	if want := "Delegate Claude Code (agent) (delegated by " + localOperator + ") authorized pull request creation for candidate " +
		testCommit; strings.Count(events, want) != 2 || strings.Contains(events, localOperator+" authorized pull request creation") {
		t.Fatalf("events = %s, want the delegate named twice and never the caller", events)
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

// #747: retries and cancellations name who made them, and an agent acting under a delegation is recorded as that
// delegate, never as the person whose session it used. A delegate without a grant is refused.
func TestRetriesAndCancellationsRecordTheirActor(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	graph := harness.start(harness.planBody(
		unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	api := harness.claimUnit("api")
	harness.report(api, workerapi.AgentRunResult{Status: "failed", BaseCommit: commit(9), Error: "The provider crashed."})
	const asAgent = "?as_delegate=Claude%20Code%20(agent)"
	retry := "/api/v1/work-graphs/" + graph.ID + "/units/api/retry"
	if code := harness.call(http.MethodPost, retry+asAgent, "").Code; code != http.StatusForbidden {
		t.Fatalf("delegated retry without a grant = %d, want 403", code)
	}
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delivery-delegation", `{"delegate":"Claude Code (agent)",
		"repository_ids":["`+testProjectID+`"],"publish":true,"expires_at":"`+expires+`"}`)
	if code := harness.call(http.MethodPost, retry+"?as_delegate=Someone%20else", "").Code; code != http.StatusForbidden {
		t.Fatalf("retry by an ungranted delegate = %d, want 403", code)
	}
	if code := harness.call(http.MethodPost, retry+asAgent, "").Code; code != http.StatusOK {
		t.Fatalf("delegated retry = %d", code)
	}
	current := harness.graph()
	unit := current.unit("api")
	queued := unit.RunIDs[len(unit.RunIDs)-1]
	if code := harness.call(http.MethodPost, "/api/v1/agent-runs/"+queued+"/cancel"+asAgent, "").Code; code != http.StatusAccepted {
		t.Fatalf("delegated run cancellation = %d", code)
	}
	if !slices.ContainsFunc(harness.events(queued, ""), func(event agentRunEvent) bool {
		return event.Message == "Cancellation requested by delegate:Claude Code (agent)."
	}) {
		t.Fatalf("run cancellation is not attributed: %#v", harness.events(queued, ""))
	}
	if code := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/cancel", "").Code; code != http.StatusOK {
		t.Fatalf("cancel graph = %d", code)
	}
	var retried, cancelled graphMessage
	for _, message := range harness.graph().Messages {
		switch {
		case strings.HasPrefix(message.Body, `Unit "api" retried by`):
			retried = message
		case strings.HasPrefix(message.Body, "Work graph cancelled by"):
			cancelled = message
		}
	}
	if retried.By != "delegate:Claude Code (agent)" || cancelled.By != localOperator {
		t.Fatalf("retry recorded by %q, cancellation by %q", retried.By, cancelled.By)
	}
	// Acceptance stays a person's decision even with a delegation in place.
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+harness.objectiveID+"/accept"+asAgent,
		`{"expected_revision":1,"evidence":"Checked in a browser."}`).Code; code != http.StatusForbidden {
		t.Fatalf("delegated acceptance = %d, want 403", code)
	}
}

// #875: the gating record matches the exact plan binding, not merely the newest record for the commit.
func TestGatingPublicationAuthorizationMatchesThePlanBinding(t *testing.T) {
	graphID := strings.Repeat("e", 32)
	run := agentRun{PublicationAuthorizations: []publicationAuthorization{
		{CommitSHA: testCommit, GraphID: graphID, PlanRevision: 2, PlanHash: "h2", By: "current"},
		{CommitSHA: testCommit, GraphID: graphID, PlanRevision: 2, PlanHash: "h2", By: "repeat"},
		{CommitSHA: testCommit, GraphID: graphID, PlanRevision: 1, PlanHash: "h1", By: "stale"},
	}}
	if gating, ok := run.gatingPublicationAuthorization(testCommit, graphID, 2, "h2"); !ok || gating.By != "current" {
		t.Fatalf("gating = %#v %v, want the first record for plan revision 2", gating, ok)
	}
	if _, ok := run.gatingPublicationAuthorization(testCommit, graphID, 3, "h3"); ok {
		t.Fatal("a record for another plan revision authorized publication")
	}
}
