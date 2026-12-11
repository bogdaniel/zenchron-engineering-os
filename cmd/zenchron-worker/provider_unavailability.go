package main

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// providerUnavailableBackoff is how long a provider that refused a run stays unready when it named no reset time.
	providerUnavailableBackoff = 5 * time.Minute
	maxProviderUnavailableHold = 24 * time.Hour
)

// providerUnavailableMarkers are the phrases Codex and Claude Code use when they refuse work for their own readiness
// rather than because of the task (#73). ponytail: substring match on provider messages; switch to structured error
// codes if either CLI exposes them in its JSON stream.
var providerUnavailableMarkers = []string{
	"usage limit", "rate limit", "rate_limit", "quota", "overloaded", "too many requests",
	"not logged in", "please run /login", "authentication", "invalid api key", "unauthorized",
}

// providerUnavailableUntil reports whether the provider's own failure message says it cannot run now, and until
// when the worker should hold it unready. Claude Code appends the reset time as "|<unix seconds>".
func providerUnavailableUntil(message string, now time.Time) (time.Time, bool) {
	lower := strings.ToLower(message)
	if !slices.ContainsFunc(providerUnavailableMarkers, func(marker string) bool { return strings.Contains(lower, marker) }) {
		return time.Time{}, false
	}
	until := now.Add(providerUnavailableBackoff)
	if _, suffix, found := strings.Cut(message, "|"); found {
		if seconds, err := strconv.ParseInt(strings.TrimSpace(suffix), 10, 64); err == nil {
			if reset := time.Unix(seconds, 0); reset.After(now) {
				until = reset
			}
		}
	}
	if limit := now.Add(maxProviderUnavailableHold); until.After(limit) {
		until = limit
	}
	return until, true
}

// providerHold keeps a provider unready after it refused a run for its own readiness (#73). Every provider kind embeds
// it, so CLI and native providers share one hold.
type providerHold struct {
	holdMu            sync.RWMutex
	unavailableUntil  time.Time
	unavailableReason string
}

// holdUnavailable keeps the provider unready until the given time, so no run is claimed for it before then.
func (hold *providerHold) holdUnavailable(until time.Time, message string) {
	hold.holdMu.Lock()
	defer hold.holdMu.Unlock()
	hold.unavailableUntil, hold.unavailableReason = until, truncateText(message, 200)
}

// unavailableHold returns the active hold's reason, or "" once it has passed.
func (hold *providerHold) unavailableHold(now time.Time) string {
	hold.holdMu.RLock()
	defer hold.holdMu.RUnlock()
	if !now.Before(hold.unavailableUntil) {
		return ""
	}
	return "provider unavailable until " + hold.unavailableUntil.UTC().Format("15:04 UTC") + ": " + hold.unavailableReason
}
