package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// executorClassProtectedWorker is the only class a registered worker can earn: it advertised
// workerapi.FeatureIndependentExecution on its authenticated heartbeat. ponytail: one class; split by
// capability when a second executor kind (for example a VM runner) is registered.
const executorClassProtectedWorker = "protected_worker"

var (
	errExecutionExecutorIneligible = errors.New("worker is not eligible to execute this expectation")
	errExecutionAlreadyDispatched  = errors.New("this oracle is already dispatched for this run attempt")
	errExecutionNotAssignee        = errors.New("only the worker assigned this expectation may upload its output")
	errExecutionReceiptNotYours    = errors.New("this receipt was admitted for another worker")
)

// pendingExecutionExpectation is the host-frozen expectation persisted before dispatch. Everything the output cannot
// know is here; the artifact identity is added when the host captures the output and freezes the full expectation.
type pendingExecutionExpectation struct {
	ReceiptID      string              `json:"receipt_id"`
	RunID          string              `json:"run_id"`
	Attempt        int                 `json:"attempt"`
	Subject        verificationSubject `json:"subject"`
	CheckID        string              `json:"check_id"`
	FindingLineage string              `json:"finding_lineage"`
	OracleDigest   string              `json:"oracle_digest"`
	ExecutorClass  string              `json:"executor_class"`
	PolicyID       string              `json:"policy_id"`
	EnvironmentID  string              `json:"environment_id"`
	RequiredTests  []string            `json:"required_tests"`
	// AssignedTo and AssignedUntil are the host's lease of this expectation to one authorized worker (#1023). Only the
	// assignee may upload; once the lease ends another eligible worker may claim it. Both are omitted until claimed, so
	// state written before this field existed loads unchanged.
	AssignedTo    string     `json:"assigned_to,omitempty"`
	AssignedUntil *time.Time `json:"assigned_until,omitempty"`
}

func validPendingExpectation(pending pendingExecutionExpectation) bool {
	return validHexID(pending.ReceiptID) && validHexID(pending.RunID) && pending.Attempt > 0 &&
		pending.Subject.valid() && validExecutionCheckID(pending.CheckID) &&
		pending.FindingLineage != "" && len(pending.FindingLineage) <= maxFindingLineage &&
		validDigest(pending.OracleDigest) && validExecutionIdentityClass(pending.ExecutorClass) &&
		validExecutionText(pending.PolicyID, 128) && validExecutionText(pending.EnvironmentID, 128) &&
		len(pending.RequiredTests) > 0 && len(pending.RequiredTests) <= maxIndependentExecutionTests &&
		distinctValidTestIDs(pending.RequiredTests) && validExecutionAssignment(pending)
}

// validExecutionAssignment: an expectation is unassigned or has a worker and a lease end, never half of each.
func validExecutionAssignment(pending pendingExecutionExpectation) bool {
	if pending.AssignedTo == "" {
		return pending.AssignedUntil == nil
	}
	return validHexID(pending.AssignedTo) && pending.AssignedUntil != nil
}

func distinctValidTestIDs(ids []string) bool {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validExecutionTestID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// dispatchIndependentExecution durably records the expectation before the host hands the oracle to an executor. An
// obligation whose oracle is not finalized yet stays awaiting; the host never invents a digest.
func (store *agentRunStore) dispatchIndependentExecution(pending pendingExecutionExpectation) error {
	if pending.OracleDigest == "" {
		return errExecutionOracleAwaiting
	}
	if !validPendingExpectation(pending) {
		return errExecutionReceiptInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	id := pending.ReceiptID
	_, pendingTaken := store.pendingExecutionExpectations[id]
	_, frozenTaken := store.frozenExecutionExpectations[id]
	if pendingTaken || frozenTaken {
		return fmt.Errorf("%w: expectation already recorded", errExecutionReceiptInvalid)
	}
	if _, consumed := store.independentExecutionReceipts[id]; consumed {
		return errExecutionReceiptReplay
	}
	if store.executionDispatchedLocked(pending) {
		return errExecutionAlreadyDispatched
	}
	store.pendingExecutionExpectations[id] = pending
	if err := store.persistIndependentExecutionReceiptsLocked(); err != nil {
		delete(store.pendingExecutionExpectations, id)
		return fmt.Errorf("persist pending execution expectation: %w", err)
	}
	return nil
}

// executionDispatchedLocked reports whether this run attempt already has a pending, frozen or admitted execution of the
// same oracle, so one oracle is never dispatched twice against one candidate attempt.
func (store *agentRunStore) executionDispatchedLocked(pending pendingExecutionExpectation) bool {
	same := func(runID string, attempt int, digest string) bool {
		return runID == pending.RunID && attempt == pending.Attempt && digest == pending.OracleDigest
	}
	for _, other := range store.pendingExecutionExpectations {
		if same(other.RunID, other.Attempt, other.OracleDigest) {
			return true
		}
	}
	for _, other := range store.independentExecutionReceipts {
		if same(other.RunID, other.Attempt, other.OracleDigest) {
			return true
		}
	}
	return false
}

// executorClassFor derives the class from two host-held facts, never from a request field: an administrator enrolled
// this worker as an independent executor (granted), and the worker's authenticated heartbeat says it can run one. The
// heartbeat alone is a self-declaration and earns nothing.
func executorClassFor(worker workerRecord, granted bool) (string, bool) {
	if granted && slices.Contains(worker.Features, workerapi.FeatureIndependentExecution) {
		return executorClassProtectedWorker, true
	}
	return "", false
}

// admitWorkerExecutionOutput captures the uploaded output, freezes the full expectation, and admits the receipt in one
// persisted step: a failed write leaves the pending expectation in place and nothing admitted, so the worker can
// upload again after a restart, and a second upload after admission is a replay.
func (store *agentRunStore) admitWorkerExecutionOutput(worker workerRecord, granted bool, receiptID string,
	upload workerapi.ExecutionOutput) (admittedExecutionReceipt, error) {
	class, eligible := executorClassFor(worker, granted)
	if !eligible || !validHexID(worker.ID) {
		return admittedExecutionReceipt{}, errExecutionExecutorIneligible
	}
	if len(upload.Output) == 0 || len(upload.Output) > maxIndependentExecutionArtifactBytes ||
		len(upload.Manifest) > maxIndependentExecutionTests {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if admitted, replayed := store.independentExecutionReceipts[receiptID]; replayed {
		if admitted.ExecutorID != worker.ID {
			return admittedExecutionReceipt{}, errExecutionReceiptNotYours
		}
		return admittedExecutionReceipt{}, errExecutionReceiptReplay
	}
	pending, found := store.pendingExecutionExpectations[receiptID]
	if !found {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	if pending.ExecutorClass != class {
		return admittedExecutionReceipt{}, errExecutionExecutorIneligible
	}
	if pending.AssignedTo != worker.ID {
		return admittedExecutionReceipt{}, errExecutionNotAssignee
	}
	// The host derives the results from the raw output it received; the worker's manifest is only cross-checked, so a
	// manifest that disagrees with the output is refused rather than believed.
	derived, err := workerapi.GoTestOutcomes(upload.Output, pending.RequiredTests)
	if err != nil || !sameExecutionOutcomes(derived, upload.Manifest) {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	manifest, ok := manifestForRequiredTests(pending.RequiredTests, derived)
	if !ok || !notTestedReasonFits(upload.NotTestedReason, derived) {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	digest := sha256.Sum256(upload.Output)
	artifact := capturedExecutionArtifact{ID: hex.EncodeToString(digest[:]), Subject: pending.Subject,
		CheckID: pending.CheckID, OracleDigest: pending.OracleDigest, FindingLineage: pending.FindingLineage,
		ExecutorID: worker.ID, ExecutorClass: class, Output: append([]byte(nil), upload.Output...), Manifest: manifest,
		NotTestedReason: upload.NotTestedReason}
	if _, _, _, _, _, _, err := capturedArtifactIdentity(artifact, artifact.ID); err != nil {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	if _, exists := store.capturedExecutionArtifacts[artifact.ID]; exists {
		return admittedExecutionReceipt{}, fmt.Errorf("%w: artifact already captured", errExecutionReceiptInvalid)
	}
	expectation := frozenExecutionExpectation{ReceiptID: receiptID, RunID: pending.RunID, Attempt: pending.Attempt,
		Subject: pending.Subject, CheckID: pending.CheckID, FindingLineage: pending.FindingLineage,
		OracleDigest: pending.OracleDigest, ExecutorClass: class, ArtifactID: artifact.ID, Manifest: manifest}
	input := independentExecutionReceiptInput{ReceiptID: receiptID, RunID: pending.RunID, Attempt: pending.Attempt,
		Subject: pending.Subject, CheckID: pending.CheckID, OracleDigest: pending.OracleDigest,
		ArtifactID: artifact.ID, FindingLineage: pending.FindingLineage}
	store.frozenExecutionExpectations[receiptID] = expectation
	store.capturedExecutionArtifacts[artifact.ID] = artifact
	delete(store.pendingExecutionExpectations, receiptID)
	receipt, err := store.admitIndependentExecutionReceiptLocked(input,
		authenticatedExecutionExecutor{ID: worker.ID, Class: class})
	if err != nil {
		store.rollbackWorkerExecutionLocked(pending, artifact.ID)
		return admittedExecutionReceipt{}, err
	}
	return receipt, nil
}

// rollbackWorkerExecutionLocked restores the pre-upload state after a refused or unpersisted admission.
func (store *agentRunStore) rollbackWorkerExecutionLocked(pending pendingExecutionExpectation, artifactID string) {
	delete(store.frozenExecutionExpectations, pending.ReceiptID)
	delete(store.capturedExecutionArtifacts, artifactID)
	store.pendingExecutionExpectations[pending.ReceiptID] = pending
}

// sameExecutionOutcomes compares results by test id and status, ignoring order.
// notTestedReasonFits accepts no reason, or a known one when the host-derived results show nothing was executed: a worker
// cannot label an executed run as not run, or attach a free-text reason.
func notTestedReasonFits(reason string, derived []workerapi.ExecutionTestOutcome) bool {
	if reason == "" {
		return true
	}
	return workerapi.ValidNotTestedReason(reason) && !slices.ContainsFunc(derived, func(outcome workerapi.ExecutionTestOutcome) bool {
		return outcome.Status != workerapi.ExecutionSkipped
	})
}

func sameExecutionOutcomes(derived, reported []workerapi.ExecutionTestOutcome) bool {
	if len(derived) != len(reported) {
		return false
	}
	status := make(map[string]string, len(derived))
	for _, outcome := range derived {
		status[outcome.ID] = outcome.Status
	}
	for _, outcome := range reported {
		if got, known := status[outcome.ID]; !known || got != outcome.Status {
			return false
		}
		delete(status, outcome.ID)
	}
	return true
}

// manifestForRequiredTests accepts the worker's per-test results only when they cover exactly the tests the host
// required: a missing, extra or repeated test, or an unknown status, is refused rather than counted.
func manifestForRequiredTests(required []string, reported []workerapi.ExecutionTestOutcome) ([]runtimeExecution, bool) {
	if len(reported) != len(required) {
		return nil, false
	}
	wanted := make(map[string]bool, len(required))
	for _, id := range required {
		wanted[id] = true
	}
	manifest := make([]runtimeExecution, 0, len(reported))
	for _, outcome := range reported {
		if !wanted[outcome.ID] {
			return nil, false
		}
		delete(wanted, outcome.ID) // a repeated id finds nothing left and is refused
		manifest = append(manifest, runtimeExecution{ID: outcome.ID, Status: outcome.Status})
	}
	return manifest, true
}

// uploadDenial is the durable record of a refused worker upload; the subject is the receipt it named.
func uploadDenial(workerID, receiptID, rule string) denialRecord {
	return denialRecord{Operation: "independent-execution.upload", Actor: workerID, Subject: receiptID, Rule: rule}
}

// executionOutput answers POST /api/v1/workers/{id}/executions/{receiptID}/output on the existing authenticated worker
// channel. The caller supplies bytes and per-test results only; identity, class and expectation come from the host.
func (store *agentRunStore) executionOutput(w http.ResponseWriter, r *http.Request) {
	workerID, receiptID := strings.ToLower(r.PathValue("id")), strings.ToLower(r.PathValue("receiptID"))
	if !validHexID(workerID) || !validHexID(receiptID) {
		http.Error(w, "worker or receipt id is invalid", http.StatusBadRequest)
		return
	}
	var upload workerapi.ExecutionOutput
	if !decodeJSONBody(w, r, &upload) {
		return
	}
	worker, online := store.registry.onlineWorker(workerID)
	if !online {
		http.Error(w, "worker is not registered", http.StatusForbidden)
		return
	}
	store.mu.Lock()
	pending, found := store.pendingExecutionExpectations[receiptID]
	store.mu.Unlock()
	if found && !accessFor(r).allows(pending.Subject.Repository) {
		store.oracles.refuseAndRecord(w, uploadDenial(workerID, receiptID, "repository-access"), http.StatusForbidden,
			"this worker is not approved for the expectation's repository")
		return
	}
	receipt, err := store.admitWorkerExecutionOutput(worker, accessFor(r).mayExecuteIndependently(workerID), receiptID, upload)
	switch {
	case errors.Is(err, errExecutionReceiptReplay):
		http.Error(w, "execution output was already admitted", http.StatusConflict)
	case errors.Is(err, errExecutionReceiptNotYours):
		store.oracles.refuseAndRecord(w, uploadDenial(workerID, receiptID, "receipt-owner"), http.StatusForbidden, err.Error())
	case errors.Is(err, errExecutionNotAssignee):
		store.oracles.refuseAndRecord(w, uploadDenial(workerID, receiptID, "assigned-executor"), http.StatusForbidden, err.Error())
	case errors.Is(err, errExecutionExecutorIneligible):
		store.oracles.refuseAndRecord(w, uploadDenial(workerID, receiptID, "independent-executor"), http.StatusForbidden, err.Error())
	case errors.Is(err, errExecutionReceiptInvalid):
		http.Error(w, "execution output does not match its frozen expectation", http.StatusUnprocessableEntity)
	case err != nil:
		http.Error(w, "execution output could not be stored", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusCreated, map[string]string{"receipt_id": receipt.ReceiptID, "outcome": receipt.Outcome})
	}
}
