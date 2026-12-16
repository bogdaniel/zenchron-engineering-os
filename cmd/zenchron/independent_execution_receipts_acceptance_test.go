package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// receiptAcceptanceFixture creates a persisted candidate run and registers the frozen expectation and capture through
// separate host-owned indexes. Admission receives neither record as a caller-controlled argument.
func receiptAcceptanceFixture(t *testing.T, manifest []runtimeExecution) (*agentRunStore,
	independentExecutionReceiptInput, authenticatedExecutionExecutor, capturedExecutionArtifact) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runs.json")
	store, err := openAgentRunStore(path, newWorkerRegistry(), newAgentProfileStore())
	if err != nil {
		t.Fatal(err)
	}
	run := maximalAgentRun(fmt.Sprintf("%032x", 710))
	run.Repository, run.BaseCommit, run.CommitSHA, run.CommitTreeSHA = "github.com/acme/platform",
		strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	run.Attempts = 1
	now := time.Now().UTC()
	run.AttemptLog = []agentRunAttempt{{Attempt: 1, WorkerID: run.WorkerID, StartedAt: now, FinishedAt: &now,
		Status: "succeeded", TerminationReason: "completed", CommitSHA: run.CommitSHA}}
	store.items[run.ID] = run
	store.mu.Lock()
	err = store.persistLocked()
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	const output = "host captured output bytes"
	outputHash := sha256.Sum256([]byte(output))
	outputDigest := hex.EncodeToString(outputHash[:])
	oracleHash := sha256.Sum256([]byte("frozen protected oracle"))
	oracleDigest := hex.EncodeToString(oracleHash[:])
	executor := authenticatedExecutionExecutor{ID: fmt.Sprintf("%032x", 711), Class: "independent_test_agent"}
	subject := verificationSubject{Repository: run.Repository, Target: "main", Head: run.CommitSHA, Base: run.BaseCommit,
		MergeBase: strings.Repeat("e", 40), Tree: run.CommitTreeSHA}
	artifact := capturedExecutionArtifact{ID: outputDigest, Subject: subject, CheckID: "protected-suite",
		FindingLineage: "finding-17", OracleDigest: oracleDigest, ExecutorID: executor.ID, ExecutorClass: executor.Class,
		Output: []byte(output), Manifest: manifest}
	input := independentExecutionReceiptInput{ReceiptID: fmt.Sprintf("%032x", 712), RunID: run.ID, Attempt: 1,
		Subject: subject, CheckID: artifact.CheckID, FindingLineage: artifact.FindingLineage, OracleDigest: oracleDigest,
		ArtifactID: artifact.ID, WorkerReportedOutputDigest: strings.Repeat("0", 64),
		WorkerReportedOutcome: "passed", WorkerReportedDiscoveredTests: len(manifest),
		WorkerReportedExecutedTests: len(manifest), WorkerReportedSkippedTests: 0}
	store.frozenExecutionExpectations = map[string]frozenExecutionExpectation{input.ReceiptID: {
		ReceiptID: input.ReceiptID, RunID: input.RunID, Attempt: input.Attempt, Subject: input.Subject,
		CheckID: input.CheckID, FindingLineage: input.FindingLineage, OracleDigest: input.OracleDigest,
		ExecutorClass: executor.Class, ArtifactID: artifact.ID, Manifest: append([]runtimeExecution(nil), manifest...),
	}}
	store.capturedExecutionArtifacts = map[string]capturedExecutionArtifact{artifact.ID: artifact}
	return store, input, executor, artifact
}

func TestReceiptAdmissionUsesCapturedBytesAndRejectsReplayAfterRestart(t *testing.T) {
	store, input, executor, artifact := receiptAcceptanceFixture(t, []runtimeExecution{{ID: "Test/one", Status: "passed"}})
	input.WorkerReportedOutputDigest = strings.Repeat("0", 64)
	input.WorkerReportedOutcome = "failed"
	input.WorkerReportedDiscoveredTests, input.WorkerReportedExecutedTests = 99, 0
	receipt, err := store.admitIndependentExecutionReceipt(input, executor)
	if err != nil {
		t.Fatalf("admit host-captured receipt despite forged worker summary: %v", err)
	}
	hash := sha256.Sum256(artifact.Output)
	if receipt.OutputDigest != hex.EncodeToString(hash[:]) || receipt.Outcome != "passed" ||
		receipt.Discovered != 1 || receipt.Executed != 1 || receipt.Failed != 0 || receipt.Skipped != 0 ||
		receipt.OracleDigest != artifact.OracleDigest || receipt.FindingLineage != artifact.FindingLineage {
		t.Fatalf("receipt trusted worker claims instead of captured artifact: %#v", receipt)
	}

	reopened, err := openAgentRunStore(store.path, store.registry, store.agents)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.admitIndependentExecutionReceipt(input, executor); !errors.Is(err, errExecutionReceiptReplay) {
		t.Fatalf("same receipt ID after store restart = %v, want replay rejection", err)
	}
}

func TestReceiptAdmissionRejectsCapturedBytesChangedAfterArtifactFreeze(t *testing.T) {
	store, input, executor, artifact := receiptAcceptanceFixture(t, []runtimeExecution{{ID: "Test/one", Status: "passed"}})
	frozenArtifactID := artifact.ID
	frozenOracleDigest := artifact.OracleDigest
	artifact.Output = []byte("candidate substituted output after freeze")
	if artifact.ID != frozenArtifactID || artifact.OracleDigest != frozenOracleDigest {
		t.Fatal("test must retain frozen artifact and oracle identities while tampering captured bytes")
	}
	store.capturedExecutionArtifacts[frozenArtifactID] = artifact
	if _, err := store.admitIndependentExecutionReceipt(input, executor); !errors.Is(err, errExecutionReceiptInvalid) {
		t.Fatalf("tampered captured bytes with frozen identity = %v, want rejection", err)
	}
	if len(store.independentExecutionReceipts) != 0 {
		t.Fatalf("tampered artifact consumed receipt ID: %#v", store.independentExecutionReceipts)
	}
}

func TestReceiptAdmissionBindsEverySubjectAndObligationDimension(t *testing.T) {
	mutations := []struct {
		name string
		edit func(*independentExecutionReceiptInput)
	}{
		{"repository", func(input *independentExecutionReceiptInput) { input.Subject.Repository = "github.com/other/repo" }},
		{"target", func(input *independentExecutionReceiptInput) { input.Subject.Target = "release" }},
		{"head", func(input *independentExecutionReceiptInput) { input.Subject.Head = strings.Repeat("f", 40) }},
		{"base", func(input *independentExecutionReceiptInput) { input.Subject.Base = strings.Repeat("f", 40) }},
		{"merge base", func(input *independentExecutionReceiptInput) { input.Subject.MergeBase = strings.Repeat("f", 40) }},
		{"tree", func(input *independentExecutionReceiptInput) { input.Subject.Tree = strings.Repeat("f", 40) }},
		{"check", func(input *independentExecutionReceiptInput) { input.CheckID = "unrelated-check" }},
		{"finding lineage", func(input *independentExecutionReceiptInput) { input.FindingLineage = "other-finding" }},
		{"frozen oracle digest", func(input *independentExecutionReceiptInput) { input.OracleDigest = strings.Repeat("a", 64) }},
		{"artifact identity", func(input *independentExecutionReceiptInput) { input.ArtifactID = strings.Repeat("b", 64) }},
	}
	for _, mutation := range mutations {
		t.Run(mutation.name, func(t *testing.T) {
			store, input, executor, artifact := receiptAcceptanceFixture(t, []runtimeExecution{{ID: "Test/one", Status: "passed"}})
			mutation.edit(&input)
			if _, err := store.admitIndependentExecutionReceipt(input, executor); !errors.Is(err, errExecutionReceiptInvalid) {
				t.Fatalf("mismatched receipt admission = %v, want rejection", err)
			}
			if len(store.independentExecutionReceipts) != 0 {
				t.Fatalf("rejected receipt consumed identity: %#v", store.independentExecutionReceipts)
			}
		})
	}
}

func TestReceiptAdmissionRejectsUnknownOrCandidateControlledExecutor(t *testing.T) {
	for _, name := range []string{"unknown identity class", "candidate worker identity"} {
		t.Run(name, func(t *testing.T) {
			store, input, executor, artifact := receiptAcceptanceFixture(t, []runtimeExecution{{ID: "Test/one", Status: "passed"}})
			if name == "unknown identity class" {
				executor.Class = "candidate_worker"
			} else {
				executor.ID, artifact.ExecutorID = testWorkerID, testWorkerID
			}
			if _, err := store.admitIndependentExecutionReceipt(input, executor); !errors.Is(err, errExecutionReceiptInvalid) {
				t.Fatalf("untrusted executor admission = %v, want rejection", err)
			}
		})
	}
}

func TestReceiptAdmissionNeverPassesEmptySkippedOrInconsistentSuites(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		manifest []runtimeExecution
		want     string
	}{
		{name: "empty", manifest: nil, want: "not_tested"},
		{name: "all skipped", manifest: []runtimeExecution{{ID: "Test/skip", Status: "skipped"}}, want: "not_tested"},
		{name: "inconsistent duplicate case", manifest: []runtimeExecution{{ID: "Test/one", Status: "passed"},
			{ID: "Test/one", Status: "failed"}}, want: "invalid"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			store, input, executor, artifact := receiptAcceptanceFixture(t, scenario.manifest)
			receipt, err := store.admitIndependentExecutionReceipt(input, executor)
			if scenario.want == "invalid" {
				if !errors.Is(err, errExecutionReceiptInvalid) {
					t.Fatalf("inconsistent suite = %#v, %v; want rejection", receipt, err)
				}
				return
			}
			if err != nil || receipt.Outcome != scenario.want || receipt.Outcome == "passed" {
				t.Fatalf("suite result = %#v, %v; want NOT_TESTED", receipt, err)
			}
		})
	}
}

func TestReceiptAdmissionPersistenceFailureDoesNotConsumeReceiptID(t *testing.T) {
	store, input, executor, artifact := receiptAcceptanceFixture(t, []runtimeExecution{{ID: "Test/one", Status: "passed"}})
	parent := filepath.Join(t.TempDir(), "not-directory")
	if err := os.WriteFile(parent, []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}
	store.independentExecutionReceiptPath = filepath.Join(parent, "receipts.json")
	if _, err := store.admitIndependentExecutionReceipt(input, executor); err == nil {
		t.Fatal("receipt admission succeeded despite persistence failure")
	}
	if len(store.independentExecutionReceipts) != 0 {
		t.Fatalf("failed persistence consumed receipt ID: %#v", store.independentExecutionReceipts)
	}
	store.independentExecutionReceiptPath = store.path + ".execution-receipts"
	if _, err := store.admitIndependentExecutionReceipt(input, executor); err != nil {
		t.Fatalf("receipt retry after persistence failure = %v", err)
	}
}

func TestReceiptAdmissionRejectsSelfConsistentArtifactAbsentFromFrozenResolver(t *testing.T) {
	store, input, executor, artifact := receiptAcceptanceFixture(t, []runtimeExecution{{ID: "Test/one", Status: "passed"}})
	forged := artifact
	forged.Output = []byte("candidate-authored but internally consistent output")
	forgedHash := sha256.Sum256(forged.Output)
	forgedArtifactID, discovered, executed, _, skipped, outcome, err := capturedArtifactIdentity(forged,
		hex.EncodeToString(forgedHash[:]))
	if err != nil {
		t.Fatal(err)
	}
	input.ArtifactID = forgedArtifactID
	input.WorkerReportedOutputDigest = hex.EncodeToString(forgedHash[:])
	input.WorkerReportedOutcome = outcome
	input.WorkerReportedDiscoveredTests, input.WorkerReportedExecutedTests = discovered, executed
	input.WorkerReportedSkippedTests = skipped
	if _, err := store.admitIndependentExecutionReceipt(input, executor); !errors.Is(err, errExecutionReceiptInvalid) {
		t.Fatalf("self-consistent artifact absent from frozen host resolver = %v, want rejection", err)
	}
	if len(store.independentExecutionReceipts) != 0 {
		t.Fatalf("forged artifact consumed receipt ID: %#v", store.independentExecutionReceipts)
	}
}
