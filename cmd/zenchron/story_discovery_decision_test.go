package main

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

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
