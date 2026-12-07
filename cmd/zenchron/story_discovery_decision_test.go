package main

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// startDecisionStory creates a story with one running discovery pass and returns the claimed run command.
func startDecisionStory(t *testing.T) (*graphHarness, story, workerapi.AgentRunCommand) {
	t.Helper()
	harness := newGraphHarness(t)
	stories := harness.store.stories
	stories.path = filepath.Join(t.TempDir(), "stories.json")
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	stories.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	created := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Kickoff"}`))
	request := `{"agent_id":"` + harness.reviewer.ID + `","project_id":"` + testProjectID + `"}`
	decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discovery", request))
	return harness, created, harness.claim()
}

func TestDiscoveryDecisionRequestIsValidatedBeforeTheStoryWaits(t *testing.T) {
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
			harness, created, command := startDecisionStory(t)
			harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
				Result: `{"decision_request":` + request + `}`})
			pass := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, "")).Discoveries[0]
			if pass.Status != "failed" || pass.Decision != nil || len(pass.Problems) == 0 {
				t.Fatalf("pass after a malformed decision request = %#v", pass)
			}
		})
	}
}

func TestDiscoveryDecisionAnswerMustMatchAnOpenRequest(t *testing.T) {
	harness, created, command := startDecisionStory(t)
	base := "/api/v1/stories/" + created.ID + "/discoveries/"
	if response := harness.call(http.MethodPost, base+"unknown/decision", `{"resolution":"EU only"}`); response.Code != http.StatusNotFound {
		t.Fatalf("unknown run = %d, want 404", response.Code)
	}
	if response := harness.call(http.MethodPost, base+command.ID+"/decision", `{"resolution":"EU only"}`); response.Code != http.StatusNotFound {
		t.Fatalf("a pass that never asked = %d, want 404", response.Code)
	}
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
		Result: `{"decision_request":{"question":"Which shipping region?","options":["EU only","Worldwide"]}}`})
	decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))
	decision := base + command.ID + "/decision"
	if response := harness.call(http.MethodPost, decision, `{"resolution":"Mars"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("an answer outside the options = %d, want 400", response.Code)
	}
	if response := harness.call(http.MethodPost, decision, `{"resolution":"EU only"}`); response.Code != http.StatusCreated {
		t.Fatalf("a valid answer = %d, want 201", response.Code)
	}
	if response := harness.call(http.MethodPost, decision, `{"resolution":"Worldwide"}`); response.Code != http.StatusConflict {
		t.Fatalf("a different answer after the decision = %d, want 409", response.Code)
	}
}

// #625: a discovery run may end with a decision request; the pass waits durably for a person, not a worker.
func TestDiscoveryDecisionWaitsDurablyAndResumesWithThePersonsAnswer(t *testing.T) {
	harness := newGraphHarness(t)
	stories := harness.store.stories
	stories.path = filepath.Join(t.TempDir(), "stories.json")
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	stories.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	created := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Kickoff"}`))
	decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/entries",
		`{"kind":"conversation","text":"Ship worldwide or only in the EU, we are unsure."}`))
	request := `{"agent_id":"` + harness.reviewer.ID + `","project_id":"` + testProjectID + `"}`
	decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discovery", request))

	command := harness.claim()
	if !strings.Contains(command.Prompt, `"decision_request"`) {
		t.Fatalf("the discovery contract does not offer a decision request:\n%s", command.Prompt)
	}
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
		Result: `{"decision_request":{"question":"Which shipping region?","options":["EU only","Worldwide"]}}`})
	waiting := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))
	pass := waiting.Discoveries[0]
	if pass.Status != discoveryWaiting || pass.Decision == nil || pass.Decision.Question != "Which shipping region?" ||
		len(pass.Decision.Options) != 2 {
		t.Fatalf("pass after a decision request = %#v", pass)
	}
	harness.nothingToClaim()
	if response := harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discovery", request); response.Code != http.StatusConflict {
		t.Fatalf("a new pass while one waits = %d, want 409", response.Code)
	}

	reopened, err := openStoryStore(stories.path, stories.products)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	reopened.runs = stories.runs
	reopened.mu.Lock()
	restored := reopened.admittedLocked(reopened.items[created.ID])
	reopened.mu.Unlock()
	if restored.Discoveries[0].Status != discoveryWaiting || restored.Discoveries[0].Decision.Question != "Which shipping region?" {
		t.Fatalf("pass after a restart = %#v", restored.Discoveries[0])
	}

	decision := "/api/v1/stories/" + created.ID + "/discoveries/" + pass.RunID + "/decision"
	if response := harness.call(http.MethodPost, decision, `{"resolution":"EU only","as_delegate":"bot"}`); response.Code != http.StatusForbidden {
		t.Fatalf("delegate resolution = %d, want 403", response.Code)
	}
	if response := harness.callFrom("203.0.113.5:4000", http.MethodPost, decision, `{"resolution":"EU only"}`); response.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated remote resolution = %d, want 403", response.Code)
	}
	harness.nothingToClaim()

	response := harness.call(http.MethodPost, decision, `{"resolution":"EU only"}`)
	resumed := decodeStory(t, response)
	if response.Code != http.StatusCreated || len(resumed.Discoveries) != 2 || resumed.Discoveries[0].Status != discoveryDecided ||
		resumed.Discoveries[0].Decision.Answer != "EU only" || resumed.Discoveries[1].Resumes != pass.RunID ||
		resumed.Discoveries[1].Status != "running" {
		t.Fatalf("resolution = %d %#v", response.Code, resumed.Discoveries)
	}
	if retry := harness.call(http.MethodPost, decision, `{"resolution":"EU only"}`); retry.Code != http.StatusOK || len(decodeStory(t, retry).Discoveries) != 2 {
		t.Fatalf("a replayed resolution = %d, want 200 without a second pass", retry.Code)
	}
	next := harness.claim()
	if next.ID != resumed.Discoveries[1].RunID || !strings.Contains(next.Prompt, "Question: Which shipping region?") ||
		!strings.Contains(next.Prompt, "Decision by local: EU only") {
		t.Fatalf("the resumed pass lacks the decision:\n%s", next.Prompt)
	}
}
