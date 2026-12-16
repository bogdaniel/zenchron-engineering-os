package main

import (
	"slices"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

type reportExecution struct {
	RunID           string    `json:"run_id"`
	ResultAttempt   int       `json:"result_attempt,omitzero"`
	UpdatedAt       time.Time `json:"updated_at"`
	Status          string    `json:"status"`
	ProfileID       string    `json:"profile_id,omitempty"`
	ProfileName     string    `json:"profile_name,omitempty"`
	ProfileVersion  int       `json:"profile_version,omitempty"`
	Model           string    `json:"model,omitempty"`
	PersonaID       string    `json:"persona_id,omitempty"`
	PersonaName     string    `json:"persona_name,omitempty"`
	PersonaVersion  int       `json:"persona_version,omitempty"`
	Provider        string    `json:"provider,omitempty"`
	ProviderVersion string    `json:"provider_version,omitempty"`
	Verification    string    `json:"verification,omitempty"`
	Attempts        int       `json:"attempts"`
	CandidateCommit string    `json:"candidate_commit,omitempty"`
	BaseCommit      string    `json:"base_commit_sha,omitempty"`
	CandidateTree   string    `json:"candidate_tree_sha,omitempty"`
	ReviewVerdict   string    `json:"review_verdict,omitempty"`
	ReviewOutcome   string    `json:"review_outcome,omitempty"`
	Publication     string    `json:"publication,omitempty"`
	PullRequestURL  string    `json:"pull_request_url,omitempty"`
	FailureRecorded bool      `json:"failure_recorded,omitempty"`
	// VerificationEnvironment is where the run's latest verification ran, and VerificationPolicy why (#873).
	VerificationEnvironment *workerapi.VerificationEnvironment `json:"verification_environment,omitempty"`
	VerificationPolicy      string                             `json:"verification_policy,omitempty"`
}

func summarizeExecutions(graph workGraph, unit workUnit, runs map[string]agentRun) []reportExecution {
	executions := make([]reportExecution, 0, len(unit.RunIDs))
	for _, id := range unit.RunIDs {
		run, exists := runs[id]
		if !exists {
			continue
		}
		execution := reportExecution{RunID: id, ResultAttempt: run.ResultAttempt, UpdatedAt: run.UpdatedAt,
			Status: run.Status, Attempts: run.Attempts,
			CandidateCommit: run.CommitSHA, BaseCommit: run.BaseCommit, CandidateTree: run.CommitTreeSHA,
			Provider: run.Provider, ProviderVersion: run.ProviderVersion,
			Verification: run.Verification, Publication: run.Publication, PullRequestURL: run.PullRequestURL,
			FailureRecorded: run.Error != "", VerificationEnvironment: lastVerificationEnvironment(run),
			VerificationPolicy: run.VerificationPolicyReason}
		if unit.Kind != unitIntegrate {
			// Only the integrate unit publishes in a graph; another unit's run-level state would claim a pending publication.
			execution.Publication = ""
		}
		if run.Profile != nil {
			execution.ProfileID, execution.ProfileName, execution.ProfileVersion = run.Profile.ID, run.Profile.Name, run.Profile.Version
			execution.Model = run.Profile.Model
			if persona := run.Profile.PersonaSnapshot; persona != nil {
				execution.PersonaID, execution.PersonaName, execution.PersonaVersion = persona.ID, persona.Name, persona.Version
			}
		}
		if unit.Kind == unitReview {
			// #1022: only an admissible verdict is reported as one; a failure is named by its outcome instead.
			execution.ReviewOutcome = graph.reviewOutcome(run)
			if slices.Contains([]string{"accept", "block", reviewUnable}, execution.ReviewOutcome) {
				execution.ReviewVerdict = execution.ReviewOutcome
			}
		}
		executions = append(executions, execution)
	}
	return executions
}

// lastVerificationEnvironment is where the run's last attempt verified (#873), so the row never pairs one attempt's
// status with another's environment. Nil when the last attempt reported none, including a requeued or running attempt
// whose verification status is carried over from an earlier one.
func lastVerificationEnvironment(run agentRun) *workerapi.VerificationEnvironment {
	if len(run.AttemptLog) == 0 {
		return nil
	}
	return run.AttemptLog[len(run.AttemptLog)-1].VerificationEnvironment
}
