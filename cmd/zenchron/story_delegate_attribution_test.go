package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// A delegate starting discovery, proposing work or creating a work item is recorded as "delegate:<name>" only under
// the product's active delivery delegation; without one it is refused, and a person's request is recorded as before.
func TestStoryAndWorkItemCreationRecordTheDelegate(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	const delegate = "Claude Code (agent)"
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	proposal := `{"title":"Payments","requirement_ids":["` + confirmed + `"],"as_delegate":"` + delegate + `"}`
	createItem := `{"title":"Checkout","product_id":"` + item.ProductID + `","as_delegate":"` + delegate + `"}`
	discovery := "/api/v1/stories/" + item.ID + "/discovery?as_delegate=Claude%20Code%20(agent)"
	discover := `{"agent_id":"` + harness.reviewer.ID + `","project_id":"` + testProjectID + `"}`
	for path, body := range map[string]string{proposals: proposal, "/api/v1/objectives": createItem, discovery: discover} {
		if code := harness.call(http.MethodPost, path, body).Code; code != http.StatusForbidden {
			t.Fatalf("POST %s as a delegate without a grant = %d, want 403", path, code)
		}
	}
	linked := harness.store.stories.products.items[item.ProductID]
	linked.DeliveryDelegation = &deliveryDelegation{Delegate: delegate, RepositoryIDs: []string{testProjectID},
		Publish: true, ExpiresAt: time.Now().Add(time.Hour).UTC()}
	harness.store.stories.products.items[item.ProductID] = linked
	harness.store.graphs.objectives.products.items[item.ProductID] = linked

	if by := decodeStory(t, harness.call(http.MethodPost, proposals, proposal)).Proposals[0].ProposedBy; by != "delegate:"+delegate {
		t.Fatalf("delegated proposal recorded as %q", by)
	}
	person := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Couriers","requirement_ids":["`+confirmed+`"]}`))
	if by := person.Proposals[1].ProposedBy; by != "local" {
		t.Fatalf("person's proposal recorded as %q, want local", by)
	}
	edit := proposals + "/" + person.Proposals[1].ID + "?as_delegate=x"
	if code := harness.call(http.MethodPatch, edit, `{"title":"Couriers v2","expected_revision":1}`).Code; code != http.StatusBadRequest {
		t.Fatalf("delegated proposal edit = %d, want 400", code)
	}
	for body, want := range map[string]string{createItem: "delegate:" + delegate, `{"title":"Mine","product_id":"` + item.ProductID + `"}`: ""} {
		var created objective
		response := harness.call(http.MethodPost, "/api/v1/objectives", body)
		if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated ||
			created.CreatedBy != want {
			t.Fatalf("create work item = %d %q, want created_by %q", response.Code, created.CreatedBy, want)
		}
	}
	started := decodeStory(t, harness.call(http.MethodPost, discovery, discover))
	if by := started.Discoveries[len(started.Discoveries)-1].RequestedBy; by != "delegate:"+delegate {
		t.Fatalf("delegated discovery recorded as %q", by)
	}
}
