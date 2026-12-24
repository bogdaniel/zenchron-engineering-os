package main

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestProviderUnavailableUntilClassifiesReadinessRefusals(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cases := []struct {
		message   string
		wantOK    bool
		wantUntil time.Time
	}{
		{"Claude AI usage limit reached|1800003600", true, time.Unix(1_800_003_600, 0)},
		{"You've hit your usage limit. Try again later.", true, now.Add(providerUnavailableBackoff)},
		{"429 Too Many Requests: rate limit exceeded", true, now.Add(providerUnavailableBackoff)},
		{"Not logged in · Please run /login", true, now.Add(providerUnavailableBackoff)},
		{"Claude AI usage limit reached|1700000000", true, now.Add(providerUnavailableBackoff)}, // reset in the past
		{"Claude AI usage limit reached|9999999999", true, now.Add(maxProviderUnavailableHold)}, // capped
		{"API Error: Can't reach the API server — check your internet or DNS (ENOTFOUND)", true, now.Add(providerUnavailableBackoff)},
		{"API Error: Unable to connect to API: SSL certificate has expired", false, time.Time{}}, // #231: fails closed
		{"the lookup test failed with ENOTFOUND", false, time.Time{}},
		{"error_max_turns", false, time.Time{}},
		{"the tests failed in parser_test.go", false, time.Time{}},
	}
	for _, test := range cases {
		until, ok := providerUnavailableUntil(test.message, now)
		if ok != test.wantOK || !until.Equal(test.wantUntil) {
			t.Errorf("%q = %v %v, want %v %v", test.message, until, ok, test.wantUntil, test.wantOK)
		}
	}
}

// A held provider reports itself unready, so the control plane hands it no run, and is ready again once the hold
// passes.
func TestHeldProviderIsUnreadyUntilTheHoldPasses(t *testing.T) {
	provider := &cliProvider{id: "codex", ready: true, sandboxVerified: true}
	provider.holdUnavailable(time.Now().Add(time.Hour), "usage limit reached")
	if status := provider.status(context.Background()); status.Ready || provider.readyForRuns() ||
		status.Reason == "" {
		t.Fatalf("held provider status = %#v", status)
	}
	provider.holdUnavailable(time.Now().Add(-time.Second), "usage limit reached")
	if status := provider.status(context.Background()); !status.Ready || !provider.readyForRuns() {
		t.Fatalf("provider after its hold = %#v", status)
	}
}

// #990: Codex names its reset on the worker's clock; the hold lasts until then (the next occurrence), not 5 minutes.
func TestProviderUnavailableUntilReadsCodexClockReset(t *testing.T) {
	now := time.Date(2026, 12, 13, 13, 37, 0, 0, time.Local)
	message := "You've hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), " +
		"visit https://chatgpt.com/settings/usage to purchase more credits or try again at 4:08 PM."
	if until, ok := providerUnavailableUntil(message, now); !ok || !until.Equal(time.Date(2026, 12, 13, 16, 8, 0, 0, time.Local)) {
		t.Fatalf("hold = %v %t, want until 16:08 the same day", until, ok)
	}
	if until, _ := providerUnavailableUntil("usage limit reached, try again at 12:30 am", now); !until.Equal(time.Date(2026, 12, 14, 0, 30, 0, 0, time.Local)) {
		t.Fatalf("a past clock time = %v, want its next occurrence", until)
	}
	if until, _ := providerUnavailableUntil("usage limit, try again at 9:99 PM", now); !until.Equal(now.Add(providerUnavailableBackoff)) {
		t.Fatalf("an invalid clock time = %v, want the default backoff", until)
	}
}

// #990: a held provider's reason fits the heartbeat's limit, so a long refusal never takes the worker offline.
func TestHeldProviderReasonFitsTheHeartbeat(t *testing.T) {
	now := time.Now()
	var hold providerHold
	hold.holdUnavailable(now.Add(time.Hour), "You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), "+
		"visit https://chatgpt.com/settings/usage\nto purchase more credits or try again at 4:08 PM.")
	reason := hold.unavailableHold(now)
	if reason == "" || len(reason) > workerapi.MaxProviderReasonSize || strings.ContainsAny(reason, "\r\n") || !utf8.ValidString(reason) {
		t.Fatalf("held provider reason = %q (%d bytes)", reason, len(reason))
	}
}
