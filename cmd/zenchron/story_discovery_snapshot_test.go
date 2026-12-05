package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func decodeStory(t *testing.T, response *httptest.ResponseRecorder) story {
	t.Helper()
	var item story
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code >= 300 {
		t.Fatalf("story response HTTP %d: %v", response.Code, err)
	}
	return item
}

func TestStoryDiscoveryUsesThePinnedSnapshot(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	harness.store.stories.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	created := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Kickoff"}`))
	entries := "/api/v1/stories/" + created.ID + "/entries"
	pinned := decodeStory(t, harness.call(http.MethodPost, entries, `{"kind":"conversation","text":"Ten payment methods."}`)).Entries[0].ID
	if response := harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discovery",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`); response.Code != http.StatusCreated {
		t.Fatalf("request discovery = %d", response.Code)
	}
	late := decodeStory(t, harness.call(http.MethodPost, entries, `{"kind":"conversation","text":"Also crypto payments."}`)).Entries[1].ID

	command := harness.claim()
	if !strings.Contains(command.Prompt, pinned) || strings.Contains(command.Prompt, late) {
		t.Fatalf("discovery context is not the pinned snapshot:\n%s", command.Prompt)
	}
	result := `{"discovery":{"requirements":[
		{"statement":"Ten payment methods","kind":"functional","sources":["` + pinned + `"]},
		{"statement":"Crypto payments","kind":"functional","sources":["` + late + `"]}]}}`
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.", Result: result})
	admitted := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))
	if len(admitted.Requirements) != 1 || admitted.Requirements[0].Sources[0] != pinned || len(admitted.Discoveries[0].Problems) != 1 {
		t.Fatalf("a requirement citing an entry the run never saw was admitted: %#v %v", admitted.Requirements, admitted.Discoveries[0].Problems)
	}
}

// A story larger than one run's context is cut between whole entries; a citation of an entry that was cut off is
// refused because the agent never received it.
func TestStoryDiscoveryOnlyAcceptsCitationsOfEntriesTheRunReceived(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	harness.store.stories.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	created := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Long kickoff"}`))
	entries := "/api/v1/stories/" + created.ID + "/entries"
	var ids []string
	for index := 0; index < 12; index++ {
		body, _ := json.Marshal(map[string]string{"kind": "conversation", "text": strings.Repeat("x", maxStoryEntry)})
		ids = append(ids, decodeStory(t, harness.call(http.MethodPost, entries, string(body))).Entries[index].ID)
	}
	if response := harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discovery",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`); response.Code != http.StatusCreated {
		t.Fatalf("request discovery = %d", response.Code)
	}
	first, last := ids[0], ids[len(ids)-1]
	command := harness.claim()
	if !strings.Contains(command.Prompt, first) || strings.Contains(command.Prompt, last) ||
		!strings.Contains(command.Prompt, "later entries omitted") {
		t.Fatalf("context was not cut between whole entries with a marker (len %d)", len(command.Prompt))
	}
	result := `{"discovery":{"requirements":[
		{"statement":"Seen","kind":"functional","sources":["` + first + `"]},
		{"statement":"Never seen","kind":"functional","sources":["` + last + `"]}]}}`
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.", Result: result})
	admitted := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))
	if len(admitted.Requirements) != 1 || admitted.Requirements[0].Sources[0] != first {
		t.Fatalf("a citation of an entry cut from the context was admitted: %#v", admitted.Requirements)
	}
}
