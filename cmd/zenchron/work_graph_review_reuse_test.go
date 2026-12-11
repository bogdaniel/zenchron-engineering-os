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

// plainIntegrateJSON is an integrate unit with no acceptance of its own, as the benchmark plans have.
func plainIntegrateJSON(dependsOn string) string {
	return fmt.Sprintf(`{"key":"integrate","kind":"integrate","title":"Integrate","instructions":"Merge.","acceptance":[],`+
		`"depends_on":[%q],"capabilities":[],"owns":[],"agent_id":""}`, dependsOn)
}

// reviewReuseGraph runs a produce → review → integrate pipeline up to the integrated candidate, whose tree is
// integratedTree; the produced candidate's tree is commit(7). requirements, when set, are frozen into the plan.
func reviewReuseGraph(t *testing.T, integratedTree, requirements string) *graphHarness {
	return reviewReuseGraphOf(t, integratedTree, requirements, plainIntegrateJSON("review-api"),
		sameReviewJSON("review-integrate", reviewerPlaceholder, "integrate"))
}

const reviewerPlaceholder = "REVIEWER"

// reviewReuseGraphOf is reviewReuseGraph with the integrate unit and its review given; REVIEWER names the reviewer.
func reviewReuseGraphOf(t *testing.T, integratedTree, requirements, integrate, integratedReview string) *graphHarness {
	harness := newGraphHarness(t)
	integratedReview = strings.ReplaceAll(integratedReview, reviewerPlaceholder, harness.reviewer.ID)
	started := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		sameReviewJSON("review-api", harness.reviewer.ID, "api"), integrate, integratedReview))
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

// The integrated review judges the integrate unit's own acceptance, which the earlier review never saw.
func TestIntegratedReviewRunsWhenTheIntegrateUnitHasItsOwnAcceptance(t *testing.T) {
	harness := reviewReuseGraphOf(t, commit(7), "", unitJSON("integrate", unitIntegrate, "", "review-api"),
		sameReviewJSON("review-integrate", reviewerPlaceholder, "integrate"))
	harness.claimUnit("review-integrate")
}

// A review with other instructions has other requirements, so it is not covered by the earlier review.
func TestIntegratedReviewRunsWhenTheReviewRequirementsDiffer(t *testing.T) {
	other := strings.Replace(sameReviewJSON("review-integrate", reviewerPlaceholder, "integrate"),
		"Review the pricing fix.", "Review the pricing fix and its migration.", 1)
	harness := reviewReuseGraphOf(t, commit(7), "", plainIntegrateJSON("review-api"), other)
	harness.claimUnit("review-integrate")
}

// A unit that already reviewed is never overruled by reuse: after its block and a remediation that returns the same
// tree, it reviews again itself.
func TestIntegratedReviewThatAlreadyRanIsNotOverruledByReuse(t *testing.T) {
	harness := reviewReuseGraph(t, commit(8), "")
	harness.verdict(harness.claimUnit("review-integrate"), commit(4), blockAPI)
	diff := "diff --git a/api.go b/api.go\n+++ b/api.go\n+fix\n"
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{CommitSHA: commit(5), CommitTreeSHA: commit(7),
		BaseCommit: commit(9), Diff: &diff, Output: "Fixed.", Verification: workerapi.VerificationPassed,
		Result: `{"handoff":{"summary":"api","notes":["fixed"]}}`})
	harness.verdict(harness.claimUnit("review-api"), commit(5), `{"review":{"verdict":"accept"}}`)
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(6), CommitTreeSHA: commit(7),
		BaseCommit: commit(9), Output: "Merged.", Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.claimUnit("review-integrate")
}

// The publishing pass recomputes the tree from the commit it pushed; a reused review covers only the tree it was reused
// for, so another tree gets no pull request.
func TestReusedReviewPublishesOnlyTheTreeItCovers(t *testing.T) {
	harness := reviewReuseGraph(t, commit(7), "")
	integration := harness.unit("integrate")
	harness.authorizePublication(integration.RunIDs[0], commit(4))
	publication := harness.claimUnit("integrate")
	harness.report(publication, workerapi.AgentRunResult{CommitSHA: commit(4), CommitTreeSHA: commit(8), BaseCommit: commit(9),
		Output: "Merged.", BranchPushed: true, Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	if harness.pullCreates != 0 {
		t.Fatalf("a pull request was created for a tree the reused review does not cover")
	}
}
