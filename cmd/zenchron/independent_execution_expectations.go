package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

var errExecutionOracleAwaiting = errors.New("independent execution expectation awaits a finalized oracle")

// freezeIndependentExecutionExpectation durably records the host-frozen expectation before dispatch. A receipt ID is
// never reused: a changed oracle or subject needs a new receipt ID and a new expectation.
func (store *agentRunStore) freezeIndependentExecutionExpectation(expectation frozenExecutionExpectation) error {
	if expectation.OracleDigest == "" {
		return errExecutionOracleAwaiting
	}
	if !validFrozenExpectation(expectation) {
		return errExecutionReceiptInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, taken := store.frozenExecutionExpectations[expectation.ReceiptID]; taken {
		return fmt.Errorf("%w: expectation already frozen", errExecutionReceiptInvalid)
	}
	if _, consumed := store.independentExecutionReceipts[expectation.ReceiptID]; consumed {
		return errExecutionReceiptReplay
	}
	store.frozenExecutionExpectations[expectation.ReceiptID] = expectation
	if err := store.persistIndependentExecutionReceiptsLocked(); err != nil {
		delete(store.frozenExecutionExpectations, expectation.ReceiptID)
		return fmt.Errorf("persist frozen execution expectation: %w", err)
	}
	return nil
}

// captureIndependentExecutionArtifact stores the bytes the host received. The artifact ID is the digest the host
// computes over those bytes; any caller-supplied ID is ignored.
func (store *agentRunStore) captureIndependentExecutionArtifact(artifact capturedExecutionArtifact) (string, error) {
	digest := sha256.Sum256(artifact.Output)
	artifact.ID = hex.EncodeToString(digest[:])
	if _, _, _, _, _, _, err := capturedArtifactIdentity(artifact, artifact.ID); err != nil {
		return "", errExecutionReceiptInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, exists := store.capturedExecutionArtifacts[artifact.ID]; exists {
		return "", fmt.Errorf("%w: artifact already captured", errExecutionReceiptInvalid)
	}
	store.capturedExecutionArtifacts[artifact.ID] = artifact
	if err := store.persistIndependentExecutionReceiptsLocked(); err != nil {
		delete(store.capturedExecutionArtifacts, artifact.ID)
		return "", fmt.Errorf("persist captured execution artifact: %w", err)
	}
	return artifact.ID, nil
}

func validFrozenExpectation(expectation frozenExecutionExpectation) bool {
	return validHexID(expectation.ReceiptID) && validHexID(expectation.RunID) && expectation.Attempt > 0 &&
		expectation.Subject.valid() && validExecutionCheckID(expectation.CheckID) &&
		expectation.FindingLineage != "" && len(expectation.FindingLineage) <= maxFindingLineage &&
		validDigest(expectation.OracleDigest) && validExecutionIdentityClass(expectation.ExecutorClass) &&
		len(expectation.Manifest) <= maxIndependentExecutionTests
}

// validStoredArtifact re-derives the digest from the stored bytes so tampered state fails startup.
func validStoredArtifact(artifact capturedExecutionArtifact) bool {
	digest := sha256.Sum256(artifact.Output)
	if artifact.ID != hex.EncodeToString(digest[:]) {
		return false
	}
	_, _, executed, _, _, _, err := capturedArtifactIdentity(artifact, artifact.ID)
	return err == nil && (artifact.NotTestedReason == "" || (executed == 0 && workerapi.ValidNotTestedReason(artifact.NotTestedReason)))
}
