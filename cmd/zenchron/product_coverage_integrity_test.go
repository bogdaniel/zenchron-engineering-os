package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// approvedDelivery approves one work item that delivers both of a story's requirements and completes it.
func approvedDelivery(t *testing.T, harness *graphHarness) (story, objective) {
	t.Helper()
	item, first, second := proposalStory(t, harness)
	decodeStory(t, harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+second,
		`{"status":"confirmed","expected_revision":1}`))
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	id := decodeStory(t, harness.call(http.MethodPost, proposals,
		`{"title":"Checkout","requirement_ids":["`+first+`","`+second+`"]}`)).Proposals[0].ID
	decodeStory(t, harness.call(http.MethodPost, proposals+"/"+id+"/approve", `{"expected_revision":1}`))
	harness.store.graphs.objectives.products.stories = harness.store.stories
	harness.call(http.MethodPatch, "/api/v1/objectives/"+id, `{"status":"completed"}`)
	return decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+item.ID, "")), mustGet(t, harness, id)
}

func (harness *graphHarness) callAs(access requestAccess, method, path, body string) *httptest.ResponseRecorder {
	request := withRequestAccess(jsonRequest(method, path, strings.NewReader(body)), access)
	response := httptest.NewRecorder()
	harness.server.ServeHTTP(response, request)
	return response
}

func coverageRows(t *testing.T, handler http.Handler, productID string) []requirementCoverage {
	t.Helper()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, jsonRequest(http.MethodGet, "/api/v1/products/"+productID+"/coverage", strings.NewReader("")))
	var rows []requirementCoverage
	if err := json.NewDecoder(response.Body).Decode(&rows); err != nil || response.Code != http.StatusOK {
		t.Fatalf("coverage HTTP %d: %v", response.Code, err)
	}
	return rows
}

// #630: under an enforced policy, a person sees and accepts their own product's work but another product's coverage
// and work items answer exactly as if they did not exist.
func TestCoverageAndAcceptanceDenyAnotherProduct(t *testing.T) {
	harness := newGraphHarness(t)
	item, delivered := approvedDelivery(t, harness)
	stories, objectives := harness.store.stories.products, harness.store.graphs.objectives
	shop := stories.items[item.ProductID]
	shop.AccessRepositories = map[string]string{testProjectID: "github.com/acme/platform"}
	stories.items[shop.ID], objectives.products.items[shop.ID] = shop, shop
	other := product{ID: strings.Repeat("f", 32), Name: "Other", AccessRepositories: map[string]string{strings.Repeat("8", 32): "github.com/acme/secret"},
		CreatedAt: shop.CreatedAt, UpdatedAt: shop.UpdatedAt}
	stories.items[other.ID], objectives.products.items[other.ID] = other, other
	foreign := objective{ID: strings.Repeat("9", 32), Title: "Secret work", Kind: "objective", Status: "completed",
		ProductID: other.ID, Revision: 1, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	objectives.items[foreign.ID] = foreign

	alice := requestAccess{enforced: true, user: "alice", repositories: []string{"github.com/acme/platform"}, policy: &accessFile{}}
	if code := harness.callAs(alice, http.MethodGet, "/api/v1/products/"+other.ID+"/coverage", "").Code; code != http.StatusNotFound {
		t.Fatalf("another product's coverage = %d, want 404", code)
	}
	if code := harness.callAs(alice, http.MethodPost, "/api/v1/objectives/"+foreign.ID+"/accept",
		`{"expected_revision":1,"evidence":"Looked at it","attest":true}`).Code; code != http.StatusNotFound {
		t.Fatalf("accepting another product's work = %d, want 404", code)
	}
	if accepted, _ := objectives.get(foreign.ID); accepted.Acceptance != nil {
		t.Fatalf("a denied acceptance was recorded: %#v", accepted.Acceptance)
	}
	if code := harness.callAs(alice, http.MethodGet, "/api/v1/products/"+shop.ID+"/coverage", "").Code; code != http.StatusOK {
		t.Fatalf("own product's coverage = %d, want 200", code)
	}
	response := harness.callAs(alice, http.MethodPost, "/api/v1/objectives/"+delivered.ID+"/accept",
		`{"expected_revision":`+strconv.Itoa(delivered.Revision)+`,"evidence":"Demoed checkout","attest":true}`)
	if response.Code != http.StatusOK || mustGet(t, harness, delivered.ID).Acceptance.AcceptedBy != "alice" {
		t.Fatalf("accepting own product's work = %d %s", response.Code, response.Body.String())
	}
}

// #630: coverage, change-impact flags and recorded acceptances come back identical after a restart.
func TestCoverageAndAcceptanceSurviveRestart(t *testing.T) {
	harness := newGraphHarness(t)
	dir := t.TempDir()
	objectives, stories := harness.store.graphs.objectives, harness.store.stories
	objectives.path, stories.path = filepath.Join(dir, "objectives.json"), filepath.Join(dir, "stories.json")
	item, delivered := approvedDelivery(t, harness)
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+delivered.ID+"/accept",
		`{"expected_revision":`+strconv.Itoa(delivered.Revision)+`,"evidence":"Demoed checkout","attest":true}`).Code; code != http.StatusOK {
		t.Fatalf("accept = %d", code)
	}
	changed := item.Requirements[0].ID
	decodeStory(t, harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+changed,
		`{"statement":"Ten payment methods including Apple Pay","expected_revision":2}`))
	before := coverageRows(t, harness.server, item.ProductID)
	if impacted := before[0].Impacted || before[1].Impacted; !impacted {
		t.Fatalf("the revised requirement is not flagged before the restart: %#v", before)
	}

	reopenedObjectives, err := openObjectiveStore(objectives.path, objectives.products)
	if err != nil {
		t.Fatalf("reopen objectives: %v", err)
	}
	reopenedStories, err := openStoryStore(stories.path, stories.products)
	if err != nil {
		t.Fatalf("reopen stories: %v", err)
	}
	reopenedStories.objectives = reopenedObjectives
	mux := http.NewServeMux()
	reopenedStories.routes(mux)
	if after := coverageRows(t, mux, item.ProductID); !reflect.DeepEqual(before, after) {
		t.Fatalf("coverage changed across a restart:\nbefore %#v\nafter  %#v", before, after)
	}
	restored, _ := reopenedObjectives.get(delivered.ID)
	if accepted := mustGet(t, harness, delivered.ID).Acceptance; restored.Acceptance == nil ||
		!reflect.DeepEqual(*restored.Acceptance, *accepted) {
		t.Fatalf("acceptance changed across a restart: %#v, want %#v", restored.Acceptance, accepted)
	}
}

// #630: one completed WorkGraph delivering a work item that serves two requirements is one piece of evidence: each
// requirement lists the item once and the acceptance records the graph once.
func TestSharedWorkGraphEvidenceIsCountedOnce(t *testing.T) {
	harness := newGraphHarness(t)
	item, delivered := approvedDelivery(t, harness)
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.plans[delivered.ID] = []objectivePlan{{ObjectiveID: delivered.ID, Revision: 1, Status: planApproved, GraphID: "g1",
		ObjectiveRevision: delivered.ScopeRevision}}
	graphs.graphs["g1"] = &workGraph{ID: "g1", ObjectiveID: delivered.ID, Status: graphCompleted}
	graphs.mu.Unlock()
	response := harness.call(http.MethodPost, "/api/v1/objectives/"+delivered.ID+"/accept",
		`{"expected_revision":`+strconv.Itoa(delivered.Revision)+`,"evidence":"Graph g1 passed"}`)
	accepted := mustGet(t, harness, delivered.ID).Acceptance
	if response.Code != http.StatusOK || accepted.Basis != acceptanceVerified || !reflect.DeepEqual(accepted.GraphIDs, []string{"g1"}) {
		t.Fatalf("accept = %d %s, acceptance %#v", response.Code, response.Body.String(), accepted)
	}
	rows := coverageRows(t, harness.server, item.ProductID)
	if len(rows) != 2 {
		t.Fatalf("coverage rows = %#v, want both requirements", rows)
	}
	for _, row := range rows {
		if len(row.Items) != 1 || row.Items[0].ID != delivered.ID || !row.Delivered ||
			row.Items[0].AcceptanceBasis != acceptanceVerified {
			t.Fatalf("requirement %q coverage = %#v, want the shared item once", row.Statement, row.Items)
		}
	}
}
