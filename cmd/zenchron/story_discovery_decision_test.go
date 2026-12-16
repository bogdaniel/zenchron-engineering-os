package main

import (
	"fmt"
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
	if pass.Status != decisionWaiting || pass.Decision == nil || pass.Decision.Question != "Which shipping region?" ||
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
	if restored.Discoveries[0].Status != decisionWaiting || restored.Discoveries[0].Decision.Question != "Which shipping region?" {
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
	if response.Code != http.StatusCreated || len(resumed.Discoveries) != 2 || resumed.Discoveries[0].Status != decisionDecided ||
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

func seedStoryEntriesTo(t *testing.T, stories *storyStore, storyID string, target int) {
	t.Helper()
	stories.mu.Lock()
	defer stories.mu.Unlock()
	item := stories.items[storyID]
	now := time.Now().UTC()
	for len(item.Entries) < target {
		id, err := newStoryID()
		if err != nil {
			t.Fatal(err)
		}
		item.Entries = append(item.Entries, storyEntry{
			ID: id, Kind: "conversation", Author: "local", CreatedAt: now,
			Text: fmt.Sprintf("entry %d", len(item.Entries)+1),
		})
	}
	stories.items[storyID] = item
	if err := stories.persistLocked(); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryDecisionRespectsStoryEntryCapacityAndRecoversLegacySnapshots(t *testing.T) {
	t.Run("999 entries accepts answer, replays idempotently, and reopens cleanly", func(t *testing.T) {
		harness, created, command := startDecisionStory(t)
		stories := harness.store.stories
		harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
			Result: `{"decision_request":{"question":"Which shipping region?","options":["EU only","Worldwide"]}}`})
		waiting := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))
		seedStoryEntriesTo(t, stories, created.ID, maxStoryEntries-1)
		if _, err := openStoryStore(stories.path, stories.products); err != nil {
			t.Fatalf("openStoryStore at 999 entries: %v", err)
		}

		decisionURL := "/api/v1/stories/" + created.ID + "/discoveries/" + waiting.Discoveries[0].RunID + "/decision"
		resp := harness.call(http.MethodPost, decisionURL, `{"resolution":"EU only"}`)
		if resp.Code != http.StatusCreated {
			t.Fatalf("answer at 999 entries = HTTP %d (%s), want 201", resp.Code, resp.Body.String())
		}
		resumed := decodeStory(t, resp)
		if len(resumed.Entries) != maxStoryEntries || len(resumed.Discoveries) != 2 || resumed.Discoveries[0].Status != decisionDecided {
			t.Fatalf("story after answer at 999 = %d entries, %d discoveries", len(resumed.Entries), len(resumed.Discoveries))
		}
		// Replay after hitting 1,000 entries must still return 200 without adding another entry or pass.
		replay := harness.call(http.MethodPost, decisionURL, `{"resolution":"EU only"}`)
		if replay.Code != http.StatusOK {
			t.Fatalf("replay at 1000 entries = HTTP %d (%s), want 200", replay.Code, replay.Body.String())
		}
		if replayed := decodeStory(t, replay); len(replayed.Entries) != maxStoryEntries || len(replayed.Discoveries) != 2 {
			t.Fatalf("replay mutated story: %d entries, %d discoveries", len(replayed.Entries), len(replayed.Discoveries))
		}
		reopened, err := openStoryStore(stories.path, stories.products)
		if err != nil {
			t.Fatalf("reopen after 999->1000 decision: %v", err)
		}
		if got := reopened.items[created.ID]; len(got.Entries) != maxStoryEntries || !strings.Contains(got.Entries[maxStoryEntries-1].Text, "EU only") {
			t.Fatalf("reopened story entries = %d, last = %q", len(got.Entries), got.Entries[len(got.Entries)-1].Text)
		}
		_ = harness.claim()
	})

	t.Run("1000 entries rejects answer before mutating pass or queuing resumed run", func(t *testing.T) {
		harness, created, command := startDecisionStory(t)
		stories := harness.store.stories
		harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
			Result: `{"decision_request":{"question":"Which shipping region?","options":["EU only","Worldwide"]}}`})
		waiting := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))
		seedStoryEntriesTo(t, stories, created.ID, maxStoryEntries)
		if _, err := openStoryStore(stories.path, stories.products); err != nil {
			t.Fatalf("openStoryStore at 1000 entries: %v", err)
		}

		decisionURL := "/api/v1/stories/" + created.ID + "/discoveries/" + waiting.Discoveries[0].RunID + "/decision"
		resp := harness.call(http.MethodPost, decisionURL, `{"resolution":"EU only"}`)
		if resp.Code != http.StatusConflict {
			t.Fatalf("answer at 1000 entries = HTTP %d (%s), want 409", resp.Code, resp.Body.String())
		}
		harness.nothingToClaim()
		after := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))
		if len(after.Entries) != maxStoryEntries || len(after.Discoveries) != 1 || after.Discoveries[0].Status != decisionWaiting {
			t.Fatalf("story mutated on rejected 1000-entry decision: %d entries, discoveries=%#v", len(after.Entries), after.Discoveries)
		}
		if _, err := openStoryStore(stories.path, stories.products); err != nil {
			t.Fatalf("reopen after rejected 1000-entry decision: %v", err)
		}
	})

	t.Run("recovers legacy 1001-entry snapshot while still rejecting invalid overflows", func(t *testing.T) {
		harness, created, command := startDecisionStory(t)
		stories := harness.store.stories
		sibling := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+created.ProductID+"/stories", `{"title":"Sibling"}`))
		harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Need a choice.",
			Result: `{"decision_request":{"question":"Which shipping region?","options":["EU only","Worldwide"]}}`})
		waiting := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))
		seedStoryEntriesTo(t, stories, created.ID, maxStoryEntries)

		// Simulate an existing pre-fix 1,001-entry snapshot on disk.
		decisionEntryID, err := newStoryID()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		stories.mu.Lock()
		legacy := stories.items[created.ID]
		pass := legacy.Discoveries[0]
		pass.Status = decisionDecided
		pass.Decision = pass.Decision.answered("EU only", "local", now)
		legacy.Discoveries[0] = pass
		legacy.Entries = append(legacy.Entries, storyEntry{
			ID: decisionEntryID, Kind: "decision", Author: "local", CreatedAt: now,
			Text: "Discovery question: Which shipping region?\nDecision: EU only",
		})
		stories.items[created.ID] = legacy
		if err := stories.persistLocked(); err != nil {
			stories.mu.Unlock()
			t.Fatal(err)
		}
		stories.mu.Unlock()

		reopened, err := openStoryStore(stories.path, stories.products)
		if err != nil {
			t.Fatalf("openStoryStore(legacy 1001-entry snapshot) error = %v", err)
		}
		recovered := reopened.items[created.ID]
		if len(recovered.Entries) != maxStoryEntries+1 {
			t.Fatalf("recovered entries = %d, want %d", len(recovered.Entries), maxStoryEntries+1)
		}
		if recovered.Entries[0].Text != "entry 1" || recovered.Entries[maxStoryEntries-1].Text != "entry 1000" {
			t.Fatalf("earlier conversations lost: first=%q, 1000th=%q", recovered.Entries[0].Text, recovered.Entries[maxStoryEntries-1].Text)
		}
		if recovered.Entries[maxStoryEntries].ID != decisionEntryID || !strings.Contains(recovered.Entries[maxStoryEntries].Text, "EU only") {
			t.Fatalf("decision entry lost: %#v", recovered.Entries[maxStoryEntries])
		}
		if _, ok := reopened.items[sibling.ID]; !ok {
			t.Fatal("sibling story missing after recovery")
		}

		// Replay of the recovered decided pass still succeeds, while new appends are refused at capacity.
		decisionURL := "/api/v1/stories/" + created.ID + "/discoveries/" + waiting.Discoveries[0].RunID + "/decision"
		if replay := harness.call(http.MethodPost, decisionURL, `{"resolution":"EU only"}`); replay.Code != http.StatusOK {
			t.Fatalf("replay on recovered 1001-entry story = HTTP %d (%s), want 200", replay.Code, replay.Body.String())
		}
		if appendResp := harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/entries",
			`{"kind":"conversation","text":"too many"}`); appendResp.Code != http.StatusConflict {
			t.Fatalf("append on recovered 1001-entry story = HTTP %d, want 409", appendResp.Code)
		}

		// A corrupted snapshot with 1,001 conversation entries (not a discovery decision overflow) must still fail.
		extraID, err := newStoryID()
		if err != nil {
			t.Fatal(err)
		}
		stories.mu.Lock()
		corrupt := stories.items[created.ID]
		corrupt.Entries[maxStoryEntries] = storyEntry{
			ID: extraID, Kind: "conversation", Author: "local", CreatedAt: now, Text: "extra conversation",
		}
		stories.items[created.ID] = corrupt
		if err := stories.persistLocked(); err != nil {
			stories.mu.Unlock()
			t.Fatal(err)
		}
		stories.mu.Unlock()
		if _, err := openStoryStore(stories.path, stories.products); err == nil {
			t.Fatal("openStoryStore accepted 1001 conversation entries without discovery decision overflow")
		}
	})
}
