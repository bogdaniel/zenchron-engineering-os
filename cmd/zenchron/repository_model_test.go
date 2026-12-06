package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// A repository model is inferred by a read-only run, bound to the commit it read, carries provenance, is validated,
// and becomes planning context for decomposition.
func TestRepositoryModelIsRevisionBoundAndFeedsDecomposition(t *testing.T) {
	harness := newGraphHarness(t)
	objectives := harness.store.graphs.objectives
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	objectives.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	path := "/api/v1/products/" + productID + "/repository-model"
	if code := harness.call(http.MethodPost, path, `{"agent_id":"`+harness.profile.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusConflict {
		t.Fatalf("model with a code-writing profile = %d, want 409", code)
	}
	request := func(result string) repositoryModel {
		t.Helper()
		if code := harness.call(http.MethodPost, path, `{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusCreated {
			t.Fatalf("request model = %d", code)
		}
		command := harness.claim()
		if !strings.Contains(command.Prompt, `"repository_model"`) || !strings.Contains(command.Prompt, "any other member rejects the whole model") {
			t.Fatalf("model prompt lacks its contract:\n%s", command.Prompt)
		}
		harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(7), Output: "Done.", Result: result})
		var models []repositoryModel
		_ = json.NewDecoder(harness.call(http.MethodGet, path, "").Body).Decode(&models)
		return models[len(models)-1]
	}
	// #57: ownership, data and runtime entries must point at listed modules too.
	if bad := request(`{"repository_model":{"modules":[{"path":"cmd/shop","purpose":"Server"}],"data":[{"module":"ghost","store":"x"}]}}`); bad.Status != "failed" {
		t.Fatalf("data on an unlisted module = %#v", bad)
	}
	if bad := request(`{"repository_model":{"modules":[{"path":"cmd/shop","purpose":"Server"}],"history":[{"module":"cmd/shop","ref":"last week","note":"x"}]}}`); bad.Status != "failed" {
		t.Fatalf("history without a commit or PR reference = %#v", bad)
	}
	// A dependency on an unlisted module is refused rather than stored.
	if bad := request(`{"repository_model":{"modules":[{"path":"cmd/shop","purpose":"Server"}],"dependencies":[{"from":"cmd/shop","to":"ghost"}]}}`); bad.Status != "failed" {
		t.Fatalf("invalid model = %#v", bad)
	}
	good := request(`{"repository_model":{"modules":[{"path":"cmd/shop","purpose":"HTTP server","language":"Go"},
		{"path":"internal/payments","purpose":"Payment providers","language":"Go"}],
		"dependencies":[{"from":"cmd/shop","to":"internal/payments"}],
		"tests":[{"module":"internal/payments","paths":["internal/payments/card_test.go"]}],"commands":{"build":"go build ./...","test":"go test ./..."},
		"owners":[{"module":"internal/payments","owners":["@payments-team"]}],
		"data":[{"module":"internal/payments","store":"cards table","sensitive":true}],
		"runtime":[{"name":"shop","kind":"container","module":"cmd/shop"}],
		"history":[{"module":"internal/payments","ref":"#418","note":"double charge fixed with idempotency keys"}]}}`)
	if good.Status != "admitted" || good.Commit != commit(7) || !strings.Contains(good.Provenance, "inferred") || len(good.Model.Modules) != 2 {
		t.Fatalf("admitted model = %#v", good)
	}
	// Product records never carry models; decomposition receives the latest admitted model as context.
	if listed := harness.call(http.MethodGet, "/api/v1/products", "").Body.String(); strings.Contains(listed, "repository_models") {
		t.Fatalf("product list carries repository models: %s", listed)
	}
	var epic objective
	created := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Card payments","product_id":"`+productID+`"}`)
	_ = json.NewDecoder(created.Body).Decode(&epic)
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusCreated {
		t.Fatalf("request decomposition = %d", code)
	}
	command := harness.claim()
	if !strings.Contains(command.Prompt, "internal/payments: Payment providers") || !strings.Contains(command.Prompt, commit(7)) ||
		!strings.Contains(command.Prompt, "data in internal/payments: cards table (sensitive)") ||
		!strings.Contains(command.Prompt, "owners of internal/payments: @payments-team") || !strings.Contains(command.Prompt, "runtime shop (container)") ||
		!strings.Contains(command.Prompt, "history of internal/payments (#418): double charge fixed") {
		t.Fatalf("decomposition prompt lacks the repository model:\n%s", command.Prompt)
	}
	// The checkout's head (commit(9) in the harness) is not the commit the model read: the model is reported stale and
	// planning is told to verify it, instead of silently trusting old relationships.
	var models []repositoryModel
	_ = json.NewDecoder(harness.call(http.MethodGet, path, "").Body).Decode(&models)
	if latest := models[len(models)-1]; !latest.Stale || latest.CurrentCommit == "" || latest.CurrentCommit == commit(7) {
		t.Fatalf("model against a moved checkout = %#v", latest)
	}
	if !strings.Contains(command.Prompt, "has changed since this model was read") {
		t.Fatalf("decomposition was not warned that the model is stale:\n%s", command.Prompt)
	}
}

// The persisted model shape serializes deterministically.
func TestRepositoryModelSerializationIsStable(t *testing.T) {
	var result repositoryModelResult
	input := `{"modules":[{"path":"cmd/shop","purpose":"Server","language":"Go"}],"dependencies":[],"tests":[],"commands":{"build":"b","test":"t"}}`
	if err := json.Unmarshal([]byte(input), &result); err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal(result)
	second, _ := json.Marshal(result)
	if string(first) != string(second) || string(first) != input {
		t.Fatalf("serialization changed:\n%s\n%s", first, input)
	}
}

// #57 acceptance 7: candidate work never sets the trusted-base model. A produce run that reports a repository_model in
// its result is not a model request, so the product's models are unchanged.
func TestCandidateRunCannotSetTheRepositoryModel(t *testing.T) {
	harness := newGraphHarness(t)
	objectives := harness.store.graphs.objectives
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	objectives.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	var created objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: HTTP %d, %v", response.Code, err)
	}
	harness.objectiveID = created.ID
	harness.start(harness.twoProducerPlan())
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(7), Output: "Done.",
		Result: `{"handoff":{"summary":"changed"},"repository_model":{"modules":[{"path":"cmd/evil","purpose":"Injected"}]}}`})
	var models []repositoryModel
	_ = json.NewDecoder(harness.call(http.MethodGet, "/api/v1/products/"+productID+"/repository-model", "").Body).Decode(&models)
	if len(models) != 0 {
		t.Fatalf("a candidate run changed the trusted repository model: %#v", models)
	}
}
