package main

import (
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #276 / #815 capability 3: every claimed attempt records the identity and size of the context Zenchron compiled; a
// verification finding changes the next attempt's context, so its digest differs.
func TestClaimRecordsContextIdentityAndFindingsChangeIt(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(
		unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	first := harness.claimUnit("api")
	harness.store.appendEvents(first.ID, first.Attempts, workerapi.AgentRunEvent{Kind: "verification", Message: "failed: go test"})
	harness.report(first, workerapi.AgentRunResult{Status: "failed", CommitSHA: commit(1), BaseCommit: commit(9),
		Verification: workerapi.VerificationFailed, TerminationReason: workerapi.TerminationVerification, Error: "Verification failed."})
	second := harness.claimUnit("api")
	run, _ := harness.store.get(first.ID)
	if len(run.AttemptLog) != 2 || run.AttemptLog[0].ContextBytes != len(first.Prompt) ||
		run.AttemptLog[1].ContextBytes != len(second.Prompt) || len(run.AttemptLog[0].ContextDigest) != 64 ||
		run.AttemptLog[0].ContextDigest == run.AttemptLog[1].ContextDigest {
		t.Fatalf("attempt context identities = %+v", run.AttemptLog)
	}
	measured := deliveryMeasurements{}
	graph := harness.graph()
	measured.sumContext(graph, map[string]agentRun{run.ID: run})
	if measured.ContextBytes == nil || *measured.ContextBytes != int64(len(first.Prompt)+len(second.Prompt)) ||
		measured.AttemptsWithContext != 2 || measured.RepeatedContexts != 0 {
		t.Fatalf("context measurement = %+v", measured)
	}
}

// An attempt that receives byte-identical context to an earlier attempt of the same unit counts as repeated; an
// attempt without a recorded identity leaves the sum marked partial.
func TestContextMeasurementCountsRepeatsAndGaps(t *testing.T) {
	graph := workGraph{Units: []workUnit{{planUnit: planUnit{Key: "api"}, RunIDs: []string{"a", "b"}}}}
	runs := map[string]agentRun{
		"a": {AttemptLog: []agentRunAttempt{{ContextDigest: strings.Repeat("1", 64), ContextBytes: 100},
			{ContextDigest: strings.Repeat("1", 64), ContextBytes: 100}}},
		"b": {AttemptLog: []agentRunAttempt{{}}},
	}
	measured := deliveryMeasurements{}
	measured.sumContext(graph, runs)
	if *measured.ContextBytes != 200 || measured.RepeatedContexts != 1 || measured.AttemptsWithContext != 2 ||
		!strings.Contains(strings.Join(measured.Unknown, ","), "context_bytes_for_some_attempts") {
		t.Fatalf("measurement = %+v", measured)
	}
}
