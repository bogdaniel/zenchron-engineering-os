package main

import "github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"

// queueWaitStage names the time a run waited between creation and its first claim.
const queueWaitStage = "queue_wait"

// sumStages adds the graph's attempt phases and first-claim queue waits. A finished attempt without phases (an older
// worker, or one lost before reporting) leaves the stage totals partial.
func (measured *deliveryMeasurements) sumStages(graph workGraph, runs map[string]agentRun) {
	stages, finishedWithout := map[string]float64{}, false
	for _, unit := range graph.Units {
		for _, id := range unit.RunIDs {
			run, exists := runs[id]
			if !exists || len(run.AttemptLog) == 0 {
				continue
			}
			stages[queueWaitStage] += max(run.AttemptLog[0].StartedAt.Sub(run.CreatedAt).Seconds(), 0)
			for _, attempt := range run.AttemptLog {
				if len(attempt.Phases) == 0 {
					finishedWithout = finishedWithout || attempt.FinishedAt != nil
					continue
				}
				measured.AttemptsWithPhases++
				for _, phase := range attempt.Phases {
					stages[phase.Name] += phase.Seconds
				}
			}
		}
	}
	// Queue wait alone is no stage breakdown; without any reported phase the stages stay unknown.
	if measured.AttemptsWithPhases > 0 {
		measured.StageSeconds = stages
	}
	if measured.AttemptsWithPhases == 0 {
		measured.Unknown = append(measured.Unknown, "attempt_phase_seconds")
	} else if finishedWithout {
		measured.Unknown = append(measured.Unknown, "attempt_phase_seconds_for_some_attempts")
	}
}

// latestVerificationEnvironment is where the run's most recent verification that reported one ran (#873).
func latestVerificationEnvironment(run agentRun) *workerapi.VerificationEnvironment {
	for index := len(run.AttemptLog) - 1; index >= 0; index-- {
		if environment := run.AttemptLog[index].VerificationEnvironment; environment != nil {
			return environment
		}
	}
	return nil
}
