package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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
		RequiredTests: []string{"TestOne", "TestTwo"}}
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

// assign leases the pending expectation to the worker, as a claim does.
func (fixture dispatchFixture) assign(t *testing.T, store *agentRunStore, workerID string) {
	t.Helper()
	store.mu.Lock()
	defer store.mu.Unlock()
	pending := store.pendingExecutionExpectations[fixture.pending.ReceiptID]
	until := time.Now().Add(time.Hour).UTC()
	pending.AssignedTo, pending.AssignedUntil = workerID, &until
	store.pendingExecutionExpectations[fixture.pending.ReceiptID] = pending
	if err := store.persistIndependentExecutionReceiptsLocked(); err != nil {
		t.Fatal(err)
	}
}

// grantedAccess is an enforced policy in which an administrator enrolled the given workers as independent executors.
func grantedAccess(workerIDs ...string) requestAccess {
	policy := &accessFile{}
	for _, id := range workerIDs {
		policy.Workers = append(policy.Workers, workerGrant{ID: id, IndependentExecutor: true})
	}
	return requestAccess{enforced: true, policy: policy, repositories: []string{"github.com/acme/platform"}}
}

func (fixture dispatchFixture) upload(t *testing.T, store *agentRunStore, body any) *httptest.ResponseRecorder {
	t.Helper()
	return fixture.uploadAs(t, store, body, grantedAccess(fixture.workerID))
}

func (fixture dispatchFixture) uploadAs(t *testing.T, store *agentRunStore, body any, access requestAccess) *httptest.ResponseRecorder {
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
	mux.ServeHTTP(recorder, withRequestAccess(request, access))
	return recorder
}

// testJSON builds go test -json lines for one package.
func testJSON(events ...string) []byte {
	lines := make([]string, len(events))
	for index, event := range events {
		action, test, _ := strings.Cut(event, " ")
		if test == "" {
			lines[index] = fmt.Sprintf(`{"Action":%q,"Package":"example.com/m/guard"}`, action)
		} else {
			lines[index] = fmt.Sprintf(`{"Action":%q,"Package":"example.com/m/guard","Test":%q}`, action, test)
		}
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func passingOutput() []byte {
	return testJSON("run TestOne", "pass TestOne", "run TestTwo", "pass TestTwo", "pass")
}

func goodUpload() workerapi.ExecutionOutput {
	return workerapi.ExecutionOutput{Output: passingOutput(),
		Manifest: []workerapi.ExecutionTestOutcome{{ID: "TestOne", Status: "passed"}, {ID: "TestTwo", Status: "passed"}}}
}

func TestWorkerExecutionOutputAdmitsOnceAndSurvivesRestart(t *testing.T) {
	fixture := newDispatchFixture(t)
	if err := fixture.store.dispatchIndependentExecution(fixture.pending); err != nil {
		t.Fatal(err)
	}
	fixture.assign(t, fixture.store, fixture.workerID)
	reopened, err := openAgentRunStore(fixture.path, fixture.store.registry, newAgentProfileStore())
	if err != nil {
		t.Fatalf("restart with a pending expectation: %v", err)
	}
	got := reopened.pendingExecutionExpectations[fixture.pending.ReceiptID]
	if got.OracleDigest != fixture.pending.OracleDigest || got.AssignedTo != fixture.workerID || got.AssignedUntil == nil {
		t.Fatalf("pending expectation or its assignment lost across restart: %#v", got)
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

func TestWorkerExecutionOutputDerivesTheOutcomeFromTheRawOutputNotTheWorkersManifest(t *testing.T) {
	fixture := newDispatchFixture(t)
	if err := fixture.store.dispatchIndependentExecution(fixture.pending); err != nil {
		t.Fatal(err)
	}
	fixture.assign(t, fixture.store, fixture.workerID)
	failing := workerapi.ExecutionOutput{Output: testJSON("run TestOne", "pass TestOne", "run TestTwo", "fail TestTwo", "fail"),
		Manifest: []workerapi.ExecutionTestOutcome{{ID: "TestTwo", Status: "failed"}, {ID: "TestOne", Status: "passed"}}}
	if got := fixture.upload(t, fixture.store, failing); got.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", got.Code, got.Body.String())
	}
	receipt := fixture.store.independentExecutionReceipts[fixture.pending.ReceiptID]
	if receipt.Outcome != "failed" || receipt.Failed != 1 || receipt.Executed != 2 {
		t.Fatalf("a failing oracle must be a failed receipt: %#v", receipt)
	}
}

func notTestedUpload(reason string) workerapi.ExecutionOutput {
	return workerapi.ExecutionOutput{Output: workerapi.NotTestedOutput("receipt-1", []string{"TestOne", "TestTwo"}),
		Manifest:        []workerapi.ExecutionTestOutcome{{ID: "TestOne", Status: "skipped"}, {ID: "TestTwo", Status: "skipped"}},
		NotTestedReason: reason}
}

// A worker's reason for running nothing is a label from a closed set, kept on the not_tested receipt across a restart. It
// is refused on a run the host derives as executed, or when it is not one of the known labels.
func TestWorkerExecutionOutputKeepsAClosedNotTestedReasonOnlyWhereNothingRan(t *testing.T) {
	executed := goodUpload()
	executed.NotTestedReason = workerapi.NotTestedTimeout
	for name, test := range map[string]struct {
		body any
		want int
	}{
		"a known reason on a run that ran nothing": {notTestedUpload(workerapi.NotTestedOutputOverflow), http.StatusCreated},
		"no reason on a run that ran nothing":      {notTestedUpload(""), http.StatusCreated},
		"a free-text reason":                       {notTestedUpload("the worker was tired"), http.StatusUnprocessableEntity},
		"a known reason on an executed run":        {executed, http.StatusUnprocessableEntity},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newDispatchFixture(t)
			if err := fixture.store.dispatchIndependentExecution(fixture.pending); err != nil {
				t.Fatal(err)
			}
			fixture.assign(t, fixture.store, fixture.workerID)
			if got := fixture.upload(t, fixture.store, test.body); got.Code != test.want {
				t.Fatalf("upload = %d %s, want %d", got.Code, got.Body.String(), test.want)
			}
			if test.want != http.StatusCreated {
				if _, admitted := fixture.store.independentExecutionReceipts[fixture.pending.ReceiptID]; admitted {
					t.Fatal("a refused upload admitted a receipt")
				}
				return
			}
			receipt := fixture.store.independentExecutionReceipts[fixture.pending.ReceiptID]
			reason := test.body.(workerapi.ExecutionOutput).NotTestedReason
			if receipt.Outcome != "not_tested" || receipt.NotTestedReason != reason || receipt.Executed != 0 {
				t.Fatalf("receipt = %#v, want not_tested with reason %q", receipt, reason)
			}
			again, err := openAgentRunStore(fixture.path, fixture.store.registry, newAgentProfileStore())
			if err != nil {
				t.Fatalf("restart: %v", err)
			}
			if got := again.independentExecutionReceipts[fixture.pending.ReceiptID].NotTestedReason; got != reason {
				t.Fatalf("reason after restart = %q, want %q", got, reason)
			}
		})
	}
}

func TestWorkerExecutionOutputRefusalsLeaveTheExpectationPending(t *testing.T) {
	passed := []workerapi.ExecutionTestOutcome{{ID: "TestOne", Status: "passed"}, {ID: "TestTwo", Status: "passed"}}
	cases := []struct {
		name     string
		body     any
		worker   []string
		granted  bool
		assignee string // empty: the uploading worker; otherwise another worker holds the lease
		want     int
	}{
		{"missing required test", workerapi.ExecutionOutput{Output: passingOutput(), Manifest: passed[:1]}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusUnprocessableEntity},
		{"repeated test", workerapi.ExecutionOutput{Output: passingOutput(), Manifest: append(passed[:1:1], passed[0])}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusUnprocessableEntity},
		{"extra test", workerapi.ExecutionOutput{Output: passingOutput(), Manifest: append(slices.Clone(passed), workerapi.ExecutionTestOutcome{ID: "TestThree", Status: "passed"})}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusUnprocessableEntity},
		{"unknown status", workerapi.ExecutionOutput{Output: passingOutput(), Manifest: []workerapi.ExecutionTestOutcome{passed[0], {ID: "TestTwo", Status: "maybe"}}}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusUnprocessableEntity},
		{"a manifest that says passed over failing output", workerapi.ExecutionOutput{Output: testJSON("run TestOne", "pass TestOne", "run TestTwo", "fail TestTwo", "fail"), Manifest: passed}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusUnprocessableEntity},
		{"output that is not go test json", workerapi.ExecutionOutput{Output: []byte("PASS\nok example.com/m 0.1s\n"), Manifest: passed}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusUnprocessableEntity},
		{"a passing package that skipped the oracle tests", workerapi.ExecutionOutput{Output: testJSON("pass"), Manifest: passed}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusUnprocessableEntity},
		{"empty output", workerapi.ExecutionOutput{Manifest: passed}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusUnprocessableEntity},
		{"worker never advertised the capability", goodUpload(), nil, true, "", http.StatusForbidden},
		{"worker advertised but no administrator enrolled it", goodUpload(), []string{workerapi.FeatureIndependentExecution}, false, "", http.StatusForbidden},
		{"another worker holds the assignment", goodUpload(), []string{workerapi.FeatureIndependentExecution}, true, strings.Repeat("9", 32), http.StatusForbidden},
		{"caller names its own class", map[string]any{"output": []byte("x"), "manifest": passed, "executor_class": "protected_worker"}, []string{workerapi.FeatureIndependentExecution}, true, "", http.StatusBadRequest},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fixture := newDispatchFixture(t)
			fixture.registerWorker(test.worker...)
			if err := fixture.store.dispatchIndependentExecution(fixture.pending); err != nil {
				t.Fatal(err)
			}
			holder := fixture.workerID
			if test.assignee != "" {
				holder = test.assignee
			}
			fixture.assign(t, fixture.store, holder)
			access := requestAccess{enforced: true, policy: &accessFile{}, repositories: []string{"github.com/acme/platform"}}
			if test.granted {
				access = grantedAccess(fixture.workerID)
			}
			if got := fixture.uploadAs(t, fixture.store, test.body, access); got.Code != test.want {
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

func TestUnassignedExpectationRefusesAnUpload(t *testing.T) {
	fixture := newDispatchFixture(t)
	if err := fixture.store.dispatchIndependentExecution(fixture.pending); err != nil {
		t.Fatal(err)
	}
	if got := fixture.upload(t, fixture.store, goodUpload()); got.Code != http.StatusForbidden {
		t.Fatalf("upload to an unclaimed expectation = %d, want 403", got.Code)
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
	again := fixture.pending
	again.ReceiptID = strings.Repeat("7", 32)
	if err := fixture.store.dispatchIndependentExecution(again); !errors.Is(err, errExecutionAlreadyDispatched) {
		t.Fatalf("the same oracle dispatched twice for one run attempt = %v, want refused", err)
	}
}
