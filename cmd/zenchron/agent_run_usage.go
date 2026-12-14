package main

import (
	"slices"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// recordAttemptUsage keeps what the provider reported for the open attempt, so a later attempt's report does not
// replace it (#276).
func (item *agentRun) recordAttemptUsage(usage *workerapi.Usage) {
	if last := len(item.AttemptLog) - 1; usage != nil && last >= 0 && item.AttemptLog[last].FinishedAt == nil {
		reported := *usage
		item.AttemptLog[last].Usage = &reported
	}
}

// totalUsage is the run's usage over every attempt that reported some. Cached and cache-write input and cost are known
// only when every reporting attempt reported them; otherwise they are unknown, never a partial sum. The total is a
// lower bound, marked partial, when an attempt reported partial usage or may have called the provider without reporting
// any (#1000). Runs recorded before attempts kept usage fall back to the run's last reported usage.
func (item agentRun) totalUsage() *workerapi.Usage {
	var total *workerapi.Usage
	cachedKnown, writtenKnown, costKnown, unreported := true, true, true, false
	for _, attempt := range item.AttemptLog {
		usage := attempt.Usage
		if usage == nil {
			unreported = unreported || attempt.mayHaveCalledProvider()
			continue
		}
		if total == nil {
			total = &workerapi.Usage{CachedInputTokens: new(int64), CacheWriteInputTokens: new(int64),
				CostUSD: new(float64)}
		}
		total.InputTokens += usage.InputTokens
		total.OutputTokens += usage.OutputTokens
		total.Partial = total.Partial || usage.Partial
		if usage.CachedInputTokens == nil {
			cachedKnown = false
		} else {
			*total.CachedInputTokens += *usage.CachedInputTokens
		}
		if usage.CacheWriteInputTokens == nil {
			writtenKnown = false
		} else {
			*total.CacheWriteInputTokens += *usage.CacheWriteInputTokens
		}
		if usage.CostUSD == nil {
			costKnown = false
		} else {
			*total.CostUSD += *usage.CostUSD
		}
	}
	if total == nil {
		return item.Usage
	}
	total.Partial = total.Partial || unreported
	if !cachedKnown {
		total.CachedInputTokens = nil
	}
	if !writtenKnown {
		total.CacheWriteInputTokens = nil
	}
	if !costKnown {
		total.CostUSD = nil
	}
	return total
}

// mayHaveCalledProvider reports whether an attempt without usage may still have used the provider: it ran the provider
// phase, or it has no worker-measured phases at all (still running, a lost lease, or a worker older than #276). Only
// an attempt whose phases show it never reached the provider, such as a publication or an integration, used none.
// A running attempt has no phases yet, so a run with earlier usage reads as partial until that attempt's result lands.
func (attempt agentRunAttempt) mayHaveCalledProvider() bool {
	return len(attempt.Phases) == 0 || slices.ContainsFunc(attempt.Phases, func(phase workerapi.AttemptPhase) bool {
		return phase.Name == workerapi.PhaseProviderExecution
	})
}
