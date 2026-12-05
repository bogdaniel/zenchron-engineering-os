package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSpecificationRunWritesOnlyApprovedIntent(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	harness.store.stories.products.items[item.ProductID] = harness.store.graphs.objectives.products.items[item.ProductID]
	objectives := harness.store.graphs.objectives
	objectives.products.stories = harness.store.stories
	product := objectives.products.items[item.ProductID]
	product.RepositoryIDs = []string{testProjectID}
	objectives.products.items[item.ProductID] = product
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	harness.call(http.MethodPost, "/api/v1/stories/"+item.ID+"/entries", `{"kind":"conversation","text":"PRIVATE: our margin is 4%"}`)
	objectiveID := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","description":"Checkout payments.","requirement_ids":["`+confirmed+`"]}`)).Proposals[0].ID
	decodeStory(t, harness.call(http.MethodPost, proposals+"/"+objectiveID+"/approve", `{"expected_revision":1}`))

	path := "/api/v1/objectives/" + objectiveID + "/specification"
	if code := harness.call(http.MethodPost, path, `{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusConflict {
		t.Fatalf("specification with a read-only profile = %d, want 409", code)
	}
	response := harness.call(http.MethodPost, path, `{"agent_id":"`+harness.profile.ID+`","project_id":"`+testProjectID+`"}`)
	var queued struct {
		RunID string `json:"run_id"`
		Path  string `json:"path"`
	}
	if err := json.NewDecoder(response.Body).Decode(&queued); err != nil || response.Code != http.StatusAccepted {
		t.Fatalf("queue specification = %d %v", response.Code, err)
	}
	run, _ := harness.store.get(queued.RunID)
	if queued.Path != "docs/specs/"+objectiveID+".md" || !strings.Contains(run.Prompt, "Ten payment methods") ||
		!strings.Contains(run.Prompt, "Checkout payments.") || strings.Contains(run.Prompt, "PRIVATE") ||
		strings.Contains(run.Prompt, "Cards and PayPal") {
		t.Fatalf("specification prompt must hold only approved intent:\n%s", run.Prompt)
	}
}
