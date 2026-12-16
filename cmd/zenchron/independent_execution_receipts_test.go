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

func executionReceiptFixture(t *testing.T, tests []runtimeExecution) (*agentRunStore, agentRun, independentExecutionReceiptInput,
	authenticatedExecutionExecutor, capturedExecutionArtifact) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent-runs.json")
	store, err := openAgentRunStore(path, newWorkerRegistry(), newAgentProfileStore())
	if err != nil {
		t.Fatal(err)
	}
	run := maximalAgentRun(fmt.Sprintf("%032x", 101))
	now := time.Now().UTC()
	run.Repository, run.BaseCommit, run.CommitSHA, run.CommitTreeSHA = "github.com/acme/platform",
		strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	run.Attempts, run.AttemptLog = 1, []agentRunAttempt{{Attempt: 1, WorkerID: run.WorkerID, StartedAt: now,
		FinishedAt: &now, Status: "succeeded", TerminationReason: "completed", CommitSHA: run.CommitSHA}}
	store.items[run.ID] = run
	store.mu.Lock()
	err = store.persistLocked()
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	executor := authenticatedExecutionExecutor{ID: fmt.Sprintf("%032x", 202), Class: "independent_test_agent"}
	artifact := capturedExecutionArtifact{Subject: verificationSubject{Repository: run.Repository, Target: run.Branch, Head: run.CommitSHA,
		Base: run.BaseCommit, MergeBase: strings.Repeat("b", 40), Tree: run.CommitTreeSHA},
		CheckID: "protected-tests", OracleDigest: digest("frozen oracle"), FindingLineage: "graph-1", ExecutorID: executor.ID,
		ExecutorClass: executor.Class, Output: []byte("captured verification output"), Manifest: tests}
	input := independentExecutionReceiptInput{ReceiptID: fmt.Sprintf("%032x", 303), RunID: run.ID, Attempt: 1,
		Subject: artifact.Subject, CheckID: artifact.CheckID, OracleDigest: artifact.OracleDigest,
		FindingLineage: artifact.FindingLineage}
	refreshExecutionReceipt(t, &input, &artifact)
	store.frozenExecutionExpectations[input.ReceiptID] = frozenExecutionExpectation{ReceiptID: input.ReceiptID,
		RunID: input.RunID, Attempt: input.Attempt, Subject: input.Subject, CheckID: input.CheckID,
		FindingLineage: input.FindingLineage, OracleDigest: input.OracleDigest, ExecutorClass: executor.Class,
		ArtifactID: artifact.ID, Manifest: append([]runtimeExecution(nil), artifact.Manifest...)}
	store.capturedExecutionArtifacts[artifact.ID] = artifact
	return store, run, input, executor, artifact
}

func refreshExecutionReceipt(t *testing.T, input *independentExecutionReceiptInput, artifact *capturedExecutionArtifact) {
	t.Helper()
	outputDigest := sha256.Sum256(artifact.Output)
	input.WorkerReportedOutputDigest = hex.EncodeToString(outputDigest[:])
	artifactID, discovered, executed, _, skipped, outcome, err := capturedArtifactIdentity(*artifact, input.WorkerReportedOutputDigest)
	if err != nil {
		t.Fatal(err)
	}
	artifact.ID, input.ArtifactID, input.WorkerReportedOutcome = artifactID, artifactID, outcome
	input.WorkerReportedDiscoveredTests, input.WorkerReportedExecutedTests, input.WorkerReportedSkippedTests =
		discovered, executed, skipped
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func TestIndependentExecutionReceiptDerivesAndPersistsHostEvidence(t *testing.T) {
	store, run, input, executor, _ := executionReceiptFixture(t, []runtimeExecution{{ID: "Test/valid", Status: "passed"},
		{ID: "Test/invalid", Status: "failed"}})
	receipt, err := store.admitIndependentExecutionReceipt(input, executor)
	if err != nil || receipt.Outcome != "failed" || receipt.OutputDigest != input.WorkerReportedOutputDigest ||
		receipt.Discovered != 2 || receipt.Executed != 2 || receipt.Failed != 1 || receipt.Skipped != 0 || receipt.RunID != run.ID ||
		receipt.Subject != input.Subject || receipt.CheckID != input.CheckID || receipt.OracleDigest != input.OracleDigest ||
		receipt.ExecutorID != executor.ID || receipt.ExecutorClass != executor.Class {
		t.Fatalf("admitted receipt = %#v, error %v", receipt, err)
	}
	reopened, err := openAgentRunStore(store.path, store.registry, store.agents)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.admitIndependentExecutionReceipt(input, executor); !errors.Is(err, errExecutionReceiptReplay) {
		t.Fatalf("replayed receipt after restart = %v, want consumed-ID refusal", err)
	}
	if got := reopened.independentExecutionReceipts[input.ReceiptID]; got != receipt {
		t.Fatalf("durable receipt = %#v, want %#v", got, receipt)
	}
}

func TestIndependentExecutionReceiptRejectsMismatchedAndForgedClaims(t *testing.T) {
	rows := []struct {
		name   string
		mutate func(*independentExecutionReceiptInput, *authenticatedExecutionExecutor, *capturedExecutionArtifact)
	}{
		{"wrong repository", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.Subject.Repository = "github.com/other/platform"
		}},
		{"wrong target", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.Subject.Target = "other-branch"
		}},
		{"wrong finding lineage", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.FindingLineage = "graph-2"
		}},
		{"wrong head", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.Subject.Head = strings.Repeat("e", 40)
		}},
		{"wrong base", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.Subject.Base = strings.Repeat("e", 40)
		}},
		{"wrong merge base", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.Subject.MergeBase = strings.Repeat("e", 40)
		}},
		{"wrong tree", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.Subject.Tree = strings.Repeat("e", 40)
		}},
		{"wrong check", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.CheckID = "unrelated-check"
		}},
		{"wrong oracle digest", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.OracleDigest = digest("another oracle")
		}},
		{"wrong artifact ID", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.ArtifactID = digest("forged artifact")
		}},
		{"wrong executor", func(_ *independentExecutionReceiptInput, executor *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			executor.ID = fmt.Sprintf("%032x", 404)
		}},
		{"worker forged output digest", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.WorkerReportedOutputDigest = digest("forged output")
		}},
		{"worker forged outcome", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.WorkerReportedOutcome = "failed"
		}},
		{"worker forged counts", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.WorkerReportedExecutedTests++
		}},
		{"wrong attempt", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.Attempt++
		}},
		{"wrong run", func(input *independentExecutionReceiptInput, _ *authenticatedExecutionExecutor, _ *capturedExecutionArtifact) {
			input.RunID = fmt.Sprintf("%032x", 505)
		}},
		{"producer reused as executor", func(_ *independentExecutionReceiptInput, executor *authenticatedExecutionExecutor,
			artifact *capturedExecutionArtifact) {
			executor.ID, artifact.ExecutorID = testWorkerID, testWorkerID
		}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			store, _, input, executor, artifact := executionReceiptFixture(t,
				[]runtimeExecution{{ID: "Test/valid", Status: "passed"}})
			row.mutate(&input, &executor, &artifact)
			receipt, err := store.admitIndependentExecutionReceipt(input, executor)
			if strings.HasPrefix(row.name, "worker forged") {
				if err != nil || receipt.Outcome != "passed" || receipt.OutputDigest != digest("captured verification output") {
					t.Fatalf("worker claims overrode frozen host evidence: %#v, %v", receipt, err)
				}
				return
			}
			if !errors.Is(err, errExecutionReceiptInvalid) {
				t.Fatalf("forged or mismatched receipt error = %v", err)
			}
			if len(store.independentExecutionReceipts) != 0 {
				t.Fatalf("invalid receipt consumed an ID: %#v", store.independentExecutionReceipts)
			}
		})
	}
}

func TestIndependentExecutionReceiptPersistenceFailureDoesNotConsumeID(t *testing.T) {
	store, _, input, executor, _ := executionReceiptFixture(t, []runtimeExecution{{ID: "Test/valid", Status: "passed"}})
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parent, []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}
	store.independentExecutionReceiptPath = filepath.Join(parent, "receipts.json")
	if _, err := store.admitIndependentExecutionReceipt(input, executor); err == nil {
		t.Fatal("receipt persisted beneath a file")
	}
	if len(store.independentExecutionReceipts) != 0 {
		t.Fatalf("failed persistence consumed the receipt ID: %#v", store.independentExecutionReceipts)
	}
	store.independentExecutionReceiptPath = store.path + ".execution-receipts"
	if _, err := store.admitIndependentExecutionReceipt(input, executor); err != nil {
		t.Fatalf("receipt retry after persistence failure = %v", err)
	}
}

func TestIndependentExecutionReceiptEmptyOrSkippedSuiteIsNotTested(t *testing.T) {
	for _, tests := range [][]runtimeExecution{nil, {{ID: "Test/skipped", Status: "skipped"}}} {
		store, _, input, executor, _ := executionReceiptFixture(t, tests)
		receipt, err := store.admitIndependentExecutionReceipt(input, executor)
		if err != nil || receipt.Outcome != "not_tested" || receipt.Outcome == "passed" ||
			receipt.Executed != 0 || receipt.Discovered != receipt.Skipped {
			t.Fatalf("empty/skipped receipt = %#v, error %v", receipt, err)
		}
	}
}

func TestIndependentExecutionReceiptRejectsInvalidManifestAndArtifactBounds(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*independentExecutionReceiptInput, *capturedExecutionArtifact)
	}{
		{"unknown manifest outcome", func(_ *independentExecutionReceiptInput, artifact *capturedExecutionArtifact) {
			artifact.Manifest[0].Status = "ignored"
		}},
		{"duplicate manifest test", func(_ *independentExecutionReceiptInput, artifact *capturedExecutionArtifact) {
			artifact.Manifest = append(artifact.Manifest, artifact.Manifest[0])
		}},
		{"oversized captured output", func(_ *independentExecutionReceiptInput, artifact *capturedExecutionArtifact) {
			artifact.Output = make([]byte, maxIndependentExecutionArtifactBytes+1)
		}},
	}
	for _, row := range tests {
		t.Run(row.name, func(t *testing.T) {
			store, _, input, executor, artifact := executionReceiptFixture(t,
				[]runtimeExecution{{ID: "Test/valid", Status: "passed"}})
			row.mutate(&input, &artifact)
			store.capturedExecutionArtifacts[input.ArtifactID] = artifact
			if _, err := store.admitIndependentExecutionReceipt(input, executor); !errors.Is(err, errExecutionReceiptInvalid) {
				t.Fatalf("invalid artifact accepted: %v", err)
			}
		})
	}
}
