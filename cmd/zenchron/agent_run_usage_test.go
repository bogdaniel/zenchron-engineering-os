package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// #256 K0: cache-write input is summed over attempts like cached input, and an attempt that did not report it makes
// the total unknown. Impossible counts are refused at the worker boundary.
func TestCacheWriteInputIsSummedAndValidated(t *testing.T) {
	written := func(n int64) *int64 { return &n }
	run := agentRun{AttemptLog: []agentRunAttempt{
		{Usage: &workerapi.Usage{InputTokens: 100, OutputTokens: 1, CacheWriteInputTokens: written(30)}},
		{Usage: &workerapi.Usage{InputTokens: 50, OutputTokens: 1, CacheWriteInputTokens: written(5)}},
	}}
	if total := run.totalUsage(); total.CacheWriteInputTokens == nil || *total.CacheWriteInputTokens != 35 {
		t.Fatalf("cache-write total = %v, want 35", total.CacheWriteInputTokens)
	}
	run.AttemptLog = append(run.AttemptLog, agentRunAttempt{Usage: &workerapi.Usage{InputTokens: 5, OutputTokens: 1}})
	if total := run.totalUsage(); total.CacheWriteInputTokens != nil {
		t.Fatalf("an attempt without cache-write left the total known: %d", *total.CacheWriteInputTokens)
	}
	for name, usage := range map[string]workerapi.Usage{
		"negative cache write":       {InputTokens: 10, CacheWriteInputTokens: written(-1)},
		"cache write above input":    {InputTokens: 10, CacheWriteInputTokens: written(11)},
		"cached and written > input": {InputTokens: 10, CachedInputTokens: written(6), CacheWriteInputTokens: written(5)},
	} {
		if usage.ValidUsage() {
			t.Errorf("%s was accepted", name)
		}
	}
	if !(workerapi.Usage{InputTokens: 10, CachedInputTokens: written(6), CacheWriteInputTokens: written(4)}).ValidUsage() {
		t.Error("a possible usage was refused")
	}
}

// #947: the run API reports the run's usage over every attempt, which the dashboard's budget, spend trend, report
// export and agent totals read as the run's cost. Before, a remediated run showed only its last attempt's $0.75.
func TestRunAPIReportsUsageOverEveryAttempt(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	diff := "diff --git a/api.go b/api.go\n+++ b/api.go\n+change\n"
	costing := func(dollars float64) *workerapi.Usage {
		return &workerapi.Usage{InputTokens: 100, OutputTokens: 10, CostUSD: &dollars}
	}
	handOff := func(command workerapi.AgentRunCommand, sha string, usage *workerapi.Usage) {
		harness.report(command, workerapi.AgentRunResult{CommitSHA: sha, BaseCommit: commit(9), Diff: &diff, Output: "Done.",
			Verification: workerapi.VerificationPassed, Usage: usage, Result: `{"handoff":{"summary":"api","notes":["n"]}}`})
	}
	handOff(harness.claimUnit("api"), commit(1), costing(1.25))
	harness.report(harness.claimUnit("review-api"), workerapi.AgentRunResult{BaseCommit: commit(1), Output: "Reviewed.",
		Usage: costing(0.10), Result: blockAPI})
	handOff(harness.claimUnit("api"), commit(2), costing(0.75))
	producerRun := harness.unit("api").RunIDs[0]

	recorder := httptest.NewRecorder()
	harness.store.list(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/agent-runs", nil))
	var runs []struct {
		ID    string           `json:"id"`
		Usage *workerapi.Usage `json:"usage"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &runs); err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if run.ID != producerRun {
			continue
		}
		if run.Usage == nil || run.Usage.CostUSD == nil || *run.Usage.CostUSD != 2.00 || run.Usage.InputTokens != 200 {
			t.Fatalf("listed producer usage = %+v, want $2.00 and 200 input tokens over both attempts", run.Usage)
		}
		return
	}
	t.Fatalf("producer run %s not listed", producerRun)
}

// #947: through the API, an attempt without a cost makes the run's cost unknown instead of a partial sum, and a run
// recorded before attempts kept usage reports its last usage.
func TestRunAPIUsageKeepsUnknownCostAndLegacyRuns(t *testing.T) {
	cost := 1.25
	unknownCost := publicAgentRun(agentRun{AttemptLog: []agentRunAttempt{
		{Usage: &workerapi.Usage{InputTokens: 100, OutputTokens: 10, CostUSD: &cost}},
		{Usage: &workerapi.Usage{InputTokens: 50, OutputTokens: 5}},
	}})
	if unknownCost.Usage == nil || unknownCost.Usage.CostUSD != nil || unknownCost.Usage.InputTokens != 150 {
		t.Fatalf("usage with one unknown cost = %+v, want 150 input tokens and an unknown cost", unknownCost.Usage)
	}
	legacy := publicAgentRun(agentRun{Usage: &workerapi.Usage{InputTokens: 70, OutputTokens: 7, CostUSD: &cost},
		AttemptLog: []agentRunAttempt{{Attempt: 1}}})
	if legacy.Usage == nil || legacy.Usage.InputTokens != 70 || legacy.Usage.CostUSD == nil || *legacy.Usage.CostUSD != 1.25 {
		t.Fatalf("legacy run usage = %+v, want its last reported usage", legacy.Usage)
	}
}
