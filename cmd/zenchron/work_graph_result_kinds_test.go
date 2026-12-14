package main

import (
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #271 C1: a unit speaks only with its own kind's members. A producer that also sends a review verdict, or a reviewer
// that also hands off work, is refused instead of having the foreign member ignored.
func TestUnitResultsMayCarryOnlyTheirKindsMembers(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	diff := "diff --git a/api/x.go b/api/x.go\n+++ b/api/x.go\n+change\n"
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Diff: &diff,
		Output: "Done.", Verification: workerapi.VerificationPassed,
		Result: `{"handoff":{"summary":"api","notes":["n"]},"review":{"verdict":"accept"}}`})
	graph = harness.graph()
	if unit := graph.unit("api"); unit.HandoffAt != 0 || unit.Candidate != "" {
		t.Fatalf("a producer result carrying a review verdict was admitted: %#v", unit)
	}
	if !strings.Contains(graph.Messages[len(graph.Messages)-1].Body, `a produce unit's result may not carry "review"`) {
		t.Fatalf("the producer was not told why: %#v", graph.Messages[len(graph.Messages)-1])
	}

	harness.handOff(harness.claimUnit("api"), commit(2), "api")
	harness.verdict(harness.claimUnit("review-api"), commit(2),
		`{"review":{"verdict":"accept"},"handoff":{"summary":"I also fixed it","notes":[]}}`)
	if unit := harness.unit("review-api"); unit.Verdict == "accept" || unit.Failure != "" || !unit.RecoveryUsed {
		t.Fatalf("a reviewer result carrying a handoff was not refused with its one retry: %#v", unit)
	}
	// The retry carries the same foreign member and fails the unit, naming it.
	harness.verdict(harness.claimUnit("review-api"), commit(2),
		`{"review":{"verdict":"accept"},"handoff":{"summary":"I also fixed it","notes":[]}}`)
	if unit := harness.unit("review-api"); unit.Verdict == "accept" ||
		!strings.Contains(unit.Failure, `a review unit's result may not carry "handoff"`) {
		t.Fatalf("the reviewer was not failed for the foreign member: %#v", unit)
	}
}
