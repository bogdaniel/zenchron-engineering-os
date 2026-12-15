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

// totalUsage is the run's usage over every attempt that reported some. An input or output count reported by only some
// attempts is kept as a lower bound and marks the total partial; one no attempt reported stays unknown, never zero
// (#1000). Cached and cache-write input are known only when
// every reporting attempt reported them and its input; otherwise they are unknown, never a partial sum, so a total
// never holds more cached input than the input it knows. A cost reported by only some
// attempts is kept as a lower bound and marks the total partial (#1000), so the known dollars still count and are never
// read as the whole cost; no reported cost at all stays unknown. The total is also a lower bound, marked partial, when
// an attempt reported partial usage or may have called the provider without reporting any. Runs recorded before
// attempts kept usage fall back to the run's last reported usage.
func (item agentRun) totalUsage() *workerapi.Usage {
	var total *workerapi.Usage
	cachedKnown, writtenKnown, unreported, inputMissing, outputMissing := true, true, false, false, false
	addCount := func(sum, count *int64, missing *bool) *int64 {
		switch {
		case count == nil:
			*missing = true
			return sum
		case sum == nil:
			return new(*count)
		}
		return new(*sum + *count)
	}
	costReported, costMissing := false, false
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
		total.InputTokens = addCount(total.InputTokens, usage.InputTokens, &inputMissing)
		total.OutputTokens = addCount(total.OutputTokens, usage.OutputTokens, &outputMissing)
		total.Partial = total.Partial || usage.Partial
		// An attempt's cached parts belong to its input: with that input unknown, summing them could exceed the known input.
		if usage.CachedInputTokens == nil || usage.InputTokens == nil {
			cachedKnown = false
		} else {
			*total.CachedInputTokens += *usage.CachedInputTokens
		}
		if usage.CacheWriteInputTokens == nil || usage.InputTokens == nil {
			writtenKnown = false
		} else {
			*total.CacheWriteInputTokens += *usage.CacheWriteInputTokens
		}
		if usage.CostUSD == nil {
			costMissing = true
		} else {
			costReported = true
			*total.CostUSD += *usage.CostUSD
		}
	}
	if total == nil {
		return item.Usage
	}
	countLowerBound := (inputMissing && total.InputTokens != nil) || (outputMissing && total.OutputTokens != nil)
	total.Partial = total.Partial || unreported || (costReported && costMissing) || countLowerBound
	if !cachedKnown {
		total.CachedInputTokens = nil
	}
	if !writtenKnown {
		total.CacheWriteInputTokens = nil
	}
	if !costReported {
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
