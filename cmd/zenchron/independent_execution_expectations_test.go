package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type expectationFixture struct {
	path        string
	store       *agentRunStore
	expectation frozenExecutionExpectation
	artifact    capturedExecutionArtifact
	executor    authenticatedExecutionExecutor
}

func newExpectationFixture(t *testing.T) expectationFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent-runs.json")
	store, err := openAgentRunStore(path, newWorkerRegistry(), newAgentProfileStore())
	if err != nil {
		t.Fatal(err)
	}
	run := maximalAgentRun(fmt.Sprintf("%032x", 720))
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
	output := []byte("host captured protected output")
	outputDigest := sha256.Sum256(output)
	oracleDigest := sha256.Sum256([]byte("finalized protected oracle"))
	executor := authenticatedExecutionExecutor{ID: fmt.Sprintf("%032x", 721), Class: "independent_test_agent"}
	subject := verificationSubject{Repository: run.Repository, Target: "main", Head: run.CommitSHA, Base: run.BaseCommit,
		MergeBase: strings.Repeat("e", 40), Tree: run.CommitTreeSHA}
	manifest := []runtimeExecution{{ID: "Test/one", Status: "passed"}}
	return expectationFixture{path: path, store: store, executor: executor,
		expectation: frozenExecutionExpectation{ReceiptID: fmt.Sprintf("%032x", 722), RunID: run.ID, Attempt: 1,
			Subject: subject, CheckID: "protected-suite", FindingLineage: "finding-17",
			OracleDigest: hex.EncodeToString(oracleDigest[:]), ExecutorClass: executor.Class,
			ArtifactID: hex.EncodeToString(outputDigest[:]), Manifest: manifest},
		artifact: capturedExecutionArtifact{Subject: subject, CheckID: "protected-suite", FindingLineage: "finding-17",
			OracleDigest: hex.EncodeToString(oracleDigest[:]), ExecutorID: executor.ID,
			ExecutorClass: executor.Class, Output: output, Manifest: manifest}}
}

func (fixture expectationFixture) admission() independentExecutionReceiptInput {
	expectation := fixture.expectation
	return independentExecutionReceiptInput{ReceiptID: expectation.ReceiptID, RunID: expectation.RunID,
		Attempt: expectation.Attempt, Subject: expectation.Subject, CheckID: expectation.CheckID,
		FindingLineage: expectation.FindingLineage, OracleDigest: expectation.OracleDigest,
		ArtifactID: expectation.ArtifactID, WorkerReportedOutcome: "failed", WorkerReportedDiscoveredTests: 99}
}

func TestFrozenExpectationWaitsForOracleAndNeverReusesReceiptID(t *testing.T) {
	fixture := newExpectationFixture(t)
	awaiting := fixture.expectation
	awaiting.OracleDigest = ""
	if err := fixture.store.freezeIndependentExecutionExpectation(awaiting); !errors.Is(err, errExecutionOracleAwaiting) {
		t.Fatalf("freeze without oracle = %v, want awaiting-oracle", err)
	}
	if len(fixture.store.frozenExecutionExpectations) != 0 {
		t.Fatalf("awaiting-oracle created an expectation: %#v", fixture.store.frozenExecutionExpectations)
	}
	if err := fixture.store.freezeIndependentExecutionExpectation(fixture.expectation); err != nil {
		t.Fatalf("freeze finalized expectation: %v", err)
	}
	changed := fixture.expectation
	changed.OracleDigest = strings.Repeat("a", 64)
	if err := fixture.store.freezeIndependentExecutionExpectation(changed); !errors.Is(err, errExecutionReceiptInvalid) {
		t.Fatalf("changed oracle under same receipt ID = %v, want rejection", err)
	}
	if got := fixture.store.frozenExecutionExpectations[changed.ReceiptID]; got.OracleDigest != fixture.expectation.OracleDigest {
		t.Fatalf("outstanding expectation was mutated: %q", got.OracleDigest)
	}
}

func TestFrozenExpectationAndCapturedArtifactSurviveRestartForAdmission(t *testing.T) {
	fixture := newExpectationFixture(t)
	if err := fixture.store.freezeIndependentExecutionExpectation(fixture.expectation); err != nil {
		t.Fatal(err)
	}
	artifactID, err := fixture.store.captureIndependentExecutionArtifact(fixture.artifact)
	if err != nil {
		t.Fatal(err)
	}
	if artifactID != fixture.expectation.ArtifactID {
		t.Fatalf("captured artifact ID %q, want host digest %q", artifactID, fixture.expectation.ArtifactID)
	}
	reopened, err := openAgentRunStore(fixture.path, fixture.store.registry, fixture.store.agents)
	if err != nil {
		t.Fatalf("reopen after freeze and capture: %v", err)
	}
	receipt, err := reopened.admitIndependentExecutionReceipt(fixture.admission(), fixture.executor)
	if err != nil {
		t.Fatalf("admit after restart: %v", err)
	}
	if receipt.Outcome != "passed" || receipt.Discovered != 1 || receipt.Executed != 1 {
		t.Fatalf("receipt derived from worker claims: %#v", receipt)
	}
	restarted, err := openAgentRunStore(fixture.path, fixture.store.registry, fixture.store.agents)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.admitIndependentExecutionReceipt(fixture.admission(), fixture.executor); !errors.Is(err, errExecutionReceiptReplay) {
		t.Fatalf("replay after second restart = %v, want replay rejection", err)
	}
}

func TestCapturedArtifactRejectsOversizedOutputAndDuplicateBytes(t *testing.T) {
	fixture := newExpectationFixture(t)
	oversized := fixture.artifact
	oversized.Output = make([]byte, maxIndependentExecutionArtifactBytes+1)
	if _, err := fixture.store.captureIndependentExecutionArtifact(oversized); !errors.Is(err, errExecutionReceiptInvalid) {
		t.Fatalf("oversized artifact = %v, want rejection", err)
	}
	if _, err := fixture.store.captureIndependentExecutionArtifact(fixture.artifact); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.captureIndependentExecutionArtifact(fixture.artifact); !errors.Is(err, errExecutionReceiptInvalid) {
		t.Fatalf("duplicate artifact = %v, want rejection", err)
	}
}
