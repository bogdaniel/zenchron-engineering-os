package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

type dispatchFixture struct {
	expectationFixture
	pending  pendingExecutionExpectation
	workerID string
}

func newDispatchFixture(t *testing.T) dispatchFixture {
	t.Helper()
	base := newExpectationFixture(t)
	fixture := dispatchFixture{expectationFixture: base, workerID: base.executor.ID}
	fixture.pending = pendingExecutionExpectation{ReceiptID: base.expectation.ReceiptID, RunID: base.expectation.RunID,
		Attempt: 1, Subject: base.expectation.Subject, CheckID: base.expectation.CheckID,
		FindingLineage: base.expectation.FindingLineage, OracleDigest: base.expectation.OracleDigest,
		ExecutorClass: executorClassProtectedWorker, PolicyID: "policy-1", EnvironmentID: "env-1",
		RequiredTests: []string{"Test/one", "Test/two"}}
	fixture.registerWorker(workerapi.FeatureIndependentExecution)
	return fixture
}

func (fixture dispatchFixture) registerWorker(features ...string) {
	fixture.store.registry.mu.Lock()
	defer fixture.store.registry.mu.Unlock()
	if fixture.store.registry.workers == nil {
		fixture.store.registry.workers = map[string]workerRecord{}
	}
	fixture.store.registry.workers[fixture.workerID] = workerRecord{ID: fixture.workerID, LastSeen: time.Now(), Features: features}
}

func (fixture dispatchFixture) upload(t *testing.T, store *agentRunStore, body any) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/workers/{id}/executions/{receiptID}/output", store.executionOutput)
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/workers/%s/executions/%s/output",
		fixture.workerID, fixture.pending.ReceiptID), bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	return recorder
}

func goodUpload() workerapi.ExecutionOutput {
	return workerapi.ExecutionOutput{Output: []byte("raw protected process output"),
		Manifest: []workerapi.ExecutionTestOutcome{{ID: "Test/one", Status: "passed"}, {ID: "Test/two", Status: "passed"}}}
}

func TestWorkerExecutionOutputAdmitsOnceAndSurvivesRestart(t *testing.T) {
	fixture := newDispatchFixture(t)
	if err := fixture.store.dispatchIndependentExecution(fixture.pending); err != nil {
		t.Fatal(err)
	}
	reopened, err := openAgentRunStore(fixture.path, fixture.store.registry, newAgentProfileStore())
	if err != nil {
		t.Fatalf("restart with a pending expectation: %v", err)
	}
	if got := reopened.pendingExecutionExpectations[fixture.pending.ReceiptID]; got.OracleDigest != fixture.pending.OracleDigest {
		t.Fatalf("pending expectation lost across restart: %#v", got)
	}
	first := fixture.upload(t, reopened, goodUpload())
	if first.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", first.Code, first.Body.String())
	}
	receipt := reopened.independentExecutionReceipts[fixture.pending.ReceiptID]
	if receipt.Outcome != "passed" || receipt.ExecutorID != fixture.workerID || receipt.ExecutorClass != executorClassProtectedWorker ||
		receipt.Discovered != 2 || receipt.Executed != 2 {
		t.Fatalf("receipt did not come from the frozen expectation and captured output: %#v", receipt)
	}
	if second := fixture.upload(t, reopened, goodUpload()); second.Code != http.StatusConflict {
		t.Fatalf("duplicate upload = %d, want 409", second.Code)
	}
	again, err := openAgentRunStore(fixture.path, fixture.store.registry, newAgentProfileStore())
	if err != nil {
		t.Fatalf("restart after admission: %v", err)
	}
	if _, kept := again.independentExecutionReceipts[fixture.pending.ReceiptID]; !kept ||
		len(again.pendingExecutionExpectations) != 0 {
		t.Fatalf("admission was not durable and atomic: receipts=%d pending=%d", len(again.independentExecutionReceipts),
			len(again.pendingExecutionExpectations))
	}
}

func TestWorkerExecutionOutputRefusalsLeaveTheExpectationPending(t *testing.T) {
	cases := []struct {
		name   string
		body   any
		worker []string
		want   int
	}{
		{"missing required test", workerapi.ExecutionOutput{Output: []byte("x"),
			Manifest: []workerapi.ExecutionTestOutcome{{ID: "Test/one", Status: "passed"}}}, []string{workerapi.FeatureIndependentExecution}, http.StatusUnprocessableEntity},
		{"repeated test", workerapi.ExecutionOutput{Output: []byte("x"), Manifest: []workerapi.ExecutionTestOutcome{
			{ID: "Test/one", Status: "passed"}, {ID: "Test/one", Status: "passed"}}},
			[]string{workerapi.FeatureIndependentExecution}, http.StatusUnprocessableEntity},
		{"extra test", workerapi.ExecutionOutput{Output: []byte("x"), Manifest: []workerapi.ExecutionTestOutcome{
			{ID: "Test/one", Status: "passed"}, {ID: "Test/two", Status: "passed"}, {ID: "Test/three", Status: "passed"}}},
			[]string{workerapi.FeatureIndependentExecution}, http.StatusUnprocessableEntity},
		{"unknown status", workerapi.ExecutionOutput{Output: []byte("x"), Manifest: []workerapi.ExecutionTestOutcome{
			{ID: "Test/one", Status: "passed"}, {ID: "Test/two", Status: "maybe"}}}, []string{workerapi.FeatureIndependentExecution}, http.StatusUnprocessableEntity},
		{"empty output", workerapi.ExecutionOutput{Manifest: goodUpload().Manifest}, []string{workerapi.FeatureIndependentExecution}, http.StatusUnprocessableEntity},
		{"worker never advertised the capability", goodUpload(), nil, http.StatusForbidden},
		{"caller names its own class", map[string]any{"output": []byte("x"), "manifest": goodUpload().Manifest,
			"executor_class": "protected_worker"}, []string{workerapi.FeatureIndependentExecution}, http.StatusBadRequest},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fixture := newDispatchFixture(t)
			fixture.registerWorker(test.worker...)
			if err := fixture.store.dispatchIndependentExecution(fixture.pending); err != nil {
				t.Fatal(err)
			}
			if got := fixture.upload(t, fixture.store, test.body); got.Code != test.want {
				t.Fatalf("status = %d %s, want %d", got.Code, got.Body.String(), test.want)
			}
			if _, admitted := fixture.store.independentExecutionReceipts[fixture.pending.ReceiptID]; admitted ||
				len(fixture.store.pendingExecutionExpectations) != 1 || len(fixture.store.capturedExecutionArtifacts) != 0 ||
				len(fixture.store.frozenExecutionExpectations) != 0 {
				t.Fatalf("a refused upload changed durable state")
			}
		})
	}
}

func TestDispatchAwaitsAnUnfinalizedOracleAndRefusesAReusedReceiptID(t *testing.T) {
	fixture := newDispatchFixture(t)
	awaiting := fixture.pending
	awaiting.OracleDigest = ""
	if err := fixture.store.dispatchIndependentExecution(awaiting); !errors.Is(err, errExecutionOracleAwaiting) {
		t.Fatalf("dispatch without an oracle = %v, want awaiting", err)
	}
	if len(fixture.store.pendingExecutionExpectations) != 0 {
		t.Fatal("an awaiting obligation created an expectation")
	}
	if err := fixture.store.dispatchIndependentExecution(fixture.pending); err != nil {
		t.Fatal(err)
	}
	changed := fixture.pending
	changed.OracleDigest = fixture.pending.OracleDigest[:63] + "0"
	if slices.Equal([]byte(changed.OracleDigest), []byte(fixture.pending.OracleDigest)) {
		t.Fatal("test bug: oracle not changed")
	}
	if err := fixture.store.dispatchIndependentExecution(changed); !errors.Is(err, errExecutionReceiptInvalid) {
		t.Fatalf("a changed oracle under the same receipt ID = %v, want refused", err)
	}
	if got := fixture.store.pendingExecutionExpectations[fixture.pending.ReceiptID]; got.OracleDigest != fixture.pending.OracleDigest {
		t.Fatal("an outstanding expectation was silently mutated")
	}
}
