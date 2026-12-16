package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// productionHarness is the real authenticated control plane over a file-backed run store, so a request travels the same
// authHandler, route table and worker-token check that a deployed worker's does.
type productionHarness struct {
	*accessHarness
	runsPath string
	store    *agentRunStore
	run      agentRun
}

func newProductionHarness(t *testing.T) *productionHarness {
	t.Helper()
	harness := newOracleHarness(t)
	harness.config.access = &accessPolicy{path: harness.path, auditPath: harness.path + ".audit.jsonl"}
	runsPath := filepath.Join(t.TempDir(), "agent-runs.json")
	agents := newAgentProfileStore()
	store, err := openAgentRunStore(runsPath, harness.registry, agents)
	if err != nil {
		t.Fatal(err)
	}
	harness.server = authHandler(newMuxWithStores(newObjectiveStore(newProductStore()), newWorkflowStore(), agents,
		newProductStore(), harness.registry, store), harness.config)
	// The candidate was produced by Alice's worker and pushed, so any other worker may fetch it.
	run := maximalAgentRun(fmt.Sprintf("%032x", 810))
	now := time.Now().UTC()
	run.Repository, run.BaseBranch, run.BaseCommit, run.CommitSHA, run.CommitTreeSHA = repositoryA, "main",
		strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	run.WorkerID, run.AdmitCommit, run.BranchPushed, run.Attempts = aliceWorkerID, "", true, 1
	run.AttemptLog = []agentRunAttempt{{Attempt: 1, WorkerID: aliceWorkerID, StartedAt: now, FinishedAt: &now,
		Status: "succeeded", TerminationReason: "completed", CommitSHA: run.CommitSHA}}
	store.mu.Lock()
	store.items[run.ID] = run
	err = store.persistLocked()
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return &productionHarness{accessHarness: harness, runsPath: runsPath, store: store, run: run}
}

func (harness *productionHarness) finalizedOracle() frozenOracle {
	harness.t.Helper()
	oracle := decodeOracle(harness.t, harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(nil)), http.StatusCreated)
	return decodeOracle(harness.t, harness.user("carol", http.MethodPost, "/api/v1/oracles/"+oracle.ID+"/finalize", ""), http.StatusOK)
}

func (harness *productionHarness) enroll(workerID string, executor bool) {
	harness.t.Helper()
	body := fmt.Sprintf(`{"owner":"","repositories":[%q],"independent_executor":%t}`, repositoryA, executor)
	if response := harness.user("carol", http.MethodPut, "/api/v1/admin/workers/"+workerID, body); response.Code != http.StatusOK {
		harness.t.Fatalf("enroll = %d %s", response.Code, response.Body.String())
	}
}

func (harness *productionHarness) heartbeatWith(workerID, token string, features ...string) {
	harness.t.Helper()
	encoded, _ := json.Marshal(features)
	body := `{"name":"executor","providers":[{"id":"codex-cli","version":"1","ready":true,"sandboxed_commands":true}],"projects":[` +
		projectJSON(projectA, repositoryA) + `],"features":` + string(encoded) + "}"
	if response := harness.worker(http.MethodPut, "/api/v1/workers/"+workerID+"/heartbeat", token, body); response.Code != http.StatusOK {
		harness.t.Fatalf("heartbeat = %d %s", response.Code, response.Body.String())
	}
}

func (harness *productionHarness) claim(workerID, token string) *httptest.ResponseRecorder {
	return harness.worker(http.MethodPost, "/api/v1/workers/"+workerID+"/executions/claim", token, "{}")
}

func (harness *productionHarness) upload(workerID, token, receiptID string, body workerapi.ExecutionOutput) *httptest.ResponseRecorder {
	encoded, _ := json.Marshal(body)
	return harness.worker(http.MethodPost, fmt.Sprintf("/api/v1/workers/%s/executions/%s/output", workerID, receiptID), token, string(encoded))
}

func (harness *productionHarness) dispatch(oracleID string) *httptest.ResponseRecorder {
	return harness.user("alice", http.MethodPost, "/api/v1/agent-runs/"+harness.run.ID+"/independent-executions",
		fmt.Sprintf(`{"oracle_id":%q}`, oracleID))
}

func guardOutput(second string) []byte {
	return testJSON("run TestGuardRejectsEmptyInput", "pass TestGuardRejectsEmptyInput", "run TestGuardKeepsOrder", second+" TestGuardKeepsOrder", "pass")
}

func guardManifest(second string) workerapi.ExecutionOutput {
	return workerapi.ExecutionOutput{Output: guardOutput(strings.TrimSpace(second)), Manifest: []workerapi.ExecutionTestOutcome{
		{ID: "TestGuardRejectsEmptyInput", Status: "passed"}, {ID: "TestGuardKeepsOrder", Status: map[string]string{"pass": "passed", "fail": "failed"}[second]}}}
}

func TestIndependentExecutionRunsEndToEndThroughTheRealWorkerChannel(t *testing.T) {
	harness := newProductionHarness(t)
	oracle := harness.finalizedOracle()
	var dispatched map[string]string
	response := harness.dispatch(oracle.ID)
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &dispatched) != nil || !validHexID(dispatched["receipt_id"]) {
		t.Fatalf("dispatch = %d %s", response.Code, response.Body.String())
	}
	receiptID := dispatched["receipt_id"]
	if again := harness.dispatch(oracle.ID); again.Code != http.StatusConflict {
		t.Fatalf("dispatching the same oracle twice for one attempt = %d, want 409", again.Code)
	}

	// A worker's heartbeat is a self-declaration. Until an administrator enrolls it as an executor it earns nothing.
	harness.heartbeatWith(sharedWorkerID, sharedToken, workerapi.FeatureIndependentExecution)
	if got := harness.claim(sharedWorkerID, sharedToken); got.Code != http.StatusForbidden {
		t.Fatalf("a self-declared worker claimed an execution: %d %s", got.Code, got.Body.String())
	}
	// The producing worker never executes its own candidate, even when enrolled as an executor.
	harness.enroll(aliceWorkerID, true)
	harness.heartbeatWith(aliceWorkerID, aliceToken, workerapi.FeatureIndependentExecution)
	if got := harness.claim(aliceWorkerID, aliceToken); got.Code != http.StatusNoContent {
		t.Fatalf("the producer was handed its own candidate: %d %s", got.Code, got.Body.String())
	}
	// A worker without access to the repository is refused and cannot upload.
	if got := harness.upload(bobWorkerID, bobToken, receiptID, guardManifest("pass")); got.Code == http.StatusCreated {
		t.Fatalf("a worker outside the repository uploaded: %d", got.Code)
	}

	harness.enroll(sharedWorkerID, true)
	harness.heartbeatWith(sharedWorkerID, sharedToken, workerapi.FeatureIndependentExecution)
	if got := harness.upload(sharedWorkerID, sharedToken, receiptID, guardManifest("pass")); got.Code != http.StatusForbidden {
		t.Fatalf("upload before any claim = %d %s, want 403", got.Code, got.Body.String())
	}
	claimed := harness.claim(sharedWorkerID, sharedToken)
	var command workerapi.ExecutionCommand
	if claimed.Code != http.StatusOK || json.Unmarshal(claimed.Body.Bytes(), &command) != nil {
		t.Fatalf("claim = %d %s", claimed.Code, claimed.Body.String())
	}
	if command.ReceiptID != receiptID || command.Subject.Head != harness.run.CommitSHA || command.Subject.Tree != harness.run.CommitTreeSHA ||
		command.OracleDigest != oracle.Digest || workerapi.OracleDigest(command.Oracle) != oracle.Digest ||
		string(command.Oracle.Content) != oracleSource || command.TimeoutSeconds <= 0 {
		t.Fatalf("the assignment does not carry the frozen oracle and exact candidate: %#v", command)
	}

	lying := guardManifest("fail") // failing raw output, but the worker reports everything passed
	lying.Manifest[1].Status = "passed"
	if got := harness.upload(sharedWorkerID, sharedToken, receiptID, lying); got.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a manifest that disagrees with the raw output = %d %s", got.Code, got.Body.String())
	}
	if got := harness.upload(sharedWorkerID, sharedToken, receiptID, guardManifest("pass")); got.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", got.Code, got.Body.String())
	}
	if got := harness.upload(sharedWorkerID, sharedToken, receiptID, guardManifest("pass")); got.Code != http.StatusConflict {
		t.Fatalf("replayed upload = %d, want 409", got.Code)
	}

	reopened, err := openAgentRunStore(harness.runsPath, harness.registry, newAgentProfileStore())
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	receipt, kept := reopened.independentExecutionReceipts[receiptID]
	if !kept || receipt.Outcome != "passed" || receipt.ExecutorID != sharedWorkerID || receipt.ExecutorClass != executorClassProtectedWorker ||
		receipt.OracleDigest != oracle.Digest || receipt.FindingLineage != oracleLineage || receipt.Discovered != 2 || receipt.Executed != 2 {
		t.Fatalf("receipt not durable or not bound to the frozen oracle and finding: %#v", receipt)
	}
}

func TestIndependentExecutionDispatchRefusals(t *testing.T) {
	harness := newProductionHarness(t)
	oracle := harness.finalizedOracle()
	draft := decodeOracle(t, harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(func(body map[string]any) {
		body["check_id"] = "another-check"
	})), http.StatusCreated)
	unpublished := harness.run
	unpublished.ID, unpublished.BranchPushed = fmt.Sprintf("%032x", 811), false
	harness.store.mu.Lock()
	harness.store.items[unpublished.ID] = unpublished
	harness.store.mu.Unlock()
	cases := []struct {
		name   string
		user   string
		runID  string
		oracle string
		want   int
	}{
		{"an oracle that is only a draft", "alice", harness.run.ID, draft.ID, http.StatusUnprocessableEntity},
		{"an unknown oracle", "alice", harness.run.ID, strings.Repeat("0", 32), http.StatusUnprocessableEntity},
		{"a candidate that was never published", "alice", unpublished.ID, oracle.ID, http.StatusUnprocessableEntity},
		{"a user without access to the repository", "bob", harness.run.ID, oracle.ID, http.StatusNotFound},
	}
	for _, test := range cases {
		response := harness.user(test.user, http.MethodPost, "/api/v1/agent-runs/"+test.runID+"/independent-executions",
			fmt.Sprintf(`{"oracle_id":%q}`, test.oracle))
		if response.Code != test.want {
			t.Errorf("%s: %d %s, want %d", test.name, response.Code, response.Body.String(), test.want)
		}
	}
	if len(harness.store.pendingExecutionExpectations) != 0 {
		t.Fatalf("a refused dispatch froze an expectation: %d", len(harness.store.pendingExecutionExpectations))
	}
}

func TestExecutorEnrollmentIsAnAdministratorDecisionThatSurvivesRotation(t *testing.T) {
	harness := newProductionHarness(t)
	harness.enroll(sharedWorkerID, true)
	list := harness.user("carol", http.MethodGet, "/api/v1/admin/access", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"independent_executor":true`) {
		t.Fatalf("the grant is not visible to administrators: %d %s", list.Code, list.Body.String())
	}
	if got := harness.user("alice", http.MethodPut, "/api/v1/admin/workers/"+sharedWorkerID,
		fmt.Sprintf(`{"owner":"","repositories":[%q],"independent_executor":true}`, repositoryA)); got.Code != http.StatusForbidden {
		t.Fatalf("a non-administrator changed an executor grant: %d", got.Code)
	}
	harness.enroll(sharedWorkerID, false) // a full replacement without the flag withdraws it
	harness.heartbeatWith(sharedWorkerID, sharedToken, workerapi.FeatureIndependentExecution)
	harness.finalizedOracle()
	if got := harness.claim(sharedWorkerID, sharedToken); got.Code != http.StatusForbidden {
		t.Fatalf("a withdrawn grant still claimed an execution: %d", got.Code)
	}
}
