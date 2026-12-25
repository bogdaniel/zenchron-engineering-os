package main

import (
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Seen live: Codex refused with a usage limit, and the run only said "Agent runtime failed".
const usageLimitScript = `cat > /dev/null
echo '{"type":"error","message":"You have hit your usage limit. Try again at 4:50 AM."}'
echo '{"type":"turn.failed","error":{"message":"You have hit your usage limit. Try again at 4:50 AM."}}'
exit 1
`

func TestProviderReportedFailureIsTheRunError(t *testing.T) {
	harness := newRunHarness(t, usageLimitScript, nil)
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.lastResult()
	// #73: a usage limit is the provider's readiness, not the task: it is reported as such and the provider is held
	// unready, so the control plane re-queues the run without charging an attempt.
	if result.Status != "failed" || result.TerminationReason != workerapi.TerminationProviderUnavailable ||
		!strings.Contains(result.Error, "The provider reported: You have hit your usage limit. Try again at 4:50 AM.") ||
		len(result.Error) > workerapi.MaxRunErrorSize {
		t.Fatalf("run result = status %q reason %q error %q", result.Status, result.TerminationReason, result.Error)
	}
	for id, provider := range harness.runner.providers {
		if provider.readyForRuns() {
			t.Fatalf("provider %s is still offered runs after its usage limit", id)
		}
	}
}

// #231: the outage seen live while dogfooding. The control plane requeues a provider_unavailable run without charging it.
const unreachableAPIScript = `cat > /dev/null
echo '{"type":"turn.failed","error":{"message":"API Error: Can'\''t reach the API server — check your internet or DNS (ENOTFOUND)"}}'
exit 1
`

func TestUnreachableProviderAPIHoldsTheProvider(t *testing.T) {
	harness := newRunHarness(t, unreachableAPIScript, nil)
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.lastResult(); result.TerminationReason != workerapi.TerminationProviderUnavailable {
		t.Fatalf("run result = status %q reason %q error %q", result.Status, result.TerminationReason, result.Error)
	}
	for id, provider := range harness.runner.providers {
		if provider.readyForRuns() {
			t.Fatalf("provider %s is still offered runs while its API is unreachable", id)
		}
	}
}
