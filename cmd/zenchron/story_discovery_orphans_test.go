package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// A discovery run whose pass was never recorded is cancelled before any worker can claim it; a recorded one is kept.
func TestOrphanDiscoveryRunsAreCancelledAndRecordedOnesKept(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	harness.store.stories.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	created := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Kickoff"}`))
	harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/entries", `{"kind":"conversation","text":"Ten payment methods."}`)
	recorded := decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discovery",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`)).Discoveries[0].RunID
	// Simulate the crash window: a discovery run queued with no pass recorded for it.
	orphan, status, message := harness.store.enqueue(agentRun{AgentID: harness.reviewer.ID, AgentName: "Reviewer",
		ProjectID: testProjectID, Repository: "github.com/acme/platform", WorkerID: testWorkerID,
		Provider: harness.reviewer.Provider, Profile: &harness.reviewer, Prompt: discoveryTask + "Kickoff"})
	if status != 0 {
		t.Fatalf("enqueue orphan: %s", message)
	}
	cancelled := harness.store.stories.cancelOrphanDiscoveries()
	kept, _ := harness.store.get(recorded)
	gone, _ := harness.store.get(orphan.ID)
	if len(cancelled) != 1 || cancelled[0] != orphan.ID || gone.Status != "cancelled" || kept.Status != "queued" {
		t.Fatalf("cancelled %v, orphan %s, recorded %s", cancelled, gone.Status, kept.Status)
	}
}
