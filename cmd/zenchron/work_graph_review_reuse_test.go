package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// sameReviewJSON is a review unit whose requirements do not depend on its key, so two of them can be identical.
func sameReviewJSON(key, agentID, target string) string {
	return fmt.Sprintf(`{"key":%q,"kind":"review","title":"Review","instructions":"Review the pricing fix.",`+
		`"acceptance":["pricing works"],"depends_on":[%q],"capabilities":[],"owns":[],"agent_id":%q}`, key, target, agentID)
}

// reviewReuseGraph runs a produce → review → integrate pipeline up to the integrated candidate, whose tree is
// integratedTree; the produced candidate's tree is commit(7). requirements, when set, are frozen into the plan.
func reviewReuseGraph(t *testing.T, integratedTree, requirements string) *graphHarness {
	harness := newGraphHarness(t)
	started := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		sameReviewJSON("review-api", harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		sameReviewJSON("review-integrate", harness.reviewer.ID, "integrate")))
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.plans[started.ObjectiveID][started.PlanRevision-1].RequirementContext = requirements
	graphs.mu.Unlock()
	diff := "diff --git a/api.go b/api.go\n+++ b/api.go\n+change\n"
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{CommitSHA: commit(1), CommitTreeSHA: commit(7),
		BaseCommit: commit(9), Diff: &diff, Output: "Done.", Verification: workerapi.VerificationPassed,
		Result: `{"handoff":{"summary":"api","notes":["note"]}}`})
	harness.verdict(harness.claimUnit("review-api"), commit(1), `{"review":{"verdict":"accept"}}`)
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(4), CommitTreeSHA: integratedTree,
		BaseCommit: commit(9), Output: "Merged.", Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	return harness
}

// #54: an integrated candidate whose tree is identical to the accepted reviewed tree reuses that review, records it, and
// is publishable without another reviewer invocation.
func TestIntegratedReviewReusesAnAcceptedReviewOfTheIdenticalTree(t *testing.T) {
	harness := reviewReuseGraph(t, commit(7), "")
	harness.nothingToClaim()
	graph := harness.graph()
	if unit := graph.unit("review-integrate"); unit.Verdict != "accept" || len(unit.RunIDs) != 0 || unit.State != unitCompleted ||
		unit.ReusedReview != graph.unit("review-api").RunIDs[0] {
		t.Fatalf("integrated review = verdict %q runs %v state %s", unit.Verdict, unit.RunIDs, unit.State)
	}
	reused := false
	for _, message := range messagesOf(graph, messageStateUpdate) {
		reused = reused || strings.Contains(message.Body, "Reused review \"review-api\"") && message.Commit == commit(4)
	}
	if !reused {
		t.Fatalf("no reuse evidence in the graph messages: %#v", graph.Messages)
	}
	if report, _ := harness.deliveryReport(graph.ID); report.Measurements.ReusedReviews != 1 || report.Measurements.ReviewRounds != 1 {
		t.Fatalf("delivery report = %d reused of %d review runs, want 1 of 1", report.Measurements.ReusedReviews, report.Measurements.ReviewRounds)
	}
	integration := graph.unit("integrate")
	harness.authorizePublication(integration.RunIDs[len(integration.RunIDs)-1], commit(4))
	if publication := harness.claimUnit("integrate"); publication.PublishCommit != commit(4) {
		t.Fatalf("publication command commit = %q", publication.PublishCommit)
	}
}

// Any tree difference keeps the fresh review mandatory.
func TestIntegratedReviewRunsWhenTheTreeDiffers(t *testing.T) {
	harness := reviewReuseGraph(t, commit(8), "")
	harness.claimUnit("review-integrate")
	if unit := harness.unit("review-integrate"); len(unit.RunIDs) != 1 {
		t.Fatalf("integrated review runs = %v, want one fresh review", unit.RunIDs)
	}
}

// A final review with confirmed requirements has its own mandate, so it is never reused.
func TestIntegratedReviewWithConfirmedRequirementsIsNeverReused(t *testing.T) {
	harness := reviewReuseGraph(t, commit(7), "- R1: a percent discount is subtracted")
	harness.claimUnit("review-integrate")
}
