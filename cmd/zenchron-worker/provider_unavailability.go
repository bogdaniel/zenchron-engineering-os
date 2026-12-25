package main

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	// providerUnavailableBackoff is how long a provider that refused a run stays unready when it named no reset time.
	providerUnavailableBackoff = 5 * time.Minute
	maxProviderUnavailableHold = 24 * time.Hour
)

// providerUnavailableMarkers are the phrases Codex and Claude Code use when they refuse work for their own readiness
// or their connection rather than because of the task (#73). ponytail: substring match on provider messages; switch to structured error
// codes if either CLI exposes them in its JSON stream.
var providerUnavailableMarkers = []string{
	"usage limit", "rate limit", "rate_limit", "quota", "overloaded", "too many requests",
	"not logged in", "please run /login", "authentication", "invalid api key", "unauthorized",
	// #231: Claude Code's DNS failure, as seen live. Only this exact form: TLS, proxy and unknown errors fail closed.
	// ponytail: the hold lives in the worker's memory and Codex has no marker; persist a next-eligible time on the run
	// if a worker restart during an outage matters.
	"check your internet or dns (enotfound)",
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
	if reset, found := clockResetTime(message, now); found {
		until = reset
	}
	if limit := now.Add(maxProviderUnavailableHold); until.After(limit) {
		until = limit
	}
	return until, true
}

// codexResetPattern finds the reset Codex names on the worker's clock, as in "try again at 4:08 PM" (#990).
var codexResetPattern = regexp.MustCompile(`(?i)try again at (1[0-2]|0?[1-9]):([0-5][0-9]) ?([AP]M)`)

// clockResetTime returns the next local time a refusal names, so the hold lasts until the provider's own reset instead
// of the short default that spends a run's infrastructure interruptions during a long outage.
func clockResetTime(message string, now time.Time) (time.Time, bool) {
	match := codexResetPattern.FindStringSubmatch(message)
	if match == nil {
		return time.Time{}, false
	}
	hour, _ := strconv.Atoi(match[1])
	minute, _ := strconv.Atoi(match[2])
	hour %= 12
	if strings.EqualFold(match[3], "PM") {
		hour += 12
	}
	local := now.Local()
	reset := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, time.Local)
	if !reset.After(now) {
		reset = reset.AddDate(0, 0, 1)
	}
	return reset, true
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
	// The heartbeat carries this reason; one longer than the wire allows would take the whole worker offline (#990).
	reason := "provider unavailable until " + hold.unavailableUntil.UTC().Format("15:04 UTC") + ": " + hold.unavailableReason
	return truncateText(strings.Join(strings.Fields(reason), " "), workerapi.MaxProviderReasonSize)
}
