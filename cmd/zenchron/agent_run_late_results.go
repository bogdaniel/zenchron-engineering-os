package main

import (
	"net/http"
	"slices"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// reopenLapsedAttempt undoes expireLease for a run that still waits in the queue only because its last attempt's lease
// lapsed, so that attempt's late result can settle it instead of the work being executed again (#938). It reports false
// for any other run. A run queued for new work since has a later UpdatedAt than the attempt's end.
func (item *agentRun) reopenLapsedAttempt() bool {
	if item.Status != "queued" || len(item.AttemptLog) == 0 {
		return false
	}
	last := &item.AttemptLog[len(item.AttemptLog)-1]
	if last.Status != "lease_expired" || last.FinishedAt == nil || !last.FinishedAt.Equal(item.UpdatedAt) {
		return false
	}
	interruptions := 0
	for _, attempt := range item.AttemptLog {
		if attempt.Status == "lease_expired" || attempt.TerminationReason == workerapi.TerminationProviderUnavailable {
			interruptions++
		}
	}
	// Interruptions past the bound were charged to the attempt budget, so only an earlier one is given back.
	if interruptions <= maxInfrastructureInterruptions && item.InfrastructureInterruptions > 0 {
		item.InfrastructureInterruptions--
	}
	item.Status = "running"
	last.FinishedAt, last.Status, last.TerminationReason = nil, "", ""
	return true
}

// recordLapsedUsage keeps what an attempt cost when its result was refused: it came too late, or its worker had to stop
// the attempt, whose lease may not have been closed yet. A failed save is reported, so the worker keeps the result and
// sends it again.
func (store *agentRunStore) recordLapsedUsage(runID, workerID string, input workerapi.AgentRunResult) (int, string) {
	if input.Usage == nil {
		return 0, ""
	}
	_, status, message := store.update(runID, func(item *agentRun) (int, string) {
		index := slices.IndexFunc(item.AttemptLog, func(attempt agentRunAttempt) bool {
			return attempt.Attempt == input.Attempts && attempt.WorkerID == workerID &&
				(attempt.FinishedAt == nil || attempt.Status == "lease_expired") && attempt.Usage == nil
		})
		if index < 0 {
			return http.StatusConflict, "no attempt waits for its usage"
		}
		item.AttemptLog[index].Usage = input.Usage
		return 0, ""
	})
	if status == http.StatusInternalServerError {
		return status, message
	}
	return 0, ""
}
