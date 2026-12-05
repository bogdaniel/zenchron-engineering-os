package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDiscoveryAndDecompositionFollowWorkflowsOfTheirOwnPurpose(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	shop := product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	harness.store.stories.products.items[productID] = shop
	objectives := harness.store.graphs.objectives
	objectives.products.items[productID] = shop
	objectives.products.workflows = harness.store.stories.products.workflows
	create := func(name, scope string) workflow {
		var item workflow
		response := harness.call(http.MethodPost, "/api/v1/workflows", `{"name":"`+name+`","description":"Steps","scope":"`+scope+`"}`)
		if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create %s workflow = %d %v", scope, response.Code, err)
		}
		return item
	}
	discoveryFlow, decompositionFlow := create("Interview script", scopeDiscovery), create("Slice by repository", scopeDecomposition)

	item := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Kickoff"}`))
	harness.call(http.MethodPost, "/api/v1/stories/"+item.ID+"/entries", `{"kind":"conversation","text":"Ten payment methods."}`)
	discovery := func(workflowID string) int {
		return harness.call(http.MethodPost, "/api/v1/stories/"+item.ID+"/discovery",
			`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`","workflow_id":"`+workflowID+`"}`).Code
	}
	if code := discovery(decompositionFlow.ID); code != http.StatusBadRequest {
		t.Fatalf("discovery with a decomposition workflow = %d, want 400", code)
	}
	if code := discovery(discoveryFlow.ID); code != http.StatusCreated {
		t.Fatalf("discovery with a discovery workflow = %d", code)
	}
	if prompt := harness.claim().Prompt; !strings.Contains(prompt, "Discovery workflow to follow") || !strings.Contains(prompt, "Interview script") {
		t.Fatalf("discovery prompt lacks the pinned workflow guidance:\n%s", prompt)
	}
	stored := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+item.ID, ""))
	if pass := stored.Discoveries[0]; pass.WorkflowID != discoveryFlow.ID || pass.WorkflowVersion != discoveryFlow.Version {
		t.Fatalf("discovery pass does not pin its workflow: %#v", pass)
	}

	var epic objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&epic); err != nil {
		t.Fatal(err)
	}
	decompose := func(workflowID string) int {
		return harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition",
			`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`","workflow_id":"`+workflowID+`"}`).Code
	}
	if code := decompose(discoveryFlow.ID); code != http.StatusBadRequest {
		t.Fatalf("decomposition with a discovery workflow = %d, want 400", code)
	}
	if code := decompose(decompositionFlow.ID); code != http.StatusCreated {
		t.Fatalf("decomposition with a decomposition workflow = %d", code)
	}
	if prompt := harness.claim().Prompt; !strings.Contains(prompt, "Decomposition workflow to follow") || !strings.Contains(prompt, "Slice by repository") {
		t.Fatalf("decomposition prompt lacks the pinned workflow guidance:\n%s", prompt)
	}
}
