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

// recordNoProviderUsage marks the open publish-only attempt, which starts no provider, as having cost nothing, so losing
// its lease does not hide what the run's other attempts reported. A run without any reported usage stays unknown.
func (item *agentRun) recordNoProviderUsage() {
	if item.PublishOnly && slices.ContainsFunc(item.AttemptLog, func(attempt agentRunAttempt) bool { return attempt.Usage != nil }) {
		item.recordAttemptUsage(&workerapi.Usage{CachedInputTokens: new(int64), CacheWriteInputTokens: new(int64),
			CostUSD: new(float64)})
	}
}

// totalUsage is the run's usage over every attempt that reported some. Cached and cache-write input and cost are known
// only when every reporting attempt reported them and no attempt was lost with its lease before reporting; otherwise they
// are unknown, never a partial sum. Runs recorded before attempts kept usage fall back to the run's last reported usage.
func (item agentRun) totalUsage() *workerapi.Usage {
	var total *workerapi.Usage
	cachedKnown, writtenKnown, costKnown := true, true, true
	for _, attempt := range item.AttemptLog {
		usage := attempt.Usage
		if usage == nil {
			if attempt.Status == "lease_expired" {
				// #938: its provider may have been paid without the worker being able to say how much.
				cachedKnown, writtenKnown, costKnown = false, false, false
			}
			continue
		}
		if total == nil {
			total = &workerapi.Usage{CachedInputTokens: new(int64), CacheWriteInputTokens: new(int64),
				CostUSD: new(float64)}
		}
		total.InputTokens += usage.InputTokens
		total.OutputTokens += usage.OutputTokens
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
