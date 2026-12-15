package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func usageOf(input, cached, output int64) *workerapi.Usage {
	return &workerapi.Usage{InputTokens: new(input), CachedInputTokens: &cached, OutputTokens: new(output)}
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
	if indexed := harness.store.graphUsage(graph.ID)[producerRun].Usage; indexed == nil || *indexed.InputTokens != 1700 {
		t.Fatalf("graph usage index for the producer = %+v, want both attempts' 1700 input tokens", indexed)
	}

	run := harness.store.items[producerRun]
	run.AttemptLog[0].Usage.CachedInputTokens = nil
	if total := run.totalUsage(); total.CachedInputTokens != nil || *total.InputTokens != 1700 {
		t.Fatalf("an attempt without cached input left cached %v (input %d); want unknown", total.CachedInputTokens, total.InputTokens)
	}
}

// #256 K0: cache-write input is summed over attempts like cached input, and an attempt that did not report it makes
// the total unknown. Impossible counts are refused at the worker boundary.
func TestCacheWriteInputIsSummedAndValidated(t *testing.T) {
	written := func(n int64) *int64 { return &n }
	run := agentRun{AttemptLog: []agentRunAttempt{
		{Usage: &workerapi.Usage{InputTokens: new(int64(100)), OutputTokens: new(int64(1)),
			CacheWriteInputTokens: written(30)}},
		{Usage: &workerapi.Usage{InputTokens: new(int64(50)), OutputTokens: new(int64(1)),
			CacheWriteInputTokens: written(5)}},
	}}
	if total := run.totalUsage(); total.CacheWriteInputTokens == nil || *total.CacheWriteInputTokens != 35 {
		t.Fatalf("cache-write total = %v, want 35", total.CacheWriteInputTokens)
	}
	run.AttemptLog = append(run.AttemptLog, agentRunAttempt{Usage: &workerapi.Usage{InputTokens: new(int64(5)),
		OutputTokens: new(int64(1))}})
	if total := run.totalUsage(); total.CacheWriteInputTokens != nil {
		t.Fatalf("an attempt without cache-write left the total known: %d", *total.CacheWriteInputTokens)
	}
	for name, usage := range map[string]workerapi.Usage{
		"negative cache write":    {InputTokens: new(int64(10)), CacheWriteInputTokens: written(-1)},
		"cache write above input": {InputTokens: new(int64(10)), CacheWriteInputTokens: written(11)},
		"cached and written > input": {InputTokens: new(int64(10)), CachedInputTokens: written(6),
			CacheWriteInputTokens: written(5)},
	} {
		if usage.ValidUsage() {
			t.Errorf("%s was accepted", name)
		}
	}
	if !(workerapi.Usage{InputTokens: new(int64(10)), CachedInputTokens: written(6),
		CacheWriteInputTokens: written(4)}).ValidUsage() {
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
		return &workerapi.Usage{InputTokens: new(int64(100)), OutputTokens: new(int64(10)), CostUSD: &dollars}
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
		if run.Usage == nil || run.Usage.CostUSD == nil || *run.Usage.CostUSD != 2.00 || *run.Usage.InputTokens != 200 {
			t.Fatalf("listed producer usage = %+v, want $2.00 and 200 input tokens over both attempts", run.Usage)
		}
		return
	}
	t.Fatalf("producer run %s not listed", producerRun)
}

// #947: through the API, an attempt without a cost never lets a partial sum read as the run's whole cost: since #1000
// the known part is kept as a lower bound, marked partial. A run recorded before attempts kept usage reports its last
// usage.
func TestRunAPIUsageKeepsUnknownCostAndLegacyRuns(t *testing.T) {
	cost := 1.25
	unknownCost := publicAgentRun(agentRun{AttemptLog: []agentRunAttempt{
		{Usage: &workerapi.Usage{InputTokens: new(int64(100)), OutputTokens: new(int64(10)), CostUSD: &cost}},
		{Usage: &workerapi.Usage{InputTokens: new(int64(50)), OutputTokens: new(int64(5))}},
	}})
	if unknownCost.Usage == nil || unknownCost.Usage.CostUSD == nil || *unknownCost.Usage.CostUSD != 1.25 ||
		!unknownCost.Usage.Partial || *unknownCost.Usage.InputTokens != 150 {
		t.Fatalf("usage with one unknown cost = %+v, want 150 input tokens and at least $1.25, marked partial",
			unknownCost.Usage)
	}
	legacy := publicAgentRun(agentRun{Usage: &workerapi.Usage{InputTokens: new(int64(70)), OutputTokens: new(int64(7)),
		CostUSD: &cost},
		AttemptLog: []agentRunAttempt{{Attempt: 1}}})
	if legacy.Usage == nil || *legacy.Usage.InputTokens != 70 || legacy.Usage.CostUSD == nil ||
		*legacy.Usage.CostUSD != 1.25 {
		t.Fatalf("legacy run usage = %+v, want its last reported usage", legacy.Usage)
	}
}

// #1000: a run's total is a lower bound, marked partial, when any counted attempt reported partial usage or an attempt
// that may have called the provider reported none. A measured zero is complete; a cost reported by no attempt stays
// unknown; runs recorded before per-attempt usage keep their last reported usage.
func TestRunTotalMarksPartialAndUnreportedAttempts(t *testing.T) {
	cost := 1.5
	finished := time.Now()
	complete := &workerapi.Usage{InputTokens: new(int64(100)), OutputTokens: new(int64(10)), CostUSD: &cost}
	partial := &workerapi.Usage{InputTokens: new(int64(40)), OutputTokens: new(int64(4)), Partial: true}
	zero := &workerapi.Usage{InputTokens: new(int64(0)), OutputTokens: new(int64(0))}
	publication := []workerapi.AttemptPhase{{Name: workerapi.PhasePublication, Seconds: 1}}
	execution := []workerapi.AttemptPhase{{Name: workerapi.PhaseProviderExecution, Seconds: 1}}
	for name, test := range map[string]struct {
		run         agentRun
		input       int64
		partial     bool
		costUnknown bool
	}{
		"partial attempt":   {agentRun{AttemptLog: []agentRunAttempt{{Usage: complete}, {Usage: partial}}}, 140, true, false},
		"lost lease":        {agentRun{AttemptLog: []agentRunAttempt{{Usage: complete}, {FinishedAt: &finished}}}, 100, true, false},
		"provider no usage": {agentRun{AttemptLog: []agentRunAttempt{{Usage: complete}, {Phases: execution}}}, 100, true, false},
		"publish only":      {agentRun{AttemptLog: []agentRunAttempt{{Usage: complete}, {Phases: publication}}}, 100, false, false},
		"measured zero":     {agentRun{AttemptLog: []agentRunAttempt{{Usage: zero}}}, 0, false, true},
		"pre-#276 attempt":  {agentRun{AttemptLog: []agentRunAttempt{{FinishedAt: &finished}, {Usage: complete}}}, 100, true, false},
		"legacy run":        {agentRun{Usage: complete, AttemptLog: []agentRunAttempt{{FinishedAt: &finished}}}, 100, false, false},
	} {
		total := test.run.totalUsage()
		if total == nil || *total.InputTokens != test.input || total.Partial != test.partial ||
			(total.CostUSD == nil) != test.costUnknown {
			t.Errorf("%s: total = %+v, want input %d partial %t cost unknown %t", name, total, test.input, test.partial,
				test.costUnknown)
		}
	}
}

// #1000: an interrupted attempt's partial usage is kept through the infrastructure-interruption path, a retried attempt
// adds to it, a duplicate result report is refused without counting twice, and the total survives a restart. Every
// aggregate that sums run usage says the sum is a lower bound.
func TestInterruptedAttemptUsageIsKeptAsPartialAcrossRetryAndRestart(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{Status: "failed",
		TerminationReason: workerapi.TerminationProviderUnavailable, Error: "rate limited",
		Usage: &workerapi.Usage{InputTokens: new(int64(90)), OutputTokens: new(int64(9)), Partial: true}})
	second := harness.claimUnit("api")
	diff := "diff --git a/api.go b/api.go\n+++ b/api.go\n+change\n"
	result := workerapi.AgentRunResult{Status: "succeeded", TerminationReason: workerapi.TerminationCompleted,
		CommitSHA: commit(1), BaseCommit: commit(9), Diff: &diff, Output: "Done.", Verification: workerapi.VerificationPassed,
		Usage: usageOf(100, 0, 10), Result: `{"handoff":{"summary":"api","notes":["n"]}}`, Attempts: second.Attempts}
	harness.report(second, result)
	body, _ := json.Marshal(result)
	if _, status := harness.finish(second.ID, string(body)); status != http.StatusConflict {
		t.Fatalf("duplicate result report returned HTTP %d, want 409", status)
	}
	check := func(when string) {
		t.Helper()
		total := publicAgentRun(harness.store.items[second.ID]).Usage
		if total == nil || *total.InputTokens != 190 || *total.OutputTokens != 19 || !total.Partial {
			t.Fatalf("%s: run usage = %+v, want 190/19 tokens marked partial", when, total)
		}
		report, _ := harness.deliveryReport(graph.ID)
		if !slices.Contains(report.Measurements.Unknown, "input_tokens_for_some_runs") {
			t.Fatalf("%s: delivery report unknown = %v, want the partial run named", when, report.Measurements.Unknown)
		}
		if row := harness.deliveryRow(); row.UsagePartialRuns != 1 || row.InputTokens != 190 {
			t.Fatalf("%s: objective delivery row = %d partial runs, %d input tokens", when, row.UsagePartialRuns,
				row.InputTokens)
		}
	}
	check("before restart")
	harness.restart()
	check("after restart")
	if status := summarizeStoredRunUsage(harness.store); status.RunsWithPartialUsage != 1 {
		t.Fatalf("system status usage = %+v, want one partial run", status)
	}
}

// #1000: evaluation cohorts and the product budget never present a partial run's usage or cost as complete.
func TestUsageAggregatesQualifyPartialRuns(t *testing.T) {
	cost := 2.0
	partial := &workerapi.Usage{InputTokens: new(int64(50)), OutputTokens: new(int64(5)), CostUSD: &cost, Partial: true}
	evaluation := evaluateAgents([]runOutcome{{Role: "producer", Status: "cancelled", Usage: partial}})
	if cohort := evaluation.Cohorts[0]; cohort.RunsWithUsage != 1 || cohort.RunsWithPartialUsage != 1 ||
		cohort.InputTokens != 50 {
		t.Fatalf("cohort = %d runs with usage, %d partial, %d input", cohort.RunsWithUsage, cohort.RunsWithPartialUsage,
			cohort.InputTokens)
	}
	// Routing never calls a cost known when it includes a lower bound.
	var candidate routingCandidate
	if candidate.describe(evaluation.Cohorts[0]); candidate.CostState != costPartial {
		t.Fatalf("routing cost state over a partial run = %q, want %q", candidate.CostState, costPartial)
	}
	budget := productBudgetOf(product{ID: "p"}, []archivedRun{{Usage: partial}})
	if budget.SpentKnownUSD != 2 || budget.UnknownCostRuns != 1 {
		t.Fatalf("budget = $%.2f known with %d unknown-cost runs, want $2.00 and the partial run counted unknown",
			budget.SpentKnownUSD, budget.UnknownCostRuns)
	}
}

// #1000: a run whose attempts reported a cost only in part keeps the known dollars as a lower bound, marked partial,
// instead of dropping them: $1.25 reported by the first attempt and none by a retried partial attempt is "at least
// $1.25" through the run API and the product budget, before and after a restart, and is counted once.
func TestMixedKnownAndUnknownCostIsKeptAsALowerBound(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	cost := 1.25
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{Status: "failed",
		TerminationReason: workerapi.TerminationProviderUnavailable, Error: "rate limited",
		Usage: &workerapi.Usage{InputTokens: new(int64(100)), OutputTokens: new(int64(10)), CostUSD: &cost}})
	second := harness.claimUnit("api")
	harness.report(second, workerapi.AgentRunResult{Status: "failed", TerminationReason: workerapi.TerminationProviderExit,
		Error: "provider exited", Usage: &workerapi.Usage{InputTokens: new(int64(40)), OutputTokens: new(int64(4)),
			Partial: true},
		Attempts: second.Attempts})
	check := func(when string) {
		t.Helper()
		total := publicAgentRun(harness.store.items[second.ID]).Usage
		if total == nil || total.CostUSD == nil || *total.CostUSD != 1.25 || !total.Partial || *total.InputTokens != 140 {
			t.Fatalf("%s: run usage = %+v, want at least $1.25 and 140 input tokens marked partial", when, total)
		}
		indexed := productBudgetOf(product{ID: "p", MonthlyBudgetCents: 500},
			[]archivedRun{{Usage: harness.store.graphUsage(graph.ID)[second.ID].Usage}})
		if indexed.SpentKnownUSD != 1.25 || indexed.UnknownCostRuns != 1 || indexed.RemainingUSD == nil ||
			*indexed.RemainingUSD != 3.75 {
			t.Fatalf("%s: budget = $%.2f known, %d unknown-cost runs, remaining %v; want $1.25 counted once, the run "+
				"named unknown, $3.75 at most remaining", when, indexed.SpentKnownUSD, indexed.UnknownCostRuns,
				indexed.RemainingUSD)
		}
	}
	check("before restart")
	harness.restart()
	check("after restart")
}

// decodeUsage reads a usage report as the control plane receives it from a worker.
func decodeUsage(t *testing.T, body string) *workerapi.Usage {
	t.Helper()
	var usage workerapi.Usage
	if err := json.Unmarshal([]byte(body), &usage); err != nil {
		t.Fatalf("decode usage %s: %v", body, err)
	}
	return &usage
}

// #1000: a token count a worker reported as unknown (null) stays unknown through the run API, apart from a measured
// zero. Over attempts, a count known for some keeps their sum as a lower bound, marked partial; a count no attempt
// reported stays unknown. Records from before #1000 always carry both counts and read as measured. Known dollars stay a
// lower bound.
func TestRunAPIKeepsEachUnknownTokenCount(t *testing.T) {
	for name, test := range map[string]struct {
		attempts []string
		want     string
	}{
		"input missing": {[]string{`{"input_tokens":null,"output_tokens":7}`}, `{"input_tokens":null,"output_tokens":7}`},
		"output missing": {[]string{`{"input_tokens":90,"output_tokens":null}`},
			`{"input_tokens":90,"output_tokens":null}`},
		"measured zero": {[]string{`{"input_tokens":0,"output_tokens":0}`}, `{"input_tokens":0,"output_tokens":0}`},
		"mixed attempts": {[]string{`{"input_tokens":null,"output_tokens":7}`, `{"input_tokens":100,"output_tokens":3}`},
			`{"input_tokens":100,"output_tokens":10,"partial":true}`},
		"known dollars": {[]string{`{"input_tokens":null,"output_tokens":7,"cost_usd":1.25}`,
			`{"input_tokens":5,"output_tokens":null}`},
			`{"input_tokens":5,"output_tokens":7,"cost_usd":1.25,"partial":true}`},
		"legacy record": {[]string{`{"input_tokens":70,"output_tokens":7}`}, `{"input_tokens":70,"output_tokens":7}`},
	} {
		var run agentRun
		for _, body := range test.attempts {
			run.AttemptLog = append(run.AttemptLog, agentRunAttempt{Usage: decodeUsage(t, body)})
		}
		listed, err := json.Marshal(publicAgentRun(run).Usage)
		if err != nil || string(listed) != test.want {
			t.Errorf("%s: run usage = %s (%v), want %s", name, listed, err, test.want)
		}
	}
}

// #1000: every aggregate over runs reads a run with an unknown token count as a lower bound, never as a complete sum
// with a measured zero: the delivery report, the objective delivery row, the system status and evaluation cohorts.
func TestUsageAggregatesQualifyAnUnknownTokenCount(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	diff := "diff --git a/api.go b/api.go\n+++ b/api.go\n+change\n"
	command := harness.claimUnit("api")
	harness.report(command, workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Diff: &diff,
		Output: "Done.", Verification: workerapi.VerificationPassed,
		Usage:  decodeUsage(t, `{"input_tokens":null,"output_tokens":7}`),
		Result: `{"handoff":{"summary":"api","notes":["n"]}}`})
	report, _ := harness.deliveryReport(graph.ID)
	if !slices.Contains(report.Measurements.Unknown, "input_tokens_for_some_runs") {
		t.Fatalf("delivery report unknown = %v, want the run's tokens named a lower bound", report.Measurements.Unknown)
	}
	if row := harness.deliveryRow(); row.UsagePartialRuns != 1 || row.OutputTokens != 7 {
		t.Fatalf("objective delivery row = %d partial runs, %d output tokens; want 1 and 7", row.UsagePartialRuns,
			row.OutputTokens)
	}
	if status := summarizeStoredRunUsage(harness.store); status.RunsWithPartialUsage != 1 {
		t.Fatalf("system status usage = %+v, want the run counted partial", status)
	}
	evaluation := evaluateAgents([]runOutcome{{Role: "producer", Status: "succeeded",
		Usage: decodeUsage(t, `{"input_tokens":90,"output_tokens":null}`)}})
	if cohort := evaluation.Cohorts[0]; cohort.RunsWithPartialUsage != 1 || cohort.InputTokens != 90 {
		t.Fatalf("cohort = %d partial runs, %d input tokens; want 1 and 90", cohort.RunsWithPartialUsage, cohort.InputTokens)
	}
}

// #1000: an attempt whose input count is unknown cannot add its cached or cache-write counts to a total whose known
// input excludes them: 100 input with 80 cached, then unknown input with 50 cached, must never read as 130 cached of
// 100 input. The run total, the delivery report and the objective delivery row keep cached within the known input.
func TestCachedInputOfAnAttemptWithUnknownInputIsNotCounted(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{Status: "failed",
		TerminationReason: workerapi.TerminationProviderUnavailable, Error: "rate limited",
		Usage: decodeUsage(t, `{"input_tokens":100,"cached_input_tokens":80,"cache_write_input_tokens":10,"output_tokens":5}`)})
	second := harness.claimUnit("api")
	harness.report(second, workerapi.AgentRunResult{Status: "failed", TerminationReason: workerapi.TerminationProviderExit,
		Error: "provider exited", Attempts: second.Attempts,
		Usage: decodeUsage(t, `{"input_tokens":null,"cached_input_tokens":50,"cache_write_input_tokens":40,"output_tokens":5}`)})

	total := publicAgentRun(harness.store.items[second.ID]).Usage
	if total == nil || !total.ValidUsage() || total.CachedInputTokens != nil || total.CacheWriteInputTokens != nil ||
		*total.InputTokens != 100 || !total.Partial {
		t.Fatalf("run usage = %+v, want 100 input marked partial, cached and cache-write unknown", total)
	}
	measured, _ := harness.deliveryReport(graph.ID)
	if cached := measured.Measurements.CachedInputTokens; cached != nil && (measured.Measurements.InputTokens == nil ||
		*cached > *measured.Measurements.InputTokens) {
		t.Fatalf("delivery report cached %d exceeds known input %v", *cached, measured.Measurements.InputTokens)
	}
	if row := harness.deliveryRow(); row.CachedInputTokens > row.InputTokens || row.CacheUnknownRuns != 1 {
		t.Fatalf("objective delivery row = %d cached of %d input, %d cache-unknown runs; want cached unknown",
			row.CachedInputTokens, row.InputTokens, row.CacheUnknownRuns)
	}
}
