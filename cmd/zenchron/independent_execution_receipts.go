package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	// ponytail: cap each artifact at the existing 1 MiB VM console ceiling and its manifest at 100k cases; raise only
	// after #969/#970 pin the capture and runtime-manifest bounds.
	maxIndependentExecutionArtifactBytes = 1 << 20
	maxIndependentExecutionTests         = 100_000
)

var (
	errExecutionReceiptInvalid = errors.New("independent execution receipt is invalid")
	errExecutionReceiptReplay  = errors.New("independent execution receipt ID was already consumed")
)

type verificationSubject struct {
	Repository string `json:"repository"`
	Target     string `json:"target"`
	Head       string `json:"head"`
	Base       string `json:"base"`
	MergeBase  string `json:"merge_base"`
	Tree       string `json:"tree"`
}

func (subject verificationSubject) valid() bool {
	return validGitRemote(subject.Repository) && validExecutionCheckID(subject.Target) && fullGitSHA(subject.Head) && fullGitSHA(subject.Base) &&
		fullGitSHA(subject.MergeBase) && fullGitSHA(subject.Tree)
}

type independentExecutionReceiptInput struct {
	ReceiptID                     string
	RunID                         string
	Attempt                       int
	Subject                       verificationSubject
	CheckID                       string
	OracleDigest                  string
	ArtifactID                    string
	FindingLineage                string
	WorkerReportedOutputDigest    string
	WorkerReportedOutcome         string
	WorkerReportedDiscoveredTests int
	WorkerReportedExecutedTests   int
	WorkerReportedSkippedTests    int
}

// authenticatedExecutionExecutor comes from host authentication, not worker receipt fields.
type authenticatedExecutionExecutor struct {
	ID    string
	Class string
}

type runtimeExecution struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// capturedExecutionArtifact must be resolved from the host-owned immutable artifact store.
type capturedExecutionArtifact struct {
	ID             string
	Subject        verificationSubject
	CheckID        string
	OracleDigest   string
	FindingLineage string
	ExecutorID     string
	ExecutorClass  string
	Output         []byte
	Manifest       []runtimeExecution
	// NotTestedReason labels a run that executed nothing; empty otherwise.
	NotTestedReason string
}

// frozenExecutionExpectation is captured by the host before an independent suite starts.
type frozenExecutionExpectation struct {
	ReceiptID      string
	RunID          string
	Attempt        int
	Subject        verificationSubject
	CheckID        string
	FindingLineage string
	OracleDigest   string
	ExecutorClass  string
	ArtifactID     string
	Manifest       []runtimeExecution
}

type admittedExecutionReceipt struct {
	ReceiptID      string              `json:"receipt_id"`
	RunID          string              `json:"run_id"`
	Attempt        int                 `json:"attempt"`
	Subject        verificationSubject `json:"subject"`
	CheckID        string              `json:"check_id"`
	OracleDigest   string              `json:"oracle_digest"`
	FindingLineage string              `json:"finding_lineage"`
	ArtifactID     string              `json:"artifact_id"`
	OutputDigest   string              `json:"output_digest"`
	ExecutorID     string              `json:"executor_id"`
	ExecutorClass  string              `json:"executor_class"`
	Outcome        string              `json:"outcome"`
	Discovered     int                 `json:"discovered"`
	Executed       int                 `json:"executed"`
	Failed         int                 `json:"failed"`
	Skipped        int                 `json:"skipped"`
	// NotTestedReason is the worker's label for why nothing was executed, kept only on a not_tested receipt.
	NotTestedReason string    `json:"not_tested_reason,omitempty"`
	AdmittedAt      time.Time `json:"admitted_at"`
}

// ponytail: expectations and artifacts share the receipt state file (1 MiB artifact cap against the 64 MiB file limit);
// move artifacts to content-addressed files when the file limit is reached.
type independentExecutionReceiptState struct {
	Version      int                                    `json:"version"`
	Receipts     map[string]admittedExecutionReceipt    `json:"receipts"`
	Expectations map[string]frozenExecutionExpectation  `json:"expectations,omitempty"`
	Pending      map[string]pendingExecutionExpectation `json:"pending,omitempty"`
	Artifacts    map[string]capturedExecutionArtifact   `json:"artifacts,omitempty"`
}

// openIndependentExecutionReceipts loads receipt history; unreadable history stops startup.
func (store *agentRunStore) openIndependentExecutionReceipts() error {
	store.independentExecutionReceipts = map[string]admittedExecutionReceipt{}
	if store.independentExecutionReceiptPath == "" {
		return nil
	}
	var state independentExecutionReceiptState
	exists, err := loadStateFileWithLimit(store.independentExecutionReceiptPath, &state, maxAgentRunStateFileSize)
	if err != nil {
		return fmt.Errorf("load independent execution receipts: %w", err)
	}
	if !exists {
		return nil
	}
	if state.Version != stateFileVersion || state.Receipts == nil {
		return errors.New("load independent execution receipts: unsupported or invalid state")
	}
	for id, receipt := range state.Receipts {
		if id != receipt.ReceiptID || !validStoredExecutionReceipt(receipt) {
			return fmt.Errorf("load independent execution receipts: invalid record %q", id)
		}
	}
	for id, expectation := range state.Expectations {
		if id != expectation.ReceiptID || !validFrozenExpectation(expectation) {
			return fmt.Errorf("load independent execution receipts: invalid expectation %q", id)
		}
	}
	for id, pending := range state.Pending {
		_, frozen := state.Expectations[id]
		_, admitted := state.Receipts[id]
		if id != pending.ReceiptID || !validPendingExpectation(pending) || frozen || admitted {
			return fmt.Errorf("load independent execution receipts: invalid pending expectation %q", id)
		}
	}
	for id, artifact := range state.Artifacts {
		if id != artifact.ID || !validStoredArtifact(artifact) {
			return fmt.Errorf("load independent execution receipts: invalid artifact %q", id)
		}
	}
	store.independentExecutionReceipts = state.Receipts
	store.frozenExecutionExpectations = orEmptyMap(state.Expectations)
	store.pendingExecutionExpectations = orEmptyMap(state.Pending)
	store.capturedExecutionArtifacts = orEmptyMap(state.Artifacts)
	return nil
}

func orEmptyMap[V any](values map[string]V) map[string]V {
	if values == nil {
		return map[string]V{}
	}
	return values
}

func validStoredExecutionReceipt(receipt admittedExecutionReceipt) bool {
	return validHexID(receipt.ReceiptID) && validHexID(receipt.RunID) && receipt.Attempt > 0 &&
		receipt.Subject.valid() && validExecutionCheckID(receipt.CheckID) && receipt.FindingLineage != "" &&
		len(receipt.FindingLineage) <= maxFindingLineage && validDigest(receipt.OracleDigest) &&
		validDigest(receipt.ArtifactID) && validDigest(receipt.OutputDigest) && validHexID(receipt.ExecutorID) &&
		validExecutionIdentityClass(receipt.ExecutorClass) &&
		receipt.Discovered >= 0 && receipt.Executed >= 0 && receipt.Skipped >= 0 &&
		receipt.Discovered <= maxIndependentExecutionTests && receipt.Executed <= receipt.Discovered &&
		receipt.Failed >= 0 && receipt.Failed <= receipt.Executed && receipt.Skipped <= receipt.Discovered &&
		receipt.Executed+receipt.Skipped == receipt.Discovered && validExecutionOutcome(receipt) &&
		(receipt.NotTestedReason == "" || (receipt.Executed == 0 && workerapi.ValidNotTestedReason(receipt.NotTestedReason))) &&
		!receipt.AdmittedAt.IsZero()
}

func validExecutionOutcome(receipt admittedExecutionReceipt) bool {
	switch receipt.Outcome {
	case "passed":
		return receipt.Discovered > 0 && receipt.Executed == receipt.Discovered && receipt.Failed == 0 && receipt.Skipped == 0
	case "failed":
		return receipt.Discovered > 0 && receipt.Executed == receipt.Discovered && receipt.Failed > 0 && receipt.Skipped == 0
	case "not_tested":
		return receipt.Discovered == 0 || receipt.Executed == 0 || receipt.Skipped > 0
	}
	return false
}

func (store *agentRunStore) validateIndependentExecutionReceiptLinks() error {
	for id, receipt := range store.independentExecutionReceipts {
		run, exists, err := store.anyRun(receipt.RunID)
		if err != nil || !exists {
			return fmt.Errorf("load independent execution receipts: run for record %s is unavailable", id)
		}
		if receipt.Subject.Repository != run.Repository || receipt.Attempt > run.Attempts {
			return fmt.Errorf("load independent execution receipts: record %s does not match its run", id)
		}
		attemptFound := false
		for _, attempt := range run.AttemptLog {
			if attempt.Attempt == receipt.Attempt && attempt.CommitSHA == receipt.Subject.Head {
				attemptFound = true
				break
			}
		}
		if !attemptFound {
			return fmt.Errorf("load independent execution receipts: record %s does not match its attempt", id)
		}
	}
	return nil
}

// admitIndependentExecutionReceipt resolves the host-frozen expectation and captured artifact before admission.
func (store *agentRunStore) admitIndependentExecutionReceipt(input independentExecutionReceiptInput,
	executor authenticatedExecutionExecutor) (admittedExecutionReceipt, error) {
	if !validHexID(input.ReceiptID) {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.admitIndependentExecutionReceiptLocked(input, executor)
}

func (store *agentRunStore) admitIndependentExecutionReceiptLocked(input independentExecutionReceiptInput,
	executor authenticatedExecutionExecutor) (admittedExecutionReceipt, error) {
	if _, replayed := store.independentExecutionReceipts[input.ReceiptID]; replayed {
		return admittedExecutionReceipt{}, errExecutionReceiptReplay
	}
	expectation, expected := store.frozenExecutionExpectations[input.ReceiptID]
	artifact, captured := store.capturedExecutionArtifacts[input.ArtifactID]
	if !expected || !captured || !matchesFrozenExpectation(input, executor, expectation, artifact) {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	run, exists := store.items[input.RunID]
	if !exists {
		var err error
		run, exists, err = store.archivedLocked(input.RunID)
		if err != nil {
			return admittedExecutionReceipt{}, fmt.Errorf("%w: run history is unavailable", errExecutionReceiptInvalid)
		}
	}
	if !exists {
		return admittedExecutionReceipt{}, fmt.Errorf("%w: run is unavailable", errExecutionReceiptInvalid)
	}
	receipt, err := deriveExecutionReceipt(input, executor, artifact, run, time.Now().UTC())
	if err != nil {
		return admittedExecutionReceipt{}, err
	}
	if store.independentExecutionReceipts == nil {
		store.independentExecutionReceipts = map[string]admittedExecutionReceipt{}
	}
	store.independentExecutionReceipts[input.ReceiptID] = receipt
	if err := store.persistIndependentExecutionReceiptsLocked(); err != nil {
		delete(store.independentExecutionReceipts, input.ReceiptID)
		return admittedExecutionReceipt{}, fmt.Errorf("persist independent execution receipt: %w", err)
	}
	return receipt, nil
}

func matchesFrozenExpectation(input independentExecutionReceiptInput, executor authenticatedExecutionExecutor,
	expectation frozenExecutionExpectation, artifact capturedExecutionArtifact) bool {
	return expectation.ReceiptID == input.ReceiptID && expectation.RunID == input.RunID &&
		expectation.Attempt == input.Attempt && expectation.Subject == input.Subject &&
		expectation.CheckID == input.CheckID && expectation.FindingLineage == input.FindingLineage &&
		expectation.OracleDigest == input.OracleDigest && expectation.ArtifactID == input.ArtifactID &&
		expectation.ExecutorClass == executor.Class && artifact.ID == expectation.ArtifactID &&
		artifact.Subject == expectation.Subject && artifact.CheckID == expectation.CheckID &&
		artifact.FindingLineage == expectation.FindingLineage && artifact.OracleDigest == expectation.OracleDigest &&
		artifact.ExecutorClass == expectation.ExecutorClass && equalRuntimeExecutions(artifact.Manifest, expectation.Manifest)
}

func equalRuntimeExecutions(left, right []runtimeExecution) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func (store *agentRunStore) persistIndependentExecutionReceiptsLocked() error {
	if store.independentExecutionReceiptPath == "" {
		return nil
	}
	return writeStateFileWithLimit(store.independentExecutionReceiptPath, independentExecutionReceiptState{
		Version: stateFileVersion, Receipts: store.independentExecutionReceipts,
		Expectations: store.frozenExecutionExpectations, Pending: store.pendingExecutionExpectations,
		Artifacts: store.capturedExecutionArtifacts,
	}, maxAgentRunStateFileSize)
}

func deriveExecutionReceipt(input independentExecutionReceiptInput, executor authenticatedExecutionExecutor,
	artifact capturedExecutionArtifact, run agentRun, admittedAt time.Time) (admittedExecutionReceipt, error) {
	if !validHexID(input.RunID) || run.ID != input.RunID || !validHexID(run.WorkerID) ||
		input.Attempt < 1 || input.Attempt != run.Attempts || !input.Subject.valid() ||
		!validExecutionCheckID(input.CheckID) || !validDigest(input.OracleDigest) || !validDigest(input.ArtifactID) ||
		!validHexID(executor.ID) || !validExecutionIdentityClass(executor.Class) || executor.ID == run.WorkerID ||
		input.Subject != artifact.Subject || input.FindingLineage == "" || len(input.FindingLineage) > maxFindingLineage ||
		input.FindingLineage != artifact.FindingLineage || input.CheckID != artifact.CheckID || input.OracleDigest != artifact.OracleDigest ||
		executor.ID != artifact.ExecutorID || executor.Class != artifact.ExecutorClass ||
		run.Repository != input.Subject.Repository || run.CommitSHA != input.Subject.Head ||
		run.BaseCommit != input.Subject.Base || run.CommitTreeSHA != input.Subject.Tree {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	found := false
	for _, attempt := range run.AttemptLog {
		if attempt.Attempt == input.Attempt && attempt.WorkerID != executor.ID && attempt.FinishedAt != nil &&
			(attempt.Status == "succeeded" || attempt.Status == "failed") && attempt.CommitSHA == input.Subject.Head {
			found = true
			break
		}
	}
	if !found || len(artifact.Output) > maxIndependentExecutionArtifactBytes ||
		len(artifact.Manifest) > maxIndependentExecutionTests {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	outputDigest := sha256.Sum256(artifact.Output)
	outputDigestHex := hex.EncodeToString(outputDigest[:])
	artifactID, discovered, executed, failed, skipped, outcome, err := capturedArtifactIdentity(artifact, outputDigestHex)
	if err != nil || artifact.ID != artifactID || input.ArtifactID != artifactID {
		return admittedExecutionReceipt{}, errExecutionReceiptInvalid
	}
	return admittedExecutionReceipt{ReceiptID: input.ReceiptID, RunID: input.RunID, Attempt: input.Attempt,
		Subject: input.Subject, CheckID: input.CheckID, OracleDigest: input.OracleDigest,
		FindingLineage: input.FindingLineage, ArtifactID: artifactID,
		OutputDigest: outputDigestHex, ExecutorID: executor.ID, ExecutorClass: executor.Class, Outcome: outcome,
		Discovered: discovered, Executed: executed, Failed: failed, Skipped: skipped, NotTestedReason: artifact.NotTestedReason, AdmittedAt: admittedAt}, nil
}

func capturedArtifactIdentity(artifact capturedExecutionArtifact, outputDigest string) (string, int, int, int, int, string, error) {
	if !validDigest(outputDigest) || !validDigest(artifact.OracleDigest) || !validExecutionCheckID(artifact.CheckID) ||
		!validHexID(artifact.ExecutorID) || !validExecutionIdentityClass(artifact.ExecutorClass) || !artifact.Subject.valid() ||
		artifact.FindingLineage == "" || len(artifact.FindingLineage) > maxFindingLineage ||
		len(artifact.Output) > maxIndependentExecutionArtifactBytes || len(artifact.Manifest) > maxIndependentExecutionTests {
		return "", 0, 0, 0, 0, "", errExecutionReceiptInvalid
	}
	seen := make(map[string]bool, len(artifact.Manifest))
	discovered, executed, skipped, failed := len(artifact.Manifest), 0, 0, 0
	for _, test := range artifact.Manifest {
		if !validExecutionTestID(test.ID) || seen[test.ID] {
			return "", 0, 0, 0, 0, "", errExecutionReceiptInvalid
		}
		seen[test.ID] = true
		switch test.Status {
		case "passed":
			executed++
		case "failed":
			executed++
			failed++
		case "skipped":
			skipped++
		default:
			return "", 0, 0, 0, 0, "", errExecutionReceiptInvalid
		}
	}
	outcome := "not_tested"
	if discovered > 0 && skipped == 0 && executed == discovered {
		outcome = "passed"
		if failed > 0 {
			outcome = "failed"
		}
	}
	return outputDigest, discovered, executed, failed, skipped, outcome, nil
}

func validExecutionCheckID(value string) bool       { return validExecutionText(value, 128) }
func validExecutionIdentityClass(value string) bool { return validExecutionText(value, 64) }
func validExecutionTestID(value string) bool        { return validExecutionText(value, 256) }

func validExecutionText(value string, maximum int) bool {
	if value == "" || len(value) > maximum || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func validDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && strings.ToLower(value) == value
}
