package main

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	// executionAssignmentLease is how long an assigned worker holds an expectation before another eligible worker may
	// claim it. ponytail: fixed; make it a policy value when real suites need more than the run timeout.
	executionAssignmentLease = 15 * time.Minute
	// executionTimeoutSeconds bounds one oracle run on the worker. ponytail: fixed; take it from the verification
	// policy once oracles carry their own limits.
	executionTimeoutSeconds = 600
	// ponytail: one policy and one environment identity until a second runner or sandbox exists.
	independentExecutionPolicyID      = "zenchron/independent-execution/1"
	independentExecutionEnvironmentID = "go-test"
)

var errExecutionNotDispatchable = errors.New("run cannot be independently executed")

// claimIndependentExecution assigns one pending expectation to a worker an administrator enrolled as an independent
// executor, and returns what it needs to run the frozen oracle. The assignee, not the producer: the worker must not
// have produced any attempt of the run. An assignment is a persisted lease, so a restart keeps it.
func (store *agentRunStore) claimIndependentExecution(worker workerRecord, granted bool, access requestAccess,
	now time.Time) (workerapi.ExecutionCommand, bool, error) {
	class, eligible := executorClassFor(worker, granted)
	if !eligible || !validHexID(worker.ID) {
		return workerapi.ExecutionCommand{}, false, errExecutionExecutorIneligible
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	ids := make([]string, 0, len(store.pendingExecutionExpectations))
	for id := range store.pendingExecutionExpectations {
		ids = append(ids, id)
	}
	slices.Sort(ids) // ponytail: stable order by receipt id, not by age
	for _, id := range ids {
		pending := store.pendingExecutionExpectations[id]
		run, known := store.items[pending.RunID]
		oracle, frozen := store.oracles.finalized(pending.OracleDigest[:32])
		held := pending.AssignedTo != "" && pending.AssignedUntil != nil && now.Before(*pending.AssignedUntil) &&
			pending.AssignedTo != worker.ID
		produced := run.WorkerID == worker.ID || slices.ContainsFunc(run.AttemptLog, func(attempt agentRunAttempt) bool {
			return attempt.WorkerID == worker.ID
		})
		if !known || !frozen || oracle.Digest != pending.OracleDigest || held || produced ||
			pending.ExecutorClass != class || !access.allows(pending.Subject.Repository) {
			continue
		}
		until := now.Add(executionAssignmentLease).UTC()
		before := pending
		pending.AssignedTo, pending.AssignedUntil = worker.ID, &until
		store.pendingExecutionExpectations[id] = pending
		if err := store.persistIndependentExecutionReceiptsLocked(); err != nil {
			store.pendingExecutionExpectations[id] = before
			return workerapi.ExecutionCommand{}, false, fmt.Errorf("persist execution assignment: %w", err)
		}
		return workerapi.ExecutionCommand{ReceiptID: id, Subject: workerapi.ExecutionSubject(pending.Subject),
			Oracle: workerapi.ExecutionOracle{Repository: oracle.Repository, CheckID: oracle.CheckID,
				FindingLineage: oracle.FindingLineage, Runner: oracle.Runner, Path: oracle.Path, Intent: oracle.Intent,
				Tests: slices.Clone(oracle.Tests), Content: slices.Clone(oracle.Content)},
			OracleDigest: oracle.Digest, TimeoutSeconds: executionTimeoutSeconds}, true, nil
	}
	return workerapi.ExecutionCommand{}, false, nil
}

// executionClaim answers POST /api/v1/workers/{id}/executions/claim on the authenticated worker channel.
func (store *agentRunStore) executionClaim(w http.ResponseWriter, r *http.Request) {
	workerID := strings.ToLower(r.PathValue("id"))
	if !validHexID(workerID) {
		http.Error(w, "worker id is invalid", http.StatusBadRequest)
		return
	}
	worker, online := store.registry.onlineWorker(workerID)
	if !online {
		http.Error(w, "worker is not registered", http.StatusForbidden)
		return
	}
	access := accessFor(r)
	command, claimed, err := store.claimIndependentExecution(worker, access.mayExecuteIndependently(workerID), access, time.Now())
	switch {
	case errors.Is(err, errExecutionExecutorIneligible):
		http.Error(w, err.Error(), http.StatusForbidden)
	case err != nil:
		http.Error(w, "execution assignment could not be stored", http.StatusInternalServerError)
	case !claimed:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusOK, command)
	}
}

// runSubject is the candidate the host's run record names, used to freeze an expectation and as the observed side of
// Chronwarden's subject comparison. ponytail: that comparison is only a consistency check between two copies of the host's
// own record, not an independent reading of the repository, and the merge base is assumed to be the run's base commit; a
// real observation of the repository replaces this when the host has a trusted way to read it.
func runSubject(run agentRun) verificationSubject {
	return verificationSubject{Repository: run.Repository, Target: run.BaseBranch, Head: run.CommitSHA,
		Base: run.BaseCommit, MergeBase: run.BaseCommit, Tree: run.CommitTreeSHA}
}

// independentExecutionSubject derives the exact candidate from the host's own run record, never from the caller. The
// run's branch starts at its base commit, so that commit is also the merge base. ponytail: the base commit and tree are
// what the producing worker reported; the executor re-checks the tree against its checkout before running anything.
func independentExecutionSubject(run agentRun) (verificationSubject, error) {
	subject := runSubject(run)
	finished := slices.ContainsFunc(run.AttemptLog, func(attempt agentRunAttempt) bool {
		return attempt.Attempt == run.Attempts && attempt.FinishedAt != nil && attempt.CommitSHA == run.CommitSHA
	})
	if !subject.valid() || run.AdmitCommit != "" || !run.BranchPushed || !finished || run.Attempts < 1 {
		return verificationSubject{}, errExecutionNotDispatchable
	}
	return subject, nil
}

// independentExecution answers POST /api/v1/agent-runs/{id}/independent-executions: it freezes an expectation that
// binds one finalized oracle to the run's exact published candidate, before any worker is handed anything. Which oracle
// a finding requires is the obligation owner's decision (#1087); this is the entry it calls.
func (store *agentRunStore) independentExecution(w http.ResponseWriter, r *http.Request) {
	var input struct {
		OracleID string `json:"oracle_id"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	store.mu.Lock()
	run, found := store.items[strings.ToLower(r.PathValue("id"))]
	store.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	oracle, frozen := store.oracles.finalized(strings.ToLower(input.OracleID))
	subject, subjectErr := independentExecutionSubject(run)
	if !frozen || oracle.Repository != run.Repository || subjectErr != nil {
		http.Error(w, "a finalized oracle for this repository and a published, finished candidate are required",
			http.StatusUnprocessableEntity)
		return
	}
	receiptID, err := newHexID()
	if err != nil {
		http.Error(w, "receipt id could not be generated", http.StatusInternalServerError)
		return
	}
	pending := pendingExecutionExpectation{ReceiptID: receiptID, RunID: run.ID, Attempt: run.Attempts, Subject: subject,
		CheckID: oracle.CheckID, FindingLineage: oracle.FindingLineage, OracleDigest: oracle.Digest,
		ExecutorClass: executorClassProtectedWorker, PolicyID: independentExecutionPolicyID,
		EnvironmentID: independentExecutionEnvironmentID, RequiredTests: slices.Clone(oracle.Tests)}
	err = store.dispatchIndependentExecution(pending)
	switch {
	case errors.Is(err, errExecutionAlreadyDispatched):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, "independent execution could not be recorded", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusCreated, map[string]string{"receipt_id": receiptID})
	}
}
