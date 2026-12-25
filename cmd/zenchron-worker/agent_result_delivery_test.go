package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestResultDeliveryIsRetriedAfterServerErrors(t *testing.T) {
	harness := newRunHarness(t, fakeChangeScript, nil)
	harness.runner.finishRetryDelay, harness.finishFailures = 10*time.Millisecond, 2
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.result(); result.Status != "succeeded" || harness.finishCalls != 3 {
		t.Fatalf("result = %#v after %d deliveries", result, harness.finishCalls)
	}
	exhausted := newRunHarness(t, fakeChangeScript, nil)
	exhausted.runner.finishRetryDelay, exhausted.finishFailures = 10*time.Millisecond, 99
	if err := exhausted.process(); err == nil || exhausted.finishCalls != finishAttempts {
		t.Fatalf("exhausted delivery error = %v after %d deliveries", err, exhausted.finishCalls)
	}
}

func TestResultDeliveryAcknowledgesOnlyAnAlreadyAcceptedResult(t *testing.T) {
	accepted := newRunHarness(t, fakeChangeScript, nil)
	accepted.runner.finishRetryDelay, accepted.finishFailures = 10*time.Millisecond, 1
	accepted.finishAcceptedBeforeTimeout = true
	accepted.finishDropResponse = true
	accepted.finishConflictBody = "agent run result was already accepted\n"
	if err := accepted.process(); err != nil {
		t.Fatalf("accepted result retry: %v", err)
	}
	if result := accepted.result(); result.Status != "succeeded" || accepted.finishCalls != 2 {
		t.Fatalf("accepted result = %#v after %d deliveries", result, accepted.finishCalls)
	}

	expired := newRunHarness(t, fakeChangeScript, nil)
	expired.runner.finishRetryDelay, expired.finishFailures = 10*time.Millisecond, 1
	expired.finishDropResponse = true
	expired.finishConflictBody = "agent run lease is no longer current\n"
	if err := expired.process(); err == nil || !strings.Contains(err.Error(), "HTTP 409") || len(expired.results) != 0 {
		t.Fatalf("expired lease delivery = %v, results %#v", err, expired.results)
	}
}

// #938: a result that outlives every delivery retry is kept on disk, and a restarted worker delivers it before it
// claims work, so the control plane never hands the same run out to be paid for again.
func TestUndeliveredResultIsDeliveredAfterRestartBeforeAnyClaim(t *testing.T) {
	for name, acceptedBefore := range map[string]bool{"never received": false, "acknowledgement lost": true} {
		t.Run(name, func(t *testing.T) {
			harness := newRunHarness(t, fakeChangeScript, nil)
			harness.runner.finishRetryDelay, harness.finishFailures = time.Millisecond, finishAttempts+1
			if err := harness.process(); err == nil {
				t.Fatal("process succeeded although no delivery did")
			}
			previous := harness.runner
			harness.runner = &agentRunner{client: previous.client, baseURL: previous.baseURL, workerID: previous.workerID,
				results: previous.results, slots: make(chan struct{}, 1)}
			harness.queue = []workerapi.AgentRunCommand{}
			dispatch := func() {
				t.Helper()
				if err := harness.runner.dispatch(t.Context(), nil); err != nil {
					t.Fatalf("dispatch: %v", err)
				}
				harness.runner.running.Wait()
			}
			dispatch() // The control plane is still failing.
			if harness.finishCalls != finishAttempts+1 || harness.claims != 1 {
				t.Fatalf("during the outage: %d deliveries, %d claims", harness.finishCalls, harness.claims)
			}
			if acceptedBefore {
				harness.finishConflictBody = workerapi.AgentRunResultAlreadyAccepted
			}
			dispatch()
			if harness.finishCalls != finishAttempts+2 || harness.claims != 1 {
				t.Fatalf("after the outage: %d deliveries, %d claims", harness.finishCalls, harness.claims)
			}
			if !acceptedBefore {
				if result := harness.result(); result.Status != "succeeded" || result.Attempts != 1 || result.Usage == nil {
					t.Fatalf("redelivered result = %#v", result)
				}
			}
			dispatch()
			if harness.finishCalls != finishAttempts+2 || harness.claims != 2 {
				t.Fatalf("once delivered: %d deliveries, %d claims; want claiming resumed", harness.finishCalls, harness.claims)
			}
			if entries, err := os.ReadDir(harness.runner.results); err != nil || len(entries) != 0 {
				t.Fatalf("saved results after delivery = %v, %v", entries, err)
			}
		})
	}
}

// #938: losing the lease after the provider returned does not lose what was paid for. A finished attempt still delivers
// its result; one cut short reports its usage as a cancellation nobody requested, which settles nothing.
func TestResultSurvivesALeaseLostAfterTheProviderReturned(t *testing.T) {
	for name, test := range map[string]struct {
		verify [][]string
		status string
	}{
		"finished":            {status: "succeeded"},
		"verification failed": {verify: [][]string{{"false"}}, status: "failed"},
		"verifying":           {verify: [][]string{{"sleep", "60"}}, status: "cancelled"},
	} {
		t.Run(name, func(t *testing.T) {
			harness := newRunHarness(t, fakeChangeScript, test.verify)
			harness.staleOnEvent = "Committed "
			if err := harness.process(); err != nil {
				t.Fatalf("process run: %v", err)
			}
			if result := harness.result(); result.Status != test.status || result.Usage == nil || result.Usage.InputTokens != 120 {
				t.Fatalf("result = %#v, want %s with its usage", result, test.status)
			}
		})
	}
}

// #938: a worker stopped while it verifies keeps the usage on disk and reports it after its restart.
func TestWorkerStoppedAfterTheProviderReturnedReportsItsUsageAfterRestart(t *testing.T) {
	harness := newRunHarness(t, fakeChangeScript, [][]string{{"sleep", "60"}})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		for ctx.Err() == nil && !strings.Contains(harness.eventText(), "Committed ") {
			time.Sleep(10 * time.Millisecond)
		}
		stop()
	}()
	projects := []discoveredProject{{ID: harness.command.ProjectID, Name: "repository", Path: harness.repository}}
	if err := harness.runner.process(ctx, projects); err == nil || harness.finishCalls != 0 {
		t.Fatalf("stopped worker: error %v, %d deliveries", err, harness.finishCalls)
	}
	harness.runner.slots, harness.queue = make(chan struct{}, 1), []workerapi.AgentRunCommand{}
	if err := harness.runner.dispatch(t.Context(), nil); err != nil {
		t.Fatalf("dispatch after restart: %v", err)
	}
	harness.runner.running.Wait()
	if result := harness.result(); result.Status != "cancelled" || result.Usage == nil || result.Usage.InputTokens != 120 {
		t.Fatalf("result after restart = %#v, want only the usage", result)
	}
}
