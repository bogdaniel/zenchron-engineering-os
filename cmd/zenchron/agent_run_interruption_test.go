package main

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #73: a provider that refuses the run for its own readiness re-queues it without charging the attempt budget, and
// only up to the interruption bound; after that the refusal is an ordinary failure.
func TestProviderUnavailabilityRequeuesWithoutUsingAnAttempt(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	unavailable := func(attempt int) (agentRun, int) {
		return harness.finish(run.ID, `{"status":"failed","error":"The provider reported: usage limit reached",`+
			`"attempts":`+strconv.Itoa(attempt)+`,"termination_reason":"provider_unavailable"}`)
	}
	for attempt := 1; attempt <= maxInfrastructureInterruptions; attempt++ {
		if command := harness.claim(); command.ID != run.ID || command.Attempts != attempt {
			t.Fatalf("claim %d = %#v", attempt, command)
		}
		requeued, status := unavailable(attempt)
		if status != http.StatusOK || requeued.Status != "queued" || requeued.InfrastructureInterruptions != attempt ||
			requeued.implementationAttempts() != 0 {
			t.Fatalf("after interruption %d: %#v, HTTP %d", attempt, requeued, status)
		}
		if _, status := unavailable(attempt); status != http.StatusConflict {
			t.Fatalf("a repeated interruption report was accepted twice: HTTP %d", status)
		}
	}
	events := harness.call(http.MethodGet, "/api/v1/agent-runs/"+run.ID+"/events", "").Body.String()
	if !strings.Contains(events, "waits for it without using an attempt") {
		t.Fatalf("events = %s", events)
	}
	harness.claim()
	exhausted, status := unavailable(maxInfrastructureInterruptions + 1)
	if status != http.StatusOK || exhausted.Status != "failed" ||
		exhausted.TerminationReason != workerapi.TerminationProviderUnavailable || exhausted.implementationAttempts() != 1 {
		t.Fatalf("after the interruption bound: %#v, HTTP %d", exhausted, status)
	}
}

// An interrupted pass leaves the run's previous candidate and diff as they were (#73 review).
func TestProviderUnavailabilityKeepsTheEarlierCandidate(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	unpublished := strings.Replace(pushedResult, `"branch_pushed":true`, `"branch_pushed":false`, 1)
	first, status := harness.finish(run.ID, unpublished)
	if status != http.StatusOK || first.CommitSHA != testCommit || !first.DiffAvailable {
		t.Fatalf("first pass = %#v, HTTP %d", first, status)
	}
	if _, status, message := harness.store.requeueForUnit(run.ID, false); status != 0 {
		t.Fatalf("requeue = %d %s", status, message)
	}
	harness.claim()
	if _, status := harness.finish(run.ID, `{"status":"failed","error":"The provider reported: rate limit",`+
		`"attempts":2,"termination_reason":"provider_unavailable","diff":""}`); status != http.StatusOK {
		t.Fatalf("interruption = HTTP %d", status)
	}
	kept, _ := harness.store.get(run.ID)
	if kept.Status != "queued" || kept.CommitSHA != testCommit || kept.DiffAttempt != 1 ||
		kept.InfrastructureInterruptions != 1 || kept.implementationAttempts() != 1 {
		t.Fatalf("run after the interruption = %#v", kept)
	}
}
