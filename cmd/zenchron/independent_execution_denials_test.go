package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// requireDenials reloads the oracle state file, so the check proves the records survived a restart, and compares every
// record with the expected operation, actor, subject and rule.
func requireDenials(t *testing.T, harness *productionHarness, want ...denialRecord) {
	t.Helper()
	reopened, err := openOracleStore(harness.runsPath + ".oracles")
	if err != nil {
		t.Fatalf("reload oracle store: %v", err)
	}
	if len(reopened.denials) != len(want) {
		t.Fatalf("denial log = %+v, want %d records", reopened.denials, len(want))
	}
	for index, expected := range want {
		denial := reopened.denials[index]
		if denial.Sequence != index+1 || denial.At.IsZero() || denial.Operation != expected.Operation ||
			denial.Actor != expected.Actor || denial.Subject != expected.Subject || denial.Rule != expected.Rule {
			t.Errorf("record %d = %+v, want %+v", index+1, denial, expected)
		}
	}
}

func TestIndependentExecutionClaimRefusalIsDurablyRecorded(t *testing.T) {
	harness := newProductionHarness(t)
	oracle := harness.finalizedOracle()
	if response := harness.dispatch(oracle.ID); response.Code != http.StatusCreated {
		t.Fatalf("dispatch = %d %s", response.Code, response.Body.String())
	}
	harness.heartbeatWith(sharedWorkerID, sharedToken, workerapi.FeatureIndependentExecution)
	if got := harness.claim(sharedWorkerID, sharedToken); got.Code != http.StatusForbidden {
		t.Fatalf("a worker that is not enrolled claimed an execution: %d %s", got.Code, got.Body.String())
	}
	requireDenials(t, harness, denialRecord{Operation: "independent-execution.claim", Actor: sharedWorkerID,
		Subject: sharedWorkerID, Rule: "independent-executor"})
}

func TestIndependentExecutionUploadRefusalsAreDurablyRecorded(t *testing.T) {
	harness := newProductionHarness(t)
	oracle := harness.finalizedOracle()
	response := harness.dispatch(oracle.ID)
	var dispatched map[string]string
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &dispatched) != nil {
		t.Fatalf("dispatch = %d %s", response.Code, response.Body.String())
	}
	receiptID := dispatched["receipt_id"]
	harness.enroll(sharedWorkerID, true)
	harness.enroll(aliceWorkerID, true)
	harness.heartbeatWith(sharedWorkerID, sharedToken, workerapi.FeatureIndependentExecution)
	harness.heartbeatWith(aliceWorkerID, aliceToken, workerapi.FeatureIndependentExecution)
	harness.heartbeatWith(bobWorkerID, bobToken, workerapi.FeatureIndependentExecution)
	if got := harness.claim(sharedWorkerID, sharedToken); got.Code != http.StatusOK {
		t.Fatalf("claim = %d %s", got.Code, got.Body.String())
	}

	// A worker outside the repository is refused by access, not by its assignment.
	if got := harness.upload(bobWorkerID, bobToken, receiptID, guardManifest("pass")); got.Code != http.StatusForbidden {
		t.Fatalf("a worker outside the repository uploaded: %d %s", got.Code, got.Body.String())
	}
	// An eligible producer that does not hold the lease is refused as not the assignee.
	if got := harness.upload(aliceWorkerID, aliceToken, receiptID, guardManifest("pass")); got.Code != http.StatusForbidden {
		t.Fatalf("a worker that is not the assignee uploaded: %d %s", got.Code, got.Body.String())
	}
	requireDenials(t, harness,
		denialRecord{Operation: "independent-execution.upload", Actor: bobWorkerID, Subject: receiptID, Rule: "repository-access"},
		denialRecord{Operation: "independent-execution.upload", Actor: aliceWorkerID, Subject: receiptID, Rule: "assigned-executor"})

	// A validation failure by the assignee is a 422, not a denial.
	lying := guardManifest("fail")
	lying.Manifest[1].Status = "passed"
	if got := harness.upload(sharedWorkerID, sharedToken, receiptID, lying); got.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a manifest that disagrees with the output = %d %s", got.Code, got.Body.String())
	}
	if got := harness.upload(sharedWorkerID, sharedToken, receiptID, guardManifest("pass")); got.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", got.Code, got.Body.String())
	}
	// Someone else replaying the admitted receipt is refused as a receipt that is not theirs.
	if got := harness.upload(aliceWorkerID, aliceToken, receiptID, guardManifest("pass")); got.Code != http.StatusForbidden {
		t.Fatalf("another worker replayed an admitted receipt: %d %s", got.Code, got.Body.String())
	}
	// The assignee's own replay stays a 409 and is not a denial.
	if got := harness.upload(sharedWorkerID, sharedToken, receiptID, guardManifest("pass")); got.Code != http.StatusConflict {
		t.Fatalf("replayed upload = %d %s, want 409", got.Code, got.Body.String())
	}
	requireDenials(t, harness,
		denialRecord{Operation: "independent-execution.upload", Actor: bobWorkerID, Subject: receiptID, Rule: "repository-access"},
		denialRecord{Operation: "independent-execution.upload", Actor: aliceWorkerID, Subject: receiptID, Rule: "assigned-executor"},
		denialRecord{Operation: "independent-execution.upload", Actor: aliceWorkerID, Subject: receiptID, Rule: "receipt-owner"})
}

func TestIndependentExecutionDenialWriteFailureAnswers500(t *testing.T) {
	harness := newProductionHarness(t)
	oracle := harness.finalizedOracle()
	if response := harness.dispatch(oracle.ID); response.Code != http.StatusCreated {
		t.Fatalf("dispatch = %d %s", response.Code, response.Body.String())
	}
	harness.store.oracles.path = filepath.Join(t.TempDir(), "missing", fmt.Sprintf("%032x", 1))
	harness.heartbeatWith(sharedWorkerID, sharedToken, workerapi.FeatureIndependentExecution)
	if got := harness.claim(sharedWorkerID, sharedToken); got.Code != http.StatusInternalServerError {
		t.Fatalf("an unrecordable refusal = %d %s, want 500", got.Code, got.Body.String())
	}
	if len(harness.store.oracles.denials) != 0 {
		t.Fatalf("a refusal that was not stored stayed in the log: %+v", harness.store.oracles.denials)
	}
}

func TestARepeatedRefusalIsOneRecordWithItsRepeatCount(t *testing.T) {
	harness := newProductionHarness(t)
	oracle := harness.finalizedOracle()
	if response := harness.dispatch(oracle.ID); response.Code != http.StatusCreated {
		t.Fatalf("dispatch = %d %s", response.Code, response.Body.String())
	}
	harness.heartbeatWith(sharedWorkerID, sharedToken, workerapi.FeatureIndependentExecution)
	for range 3 {
		if got := harness.claim(sharedWorkerID, sharedToken); got.Code != http.StatusForbidden {
			t.Fatalf("a worker that is not enrolled claimed an execution: %d %s", got.Code, got.Body.String())
		}
	}
	requireDenials(t, harness, denialRecord{Operation: "independent-execution.claim", Actor: sharedWorkerID,
		Subject: sharedWorkerID, Rule: "independent-executor"})
	reopened, err := openOracleStore(harness.runsPath + ".oracles")
	if err != nil {
		t.Fatalf("reload oracle store: %v", err)
	}
	if got := reopened.denials[0]; got.Repeats != 2 || got.LastAt.IsZero() {
		t.Errorf("repeats = %d, last at %v, want 2 repeats with a time", got.Repeats, got.LastAt)
	}
}
