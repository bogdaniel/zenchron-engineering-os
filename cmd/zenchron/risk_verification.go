package main

import "github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"

// mutationGuardProblem says why the run's required mutation guard does not stand for head, or "" (#1024). Only the
// worker's evidence for that exact commit counts: evidence of an earlier candidate, or none, as from a worker older
// than the policy, never approves. Advisory and off modes never block.
func (run agentRun) mutationGuardProblem(head string) string {
	if run.VerificationMutationGuard != workerapi.MutationGuardRequired {
		return ""
	}
	risk := run.RiskVerification
	switch {
	case risk == nil || risk.Commit != head:
		return "the required mutation guard has no evidence for " + shortCommit(head) +
			"; the worker may be older than the verification policy"
	case risk.Guard != workerapi.GuardKilled && risk.Guard != workerapi.GuardNotSelected:
		return "the required mutation guard reported " + risk.Guard + " for " + shortCommit(head) + ": " + risk.Reason
	}
	return ""
}

// validRiskVerification accepts a stored mode and evidence the worker contract allows.
func (run agentRun) validRiskVerification() bool {
	return (run.VerificationMutationGuard == "" || workerapi.ValidMutationGuardMode(run.VerificationMutationGuard)) &&
		(run.RiskVerification == nil || run.RiskVerification.Valid())
}
