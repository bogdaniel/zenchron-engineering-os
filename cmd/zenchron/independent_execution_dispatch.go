package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// executorClassProtectedWorker is the only class a registered worker can earn: it advertised
// workerapi.FeatureIndependentExecution on its authenticated heartbeat. ponytail: one class; split by
// capability when a second executor kind (for example a VM runner) is registered.
const executorClassProtectedWorker = "protected_worker"

var errExecutionExecutorIneligible = errors.New("worker is not eligible to execute this expectation")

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
}

func validPendingExpectation(pending pendingExecutionExpectation) bool {
	return validHexID(pending.ReceiptID) && validHexID(pending.RunID) && pending.Attempt > 0 &&
		pending.Subject.valid() && validExecutionCheckID(pending.CheckID) &&
		pending.FindingLineage != "" && len(pending.FindingLineage) <= maxFindingLineage &&
		validDigest(pending.OracleDigest) && validExecutionIdentityClass(pending.ExecutorClass) &&
		validExecutionText(pending.PolicyID, 128) && validExecutionText(pending.EnvironmentID, 128) &&
		len(pending.RequiredTests) > 0 && len(pending.RequiredTests) <= maxIndependentExecutionTests &&
		distinctValidTestIDs(pending.RequiredTests)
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
	store.pendingExecutionExpectations[id] = pending
	if err := store.persistIndependentExecutionReceiptsLocked(); err != nil {
		delete(store.pendingExecutionExpectations, id)
		return fmt.Errorf("persist pending execution expectation: %w", err)
	}
	return nil
}

// executorClassFor derives the class from what the registered worker advertised, never from a request field.
func executorClassFor(worker workerRecord) (string, bool) {
	if slices.Contains(worker.Features, workerapi.FeatureIndependentExecution) {
		return executorClassProtectedWorker, true
	}
	return "", false
}

// admitWorkerExecutionOutput captures the uploaded output, freezes the full expectation, and admits the receipt in one
// persisted step: a failed write leaves the pending expectation in place and nothing admitted, so the worker can
// upload again after a restart, and a second upload after admission is a replay.
func (store *agentRunStore) admitWorkerExecutionOutput(worker workerRecord, receiptID string,
	upload workerapi.ExecutionOutput) (admittedExecutionReceipt, error) {
	class, eligible := executorClassFor(worker)
	if !eligible || !validHexID(worker.ID) {
		return admittedExecutionReceipt{}, errExecutionExecutorIneligible
	}
	if len(upload.Output) == 0 || len(upload.Output) > maxIndependentExecutionArtifactBytes ||
		len(upload.Manifest) > maxIndependentExecutionTests {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, replayed := store.independentExecutionReceipts[receiptID]; replayed {
		return admittedExecutionReceipt{}, errExecutionReceiptReplay
	}
	pending, found := store.pendingExecutionExpectations[receiptID]
	if !found {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	if pending.ExecutorClass != class {
		return admittedExecutionReceipt{}, errExecutionExecutorIneligible
	}
	manifest, ok := manifestForRequiredTests(pending.RequiredTests, upload.Manifest)
	if !ok {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	digest := sha256.Sum256(upload.Output)
	artifact := capturedExecutionArtifact{ID: hex.EncodeToString(digest[:]), Subject: pending.Subject,
		CheckID: pending.CheckID, OracleDigest: pending.OracleDigest, FindingLineage: pending.FindingLineage,
		ExecutorID: worker.ID, ExecutorClass: class, Output: append([]byte(nil), upload.Output...), Manifest: manifest}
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
		http.Error(w, "this worker is not approved for the expectation's repository", http.StatusForbidden)
		return
	}
	receipt, err := store.admitWorkerExecutionOutput(worker, receiptID, upload)
	switch {
	case errors.Is(err, errExecutionReceiptReplay):
		http.Error(w, "execution output was already admitted", http.StatusConflict)
	case errors.Is(err, errExecutionExecutorIneligible):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, errExecutionReceiptInvalid):
		http.Error(w, "execution output does not match its frozen expectation", http.StatusUnprocessableEntity)
	case err != nil:
		http.Error(w, "execution output could not be stored", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusCreated, map[string]string{"receipt_id": receipt.ReceiptID, "outcome": receipt.Outcome})
	}
}
