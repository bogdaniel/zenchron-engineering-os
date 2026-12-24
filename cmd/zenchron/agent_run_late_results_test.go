package main

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// paidResult is a finished attempt that cost $0.50.
func paidResult(attempt string) string {
	return `{"status":"succeeded","output":"Reviewed.","attempts":` + attempt + `,"termination_reason":"completed",` +
		`"usage":{"input_tokens":100,"output_tokens":25,"cost_usd":0.5}}`
}

func (harness *deliveryHarness) lapseLease(runID string) {
	harness.store.mu.Lock()
	defer harness.store.mu.Unlock()
	item := harness.store.items[runID]
	item.LeaseUntil = time.Now().Add(-time.Second)
	harness.store.items[runID] = item
}

func (harness *deliveryHarness) wantCost(runID string, want float64) {
	harness.t.Helper()
	item, _ := harness.store.get(runID)
	usage := item.totalUsage()
	if usage == nil || usage.CostUSD == nil || *usage.CostUSD != want {
		harness.t.Fatalf("run usage = %+v, want a known cost of $%.2f", usage, want)
	}
}

// #938: a result the control plane could not store until the attempt's lease had lapsed still settles the run, so the
// work is not paid for twice.
func TestLateResultSettlesItsLapsedAttemptInsteadOfRunningAgain(t *testing.T) {
	for name, recoverLease := range map[string]func(*deliveryHarness){
		"lapsed":   func(*deliveryHarness) {},
		"requeued": func(harness *deliveryHarness) { harness.call(http.MethodGet, "/api/v1/agent-runs", "") },
		"restarted": func(harness *deliveryHarness) {
			restarted, err := openAgentRunStore(harness.path, harness.store.registry, harness.store.agents)
			if err != nil {
				harness.t.Fatal(err)
			}
			harness.store = restarted
			harness.server = newMuxWithStores(newObjectiveStore(newProductStore()), newWorkflowStore(), restarted.agents,
				newProductStore(), restarted.registry, restarted)
		},
	} {
		t.Run(name, func(t *testing.T) {
			harness := newDeliveryHarness(t, workerapi.ProviderCodex)
			run := harness.createIssueRun()
			harness.claim()
			// The state file cannot be replaced while a directory has its name.
			saved := harness.path + ".saved"
			if err := os.Rename(harness.path, saved); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(harness.path, 0o700); err != nil {
				t.Fatal(err)
			}
			if _, status := harness.finish(run.ID, paidResult("1")); status != http.StatusInternalServerError {
				t.Fatalf("result during the outage = HTTP %d, want 500", status)
			}
			if err := os.Remove(harness.path); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(saved, harness.path); err != nil {
				t.Fatal(err)
			}
			harness.lapseLease(run.ID)
			recoverLease(harness)
			finished, status := harness.finish(run.ID, paidResult("1"))
			if status != http.StatusOK || finished.Status != "succeeded" || finished.Attempts != 1 ||
				finished.InfrastructureInterruptions != 0 || finished.AttemptLog[0].Status != "succeeded" {
				t.Fatalf("late result = HTTP %d, %#v", status, finished)
			}
			harness.wantCost(run.ID, 0.5)
			claim := harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/claim", "")
			if claim.Code != http.StatusNoContent {
				t.Fatalf("claim after the late result = HTTP %d: the run executes again", claim.Code)
			}
			replay := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/agent-runs/"+run.ID, paidResult("1"))
			if replay.Code != http.StatusConflict || strings.TrimSpace(replay.Body.String()) != workerapi.AgentRunResultAlreadyAccepted {
				t.Fatalf("replayed late result = HTTP %d: %s", replay.Code, replay.Body)
			}
		})
	}
}

// #938: once a newer attempt was claimed the older result stays refused, but what it cost is recorded; until it is,
// the run's cost is unknown rather than the newer attempt's alone.
func TestRefusedStaleResultStillRecordsItsCost(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	harness.lapseLease(run.ID)
	if second := harness.claim(); second.Attempts != 2 {
		t.Fatalf("reclaimed attempt = %d, want 2", second.Attempts)
	}
	finished, status := harness.finish(run.ID, paidResult("2"))
	if status != http.StatusOK || finished.Usage == nil || finished.Usage.CostUSD != nil {
		t.Fatalf("usage while attempt 1 is unaccounted for = HTTP %d, %+v; want an unknown cost", status, finished.Usage)
	}
	for range 2 {
		if _, status := harness.finish(run.ID, paidResult("1")); status != http.StatusConflict {
			t.Fatalf("stale result = HTTP %d, want 409", status)
		}
		harness.wantCost(run.ID, 1)
	}
	if item, _ := harness.store.get(run.ID); item.Attempts != 2 || item.AttemptLog[0].Status != "lease_expired" {
		t.Fatalf("run after the stale result = %#v", item)
	}
}

// A lapsed attempt whose run was cancelled and queued again for new feedback cannot settle that new pass.
func TestLateResultCannotSettleARunQueuedForNewWork(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	harness.lapseLease(run.ID)
	harness.call(http.MethodGet, "/api/v1/agent-runs", "")
	harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/cancel", "")
	if item, status, message := harness.store.requeueForUnit(run.ID, false); item.Status != "queued" {
		t.Fatalf("requeue = %d %s", status, message)
	}
	if _, status := harness.finish(run.ID, paidResult("1")); status != http.StatusConflict {
		t.Fatalf("result of the cancelled attempt = HTTP %d, want 409", status)
	}
	harness.wantCost(run.ID, 0.5)
}

// #938: an attempt its worker had to stop reports only its cost, also when nothing has noticed the lapsed lease yet; the
// run still waits for its next attempt.
func TestInterruptedAttemptRecordsItsCostWithoutSettlingTheRun(t *testing.T) {
	for name, recoverLease := range map[string]func(*deliveryHarness){
		"lapsed":   func(*deliveryHarness) {},
		"requeued": func(harness *deliveryHarness) { harness.call(http.MethodGet, "/api/v1/agent-runs", "") },
	} {
		t.Run(name, func(t *testing.T) {
			harness := newDeliveryHarness(t, workerapi.ProviderCodex)
			run := harness.createIssueRun()
			harness.claim()
			harness.lapseLease(run.ID)
			recoverLease(harness)
			interrupted := strings.NewReplacer("succeeded", "cancelled", "completed", "cancelled").Replace(paidResult("1"))
			if _, status := harness.finish(run.ID, interrupted); status != http.StatusConflict {
				t.Fatalf("interrupted attempt = HTTP %d, want 409", status)
			}
			if second := harness.claim(); second.Attempts != 2 {
				t.Fatalf("next claim = attempt %d, want 2", second.Attempts)
			}
			harness.wantCost(run.ID, 0.5)
		})
	}
}
