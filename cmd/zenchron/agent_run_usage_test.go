package main

import (
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func usageOf(input, cached, output int64) *workerapi.Usage {
	return &workerapi.Usage{InputTokens: input, CachedInputTokens: &cached, OutputTokens: output}
}

// #276: a remediation pass is a second attempt of the producer's run; the delivery report counts both attempts' tokens
// instead of only the last one, and an attempt without cached input makes the cached total unknown.
func TestDeliveryReportCountsTokensOfEveryAttempt(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	diff := "diff --git a/api.go b/api.go\n+++ b/api.go\n+change\n"
	handOff := func(command workerapi.AgentRunCommand, sha string, usage *workerapi.Usage) {
		harness.report(command, workerapi.AgentRunResult{CommitSHA: sha, BaseCommit: commit(9), Diff: &diff, Output: "Done.",
			Verification: workerapi.VerificationPassed, Usage: usage, Result: `{"handoff":{"summary":"api","notes":["n"]}}`})
	}
	handOff(harness.claimUnit("api"), commit(1), usageOf(1000, 400, 10))
	review := harness.claimUnit("review-api")
	harness.report(review, workerapi.AgentRunResult{BaseCommit: commit(1), Output: "Reviewed.", Usage: usageOf(500, 100, 5),
		Result: blockAPI})
	handOff(harness.claimUnit("api"), commit(2), usageOf(700, 300, 7))

	report, _ := harness.deliveryReport(graph.ID)
	measured := report.Measurements
	if measured.InputTokens == nil || *measured.InputTokens != 2200 || *measured.OutputTokens != 22 ||
		measured.CachedInputTokens == nil || *measured.CachedInputTokens != 800 {
		t.Fatalf("report usage = input %v cached %v output %v, want 2200, 800, 22 over every attempt",
			measured.InputTokens, measured.CachedInputTokens, measured.OutputTokens)
	}

	// Routing budgets and the objective view read the graph's usage index, which must carry the same total.
	producerRun := harness.unit("api").RunIDs[0]
	if indexed := harness.store.graphUsage(graph.ID)[producerRun].Usage; indexed == nil || indexed.InputTokens != 1700 {
		t.Fatalf("graph usage index for the producer = %+v, want both attempts' 1700 input tokens", indexed)
	}

	run := harness.store.items[producerRun]
	run.AttemptLog[0].Usage.CachedInputTokens = nil
	if total := run.totalUsage(); total.CachedInputTokens != nil || total.InputTokens != 1700 {
		t.Fatalf("an attempt without cached input left cached %v (input %d); want unknown", total.CachedInputTokens, total.InputTokens)
	}
}
