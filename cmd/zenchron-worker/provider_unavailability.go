package main

import (
	"slices"
	"strconv"
	"strings"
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

// holdUnavailable keeps the provider unready until the given time, so no run is claimed for it before then.
func (provider *cliProvider) holdUnavailable(until time.Time, message string) {
	provider.readinessMu.Lock()
	defer provider.readinessMu.Unlock()
	provider.unavailableUntil, provider.unavailableReason = until, truncateText(message, 200)
}

// unavailableHold returns the active hold's reason, or "" once it has passed.
func (provider *cliProvider) unavailableHold(now time.Time) string {
	provider.readinessMu.RLock()
	defer provider.readinessMu.RUnlock()
	if !now.Before(provider.unavailableUntil) {
		return ""
	}
	return "provider unavailable until " + provider.unavailableUntil.UTC().Format("15:04 UTC") + ": " +
		provider.unavailableReason
}
