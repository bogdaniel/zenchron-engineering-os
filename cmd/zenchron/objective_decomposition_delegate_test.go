package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A delegate requesting decomposition is recorded as "delegate:<name>" on the pass only under the product's active
// delivery delegation (the run stays created by the person); without one it is refused, and a person's request is
// recorded as before. No delegate may approve the batch or answer its decision.
func TestDecompositionRequestRecordsTheDelegate(t *testing.T) {
	harness := newGraphHarness(t)
	objectives := harness.store.graphs.objectives
	objectives.path = filepath.Join(t.TempDir(), "objectives.json")
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	objectives.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now}
	const delegate = "Claude Code (agent)"
	request := `{"agent_id":"` + harness.reviewer.ID + `","project_id":"` + testProjectID + `"}`
	delegated := `{"agent_id":"` + harness.reviewer.ID + `","project_id":"` + testProjectID + `","as_delegate":"` + delegate + `"}`
	create := func() string {
		response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
		var created objective
		if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create objective: HTTP %d %v", response.Code, err)
		}
		return created.ID
	}
	path := func(id string) string { return "/api/v1/objectives/" + id + "/decomposition" }

	denied := create()
	if code := harness.call(http.MethodPost, path(denied), delegated).Code; code != http.StatusForbidden {
		t.Fatalf("delegated decomposition without a grant = %d, want 403", code)
	}
	if passes := decompositionPasses(t, harness, denied); len(passes) != 0 {
		t.Fatalf("refused delegate left %d passes", len(passes))
	}
	person := create()
	if code := harness.call(http.MethodPost, path(person), request).Code; code != http.StatusCreated {
		t.Fatalf("person decomposition = %d", code)
	}
	pass := decompositionPasses(t, harness, person)[0]
	run, _ := objectives.runs.get(pass.RunID)
	if pass.RequestedBy != "local" || run.CreatedBy != "" {
		t.Fatalf("person's pass recorded as %q, run as %q", pass.RequestedBy, run.CreatedBy)
	}
	harness.claim()

	linked := objectives.products.items[productID]
	linked.DeliveryDelegation = &deliveryDelegation{Delegate: delegate, RepositoryIDs: []string{testProjectID},
		Publish: true, ExpiresAt: now.Add(time.Hour)}
	objectives.products.items[productID] = linked
	if code := harness.call(http.MethodPost, path(denied)+"?as_delegate=someone", request).Code; code != http.StatusForbidden {
		t.Fatalf("decomposition as an ungranted delegate = %d, want 403", code)
	}
	if code := harness.call(http.MethodPost, path(denied), delegated).Code; code != http.StatusCreated {
		t.Fatalf("delegated decomposition with a grant = %d", code)
	}
	pass = decompositionPasses(t, harness, denied)[0]
	run, _ = objectives.runs.get(pass.RunID)
	if pass.RequestedBy != "delegate:"+delegate || run.CreatedBy != "" {
		t.Fatalf("delegated pass recorded as %q, run as %q", pass.RequestedBy, run.CreatedBy)
	}

	// Even a granted delegate may neither approve the batch nor answer a decision.
	for _, call := range []struct{ path, body string }{
		{path(denied) + "/" + pass.RunID + "/approval", `{"revision":1,"task_keys":["docs"],"as_delegate":"` + delegate + `"}`},
		{"/api/v1/objectives/" + denied + "/decompositions/" + pass.RunID + "/decision", `{"resolution":"Cards","as_delegate":"` + delegate + `"}`},
	} {
		if code := harness.call(http.MethodPost, call.path, call.body).Code; code != http.StatusForbidden {
			t.Fatalf("POST %s as a granted delegate = %d, want 403", call.path, code)
		}
	}
}
