package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// TestObjectiveDecompositionReusesExistingIssues proves a decomposed Task can reuse an existing GitHub issue of the
// product's repository instead of a new backlog item, and that a reused issue fails closed (#627).
func TestObjectiveDecompositionReusesExistingIssues(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	create := func(body string) objective {
		t.Helper()
		var item objective
		response := harness.call(http.MethodPost, "/api/v1/objectives", body)
		if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create objective: HTTP %d %v", response.Code, err)
		}
		return item
	}
	epic := create(`{"title":"Checkout","product_id":"` + productID + `"}`)
	tracked := create(`{"title":"Already tracked","kind":"task","product_id":"` + productID + `"}`)
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+tracked.ID+"/github-issue",
		`{"project_id":"`+testProjectID+`","number":7}`).Code; code != http.StatusOK {
		t.Fatalf("link #7 = %d", code)
	}
	decompose := func(tasks string) decompositionPass {
		t.Helper()
		if code := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition",
			`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusCreated {
			t.Fatalf("request decomposition = %d", code)
		}
		command := harness.claim()
		harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.",
			Result: `{"decomposition":{"tasks":[` + tasks + `]}}`})
		harness.call(http.MethodGet, "/api/v1/objectives", "")
		reloaded, _ := harness.store.graphs.objectives.get(epic.ID)
		return reloaded.Decompositions[len(reloaded.Decompositions)-1]
	}
	refused := map[string]string{ // problem substring: result tasks
		"more than one task": `{"key":"a","title":"A","existing_issue":10},{"key":"b","title":"B","existing_issue":10}`,
		"already tracks":     `{"key":"a","title":"A","existing_issue":7}`,
		// The fake GitHub answers #8 as a pull request, which is not a readable issue.
		"not a readable issue": `{"key":"a","title":"A","existing_issue":8}`,
		"rationale of at most": `{"key":"a","title":"A","rationale":"` + strings.Repeat("x", maxDecompositionRationale+1) + `"}`,
	}
	for name, tasks := range refused {
		if pass := decompose(tasks); pass.Status != "failed" || len(pass.Created) != 0 || len(pass.Problems) != 1 ||
			!strings.Contains(pass.Problems[0], name) {
			t.Fatalf("%s: pass = %#v, want failed with nothing created", name, pass)
		}
	}

	proposed := decompose(`{"key":"urgent","title":"Urgent fix","rationale":"Issue #10 already tracks it.","existing_issue":10},
		{"key":"docs","title":"Docs","rationale":"Users need a guide."}`)
	if code := approveDecompositionTasks(harness, epic.ID, proposed.RunID, 1, "urgent", "docs"); code != http.StatusOK {
		t.Fatalf("approve = %d", code)
	}
	reloaded, _ := harness.store.graphs.objectives.get(epic.ID)
	pass := reloaded.Decompositions[len(reloaded.Decompositions)-1]
	if pass.Status != "approved" || len(pass.Tasks) != 2 || pass.Tasks[0].Rationale != "Issue #10 already tracks it." ||
		pass.Tasks[0].ExistingIssue != 10 || pass.Tasks[1].Rationale != "Users need a guide." {
		t.Fatalf("approved pass = %#v", pass)
	}
	urgent, _ := harness.store.graphs.objectives.get(pass.Tasks[0].ID)
	docs, _ := harness.store.graphs.objectives.get(pass.Tasks[1].ID)
	if urgent.GitHubIssue == nil || urgent.GitHubIssue.Number != 10 || urgent.GitHubIssue.CreatedByZenchron ||
		urgent.GitHubIssue.Repository != "acme/platform" || docs.GitHubIssue != nil {
		t.Fatalf("reused issue link = %#v, docs link = %#v", urgent.GitHubIssue, docs.GitHubIssue)
	}
}
