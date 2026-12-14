package main

import (
	"net/http"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// A retry after the producer's commit failed verification starts from the graph's pinned base, not from that commit:
// an agent that finds the work already on the branch changes nothing, which leaves no candidate to verify again (#887).
func TestRetryAfterFailedVerificationStartsFromThePinnedBase(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	apiUnit := func() workUnit { current := harness.graph(); return *current.unit("api") }
	for apiUnit().Failure == "" {
		attempt := harness.claimUnit("api")
		harness.report(attempt, workerapi.AgentRunResult{Status: "failed", CommitSHA: commit(1), BaseCommit: commit(9),
			Verification: workerapi.VerificationFailed, TerminationReason: workerapi.TerminationVerification,
			Error: "Verification failed; the changes are committed on the isolated branch."})
	}
	failed, _ := harness.store.get(apiUnit().RunIDs[0])
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/units/api/retry", ""); response.Code != http.StatusOK {
		t.Fatalf("retry returned HTTP %d", response.Code)
	}
	runIDs := apiUnit().RunIDs
	retried, exists := harness.store.get(runIDs[len(runIDs)-1])
	if !exists || retried.ID == failed.ID || retried.BaseBranch != graph.BaseBranch || retried.BaseBranch == failed.Branch ||
		retried.StartCommit != graph.BaseCommit {
		t.Fatalf("retry after failed verification = base %q start %q; want the pinned %q at %q, not %q",
			retried.BaseBranch, retried.StartCommit, graph.BaseBranch, graph.BaseCommit, failed.Branch)
	}
}
