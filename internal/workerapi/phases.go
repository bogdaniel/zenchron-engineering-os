package workerapi

import "math"

// Attempt phases a worker times while it executes a claim (#276). They separate the provider's productive work from
// the worker's preparation, verification and publication overhead.
const (
	PhaseRepositoryPreparation = "repository_preparation"
	PhaseProviderExecution     = "provider_execution"
	PhaseIntegration           = "integration"
	PhaseCandidateCommit       = "candidate_commit"
	PhaseVerification          = "verification"
	PhasePublication           = "publication"
	// PhaseMutationGuard reruns verification on seeded mutants of the candidate (#1024).
	PhaseMutationGuard = "mutation_guard"

	maxPhaseSeconds = 7 * 24 * 60 * 60
)

// AttemptPhase is the measured wall time of one phase of an attempt on the worker.
type AttemptPhase struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
}

// ValidAttemptPhases accepts known phases, each at most once, with finite non-negative durations.
func ValidAttemptPhases(phases []AttemptPhase) bool {
	seen := make(map[string]bool, len(phases))
	for _, phase := range phases {
		switch phase.Name {
		case PhaseRepositoryPreparation, PhaseProviderExecution, PhaseIntegration, PhaseCandidateCommit,
			PhaseVerification, PhasePublication, PhaseMutationGuard:
		default:
			return false
		}
		if seen[phase.Name] || math.IsNaN(phase.Seconds) || phase.Seconds < 0 || phase.Seconds > maxPhaseSeconds {
			return false
		}
		seen[phase.Name] = true
	}
	return true
}
