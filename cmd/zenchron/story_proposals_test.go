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

// proposalStory creates a product story with one confirmed and one proposed requirement.
func proposalStory(t *testing.T, harness *graphHarness) (story, string, string) {
	t.Helper()
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	harness.store.stories.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	harness.store.graphs.objectives.products.items[productID] = harness.store.stories.products.items[productID]
	created := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Kickoff"}`))
	entry := decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/entries",
		`{"kind":"conversation","text":"Ten payment methods and courier rates."}`)).Entries[0].ID
	path := "/api/v1/stories/" + created.ID + "/requirements"
	harness.call(http.MethodPost, path, `{"kind":"functional","statement":"Ten payment methods","sources":["`+entry+`"]}`)
	withBoth := decodeStory(t, harness.call(http.MethodPost, path,
		`{"kind":"functional","statement":"Courier rates","sources":["`+entry+`"]}`))
	confirmed, unconfirmed := withBoth.Requirements[0].ID, withBoth.Requirements[1].ID
	decodeStory(t, harness.call(http.MethodPatch, path+"/"+confirmed, `{"status":"confirmed","expected_revision":1}`))
	return withBoth, confirmed, unconfirmed
}

func decodeStory(t *testing.T, response *httptest.ResponseRecorder) story {
	t.Helper()
	var item story
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code >= 300 {
		t.Fatalf("story response HTTP %d: %v", response.Code, err)
	}
	return item
}

func TestStoryProposalApprovalCreatesTraceableObjectiveOnce(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, unconfirmed := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	if response := harness.call(http.MethodPost, proposals,
		`{"title":"Couriers","requirement_ids":["`+unconfirmed+`"]}`); response.Code != http.StatusBadRequest {
		t.Fatalf("proposal for an unconfirmed requirement = %d, want 400", response.Code)
	}
	withProposals := decodeStory(t, harness.call(http.MethodPost, proposals,
		`{"title":"Payments","description":"Checkout payments.","requirement_ids":["`+confirmed+`"]}`))
	secondConfirmed := decodeStory(t, harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+unconfirmed,
		`{"status":"confirmed","expected_revision":1}`)).Requirements[1].ID
	withProposals = decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Couriers","requirement_ids":["`+secondConfirmed+`"]}`))
	first, second := withProposals.Proposals[0], withProposals.Proposals[1]
	merged := decodeStory(t, harness.call(http.MethodPatch, proposals+"/"+second.ID,
		`{"status":"merged","merged_into":"`+first.ID+`","expected_revision":1}`))
	if merged.Proposals[1].Status != proposalMerged || merged.Proposals[1].MergedInto != first.ID ||
		len(merged.Proposals[0].RequirementIDs) != 2 || merged.Proposals[0].Revision != 2 {
		t.Fatalf("merge must move requirements into its target: %#v", merged.Proposals)
	}
	if response := harness.call(http.MethodPost, proposals+"/"+first.ID+"/approve", `{"expected_revision":1}`); response.Code != http.StatusConflict {
		t.Fatalf("approval of a superseded revision = %d, want 409", response.Code)
	}
	approved := decodeStory(t, harness.call(http.MethodPost, proposals+"/"+first.ID+"/approve", `{"expected_revision":2}`))
	if approved.Proposals[0].Status != proposalApproved || approved.Proposals[0].ObjectiveID != first.ID {
		t.Fatalf("approved proposal = %#v", approved.Proposals[0])
	}
	work, exists := harness.store.graphs.objectives.get(first.ID)
	if !exists || work.Kind != kindObjective || work.ProductID != item.ProductID || len(work.RequirementRefs) != 2 ||
		work.RequirementRefs[0] != (requirementRef{StoryID: item.ID, RequirementID: confirmed, Revision: 2}) {
		t.Fatalf("created objective = %#v (exists %v)", work, exists)
	}
	if response := harness.call(http.MethodPost, proposals+"/"+first.ID+"/approve", `{"expected_revision":3}`); response.Code != http.StatusConflict {
		t.Fatalf("second approval = %d, want 409", response.Code)
	}
}

func TestStoryDiscoverySuggestsObjectivesOnlyForConfirmedRequirements(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, unconfirmed := proposalStory(t, harness)
	if response := harness.call(http.MethodPost, "/api/v1/stories/"+item.ID+"/discovery",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`); response.Code != http.StatusCreated {
		t.Fatalf("request discovery = %d", response.Code)
	}
	command := harness.claim()
	if !strings.Contains(command.Prompt, "Requirement id "+confirmed+" (confirmed)") {
		t.Fatalf("discovery context lacks requirement ids:\n%s", command.Prompt)
	}
	result := `{"discovery":{"objectives":[
		{"title":"Payments","rationale":"One outcome","kind":"objective","requirements":["` + confirmed + `"]},
		{"title":"Couriers","kind":"objective","requirements":["` + unconfirmed + `"]}]}}`
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.", Result: result})
	admitted := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+item.ID, ""))
	if len(admitted.Proposals) != 1 || admitted.Proposals[0].Title != "Payments" ||
		!strings.HasPrefix(admitted.Proposals[0].ProposedBy, "agent:") || len(admitted.Discoveries[0].Problems) != 1 {
		t.Fatalf("admitted proposals = %#v, problems %v", admitted.Proposals, admitted.Discoveries[0].Problems)
	}
}
