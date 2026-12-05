package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestAcceptanceCheckIsAdvisoryAndFollowsAnAcceptanceWorkflow(t *testing.T) {
	harness := newGraphHarness(t)
	objectives := harness.store.graphs.objectives
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	objectives.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	objectives.products.workflows = harness.store.stories.products.workflows
	var flow workflow
	created := harness.call(http.MethodPost, "/api/v1/workflows", `{"name":"Demo checklist","description":"Check","scope":"acceptance"}`)
	if err := json.NewDecoder(created.Body).Decode(&flow); err != nil {
		t.Fatal(err)
	}
	var item objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Payments","description":"Cards must work.","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/objectives/" + item.ID + "/acceptance-check"
	if code := harness.call(http.MethodPost, path, `{"agent_id":"`+harness.profile.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusConflict {
		t.Fatalf("check with a code-writing profile = %d, want 409", code)
	}
	if code := harness.call(http.MethodPost, path, `{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`","workflow_id":"`+flow.ID+`"}`).Code; code != http.StatusCreated {
		t.Fatalf("request check = %d", code)
	}
	command := harness.claim()
	if !strings.Contains(command.Prompt, "Demo checklist") || !strings.Contains(command.Prompt, "Cards must work.") ||
		!strings.Contains(command.Prompt, `"acceptance_check"`) {
		t.Fatalf("check prompt lacks workflow, specification or contract:\n%s", command.Prompt)
	}
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.",
		Result: `{"acceptance_check":{"criteria":[{"criterion":"Cards must work","met":false,"evidence":"No card form found"}]}}`})
	decodeList[objective](t, harness.call(http.MethodGet, "/api/v1/objectives", ""))
	checked, _ := objectives.get(item.ID)
	check := checked.AcceptanceChecks[0]
	if check.Status != "admitted" || len(check.Verdicts) != 1 || check.Verdicts[0].Met || check.WorkflowID != flow.ID ||
		checked.Acceptance != nil {
		t.Fatalf("acceptance check = %#v, acceptance %#v", check, checked.Acceptance)
	}
}
