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

// startDecisionDecomposition creates an Objective with one running decomposition pass and returns the claimed run.
func startDecisionDecomposition(t *testing.T) (*graphHarness, objective, string, workerapi.AgentRunCommand) {
	t.Helper()
	harness := newGraphHarness(t)
	objectives := harness.store.graphs.objectives
	objectives.path = filepath.Join(t.TempDir(), "objectives.json")
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	objectives.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	var epic objective
	if err := json.NewDecoder(response.Body).Decode(&epic); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: HTTP %d %v", response.Code, err)
	}
	request := `{"agent_id":"` + harness.reviewer.ID + `","project_id":"` + testProjectID + `"}`
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition", request).Code; code != http.StatusCreated {
		t.Fatalf("request decomposition = %d", code)
	}
	return harness, epic, request, harness.claim()
}

// decompositionPasses reads the Objective through the list API, which admits ended passes.
func decompositionPasses(t *testing.T, harness *graphHarness, id string) []decompositionPass {
	t.Helper()
	for _, item := range decodeList[objective](t, harness.call(http.MethodGet, "/api/v1/objectives", "")) {
		if item.ID == id {
			return item.Decompositions
		}
	}
	t.Fatalf("objective %s not listed", id)
	return nil
}

func TestDecompositionDecisionRequestIsValidatedBeforeTheObjectiveWaits(t *testing.T) {
	cases := map[string]string{
		"empty question":    `{"question":"  ","options":["A","B"]}`,
		"long question":     `{"question":"` + strings.Repeat("q", 1001) + `","options":["A","B"]}`,
		"one option":        `{"question":"Which?","options":["A"]}`,
		"five options":      `{"question":"Which?","options":["A","B","C","D","E"]}`,
		"empty option":      `{"question":"Which?","options":["A"," "]}`,
		"long option":       `{"question":"Which?","options":["A","` + strings.Repeat("o", 201) + `"]}`,
		"duplicate options": `{"question":"Which?","options":["A","A"]}`,
	}
	for name, request := range cases {
		t.Run(name, func(t *testing.T) {
			harness, epic, _, command := startDecisionDecomposition(t)
			harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
				Result: `{"decision_request":` + request + `}`})
			pass := decompositionPasses(t, harness, epic.ID)[0]
			if pass.Status != "failed" || pass.Decision != nil || len(pass.Problems) == 0 {
				t.Fatalf("pass after a malformed decision request = %#v", pass)
			}
		})
	}
}

func TestDecompositionDecisionAnswerMustMatchAnOpenRequest(t *testing.T) {
	harness, epic, _, command := startDecisionDecomposition(t)
	base := "/api/v1/objectives/" + epic.ID + "/decompositions/"
	if response := harness.call(http.MethodPost, base+"unknown/decision", `{"resolution":"Cards"}`); response.Code != http.StatusNotFound {
		t.Fatalf("unknown run = %d, want 404", response.Code)
	}
	if response := harness.call(http.MethodPost, base+command.ID+"/decision", `{"resolution":"Cards"}`); response.Code != http.StatusNotFound {
		t.Fatalf("a pass that never asked = %d, want 404", response.Code)
	}
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
		Result: `{"decision_request":{"question":"Which payment provider?","options":["Cards","Invoices"]}}`})
	decompositionPasses(t, harness, epic.ID)
	decision := base + command.ID + "/decision"
	if response := harness.call(http.MethodPost, decision, `{"resolution":"Barter"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("an answer outside the options = %d, want 400", response.Code)
	}
	if response := harness.call(http.MethodPost, decision, `{"resolution":"Cards"}`); response.Code != http.StatusCreated {
		t.Fatalf("a valid answer = %d, want 201", response.Code)
	}
	if response := harness.call(http.MethodPost, decision, `{"resolution":"Invoices"}`); response.Code != http.StatusConflict {
		t.Fatalf("a different answer after the decision = %d, want 409", response.Code)
	}
}

// #625: a decomposition run may end with a decision request; the pass waits durably for a person, not a worker.
func TestDecompositionDecisionWaitsDurablyAndResumesWithThePersonsAnswer(t *testing.T) {
	harness, epic, request, command := startDecisionDecomposition(t)
	if !strings.Contains(command.Prompt, `"decision_request"`) {
		t.Fatalf("the decomposition contract does not offer a decision request:\n%s", command.Prompt)
	}
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
		Result: `{"decision_request":{"question":"Which payment provider?","options":["Cards","Invoices"]}}`})
	pass := decompositionPasses(t, harness, epic.ID)[0]
	if pass.Status != decisionWaiting || pass.Decision == nil || pass.Decision.Question != "Which payment provider?" ||
		len(pass.Decision.Options) != 2 {
		t.Fatalf("pass after a decision request = %#v", pass)
	}
	harness.nothingToClaim()
	path := "/api/v1/objectives/" + epic.ID + "/decomposition"
	if response := harness.call(http.MethodPost, path, request); response.Code != http.StatusConflict {
		t.Fatalf("a new pass while one waits = %d, want 409", response.Code)
	}

	objectives := harness.store.graphs.objectives
	reopened, err := openObjectiveStore(objectives.path, objectives.products)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if restored, _ := reopened.get(epic.ID); restored.Decompositions[0].Status != decisionWaiting ||
		restored.Decompositions[0].Decision.Question != "Which payment provider?" {
		t.Fatalf("pass after a restart = %#v", restored.Decompositions[0])
	}

	decision := "/api/v1/objectives/" + epic.ID + "/decompositions/" + pass.RunID + "/decision"
	if response := harness.call(http.MethodPost, decision, `{"resolution":"Cards","as_delegate":"bot"}`); response.Code != http.StatusForbidden {
		t.Fatalf("delegate resolution = %d, want 403", response.Code)
	}
	if response := harness.callFrom("203.0.113.5:4000", http.MethodPost, decision, `{"resolution":"Cards"}`); response.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated remote resolution = %d, want 403", response.Code)
	}
	harness.nothingToClaim()

	response := harness.call(http.MethodPost, decision, `{"resolution":"Cards"}`)
	var resumed objective
	if err := json.NewDecoder(response.Body).Decode(&resumed); err != nil || response.Code != http.StatusCreated ||
		len(resumed.Decompositions) != 2 || resumed.Decompositions[0].Status != decisionDecided ||
		resumed.Decompositions[0].Decision.Answer != "Cards" || resumed.Decompositions[1].Resumes != pass.RunID ||
		resumed.Decompositions[1].Status != "running" {
		t.Fatalf("resolution = %d %v %#v", response.Code, err, resumed.Decompositions)
	}
	retry := harness.call(http.MethodPost, decision, `{"resolution":"Cards"}`)
	var replayed objective
	if err := json.NewDecoder(retry.Body).Decode(&replayed); err != nil || retry.Code != http.StatusOK || len(replayed.Decompositions) != 2 {
		t.Fatalf("a replayed resolution = %d, want 200 without a second pass", retry.Code)
	}
	next := harness.claim()
	if next.ID != resumed.Decompositions[1].RunID || !strings.Contains(next.Prompt, "Question: Which payment provider?") ||
		!strings.Contains(next.Prompt, "Decision by local: Cards") {
		t.Fatalf("the resumed pass lacks the decision:\n%s", next.Prompt)
	}
	// #627: the resumed pass's Tasks still wait for a person's batch approval.
	harness.report(next, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Tasks.",
		Result: `{"decomposition":{"tasks":[{"key":"cards","title":"Card payments"}]}}`})
	if final := decompositionPasses(t, harness, epic.ID)[1]; final.Status != "proposed" || len(final.Created) != 0 {
		t.Fatalf("resumed pass after its result = %#v, want proposed with nothing created", final)
	}
}

// A decision request from the last pass the limit allows fails it: no answer could start the resumed pass.
func TestDecompositionDecisionAtThePassLimitFailsThePass(t *testing.T) {
	harness, epic, _, command := startDecisionDecomposition(t)
	objectives := harness.store.graphs.objectives
	objectives.mu.Lock()
	item := objectives.items[epic.ID]
	earlier := make([]decompositionPass, maxDecompositionPasses-1)
	for index := range earlier {
		earlier[index] = decompositionPass{RunID: fmt.Sprintf("earlier-%d", index), Status: "failed", Problems: []string{"x"}}
	}
	item.Decompositions = append(earlier, item.Decompositions...)
	objectives.items[epic.ID] = item
	objectives.mu.Unlock()
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
		Result: `{"decision_request":{"question":"Which payment provider?","options":["Cards","Invoices"]}}`})
	pass := decompositionPasses(t, harness, epic.ID)[maxDecompositionPasses-1]
	if pass.Status != "failed" || pass.Decision != nil || len(pass.Problems) != 1 || !strings.Contains(pass.Problems[0], "limit") {
		t.Fatalf("last pass after a decision request = %#v", pass)
	}
}

func TestDecompositionDecisionNeedsDispatchRightsAndTheRun(t *testing.T) {
	harness, epic, _, command := startDecisionDecomposition(t)
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
		Result: `{"decision_request":{"question":"Which payment provider?","options":["Cards","Invoices"]}}`})
	decompositionPasses(t, harness, epic.ID)
	path := "/api/v1/objectives/" + epic.ID + "/decompositions/" + command.ID + "/decision"

	// Alice may read the product's repository, but the checkout's worker belongs to someone else.
	objectives := harness.store.graphs.objectives
	item, _ := objectives.get(epic.ID)
	linked := objectives.products.items[item.ProductID]
	linked.AccessRepositories = map[string]string{testProjectID: "github.com/acme/platform"}
	objectives.products.items[item.ProductID] = linked
	local := harness.server
	config := requirePublicationAccess(t, harness.deliveryHarness, "different-user")
	session, err := signSession(authUser{Login: "alice", ExpiresAt: time.Now().Add(time.Hour).Unix()}, config.sessionKey)
	if err != nil {
		t.Fatal(err)
	}
	request := jsonRequest(http.MethodPost, path, strings.NewReader(`{"resolution":"Cards"}`))
	request.RemoteAddr = "203.0.113.10:41000"
	request.AddCookie(&http.Cookie{Name: authSessionCookie, Value: session})
	response := httptest.NewRecorder()
	harness.server.ServeHTTP(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("answer by a reader who may not dispatch = %d %s, want 409", response.Code, response.Body.String())
	}

	harness.server = local
	harness.store.mu.Lock()
	delete(harness.store.items, command.ID)
	harness.store.mu.Unlock()
	if response := harness.call(http.MethodPost, path, `{"resolution":"Cards"}`); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "no longer exists") {
		t.Fatalf("answer after the run is gone = %d %s, want 409", response.Code, response.Body.String())
	}
	if pass := decompositionPasses(t, harness, epic.ID)[0]; pass.Status != decisionWaiting {
		t.Fatalf("a refused answer changed the pass: %#v", pass)
	}
}
