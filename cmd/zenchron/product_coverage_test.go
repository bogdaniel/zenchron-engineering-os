package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestRequirementCoverageAcceptanceAndChangeImpact(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	withProposal := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`))
	objectiveID := withProposal.Proposals[0].ID
	decodeStory(t, harness.call(http.MethodPost, proposals+"/"+objectiveID+"/approve", `{"expected_revision":1}`))
	coverage := func() requirementCoverage {
		t.Helper()
		var rows []requirementCoverage
		response := harness.call(http.MethodGet, "/api/v1/products/"+item.ProductID+"/coverage", "")
		if err := json.NewDecoder(response.Body).Decode(&rows); err != nil || len(rows) != 1 {
			t.Fatalf("coverage HTTP %d rows %#v: %v", response.Code, rows, err)
		}
		return rows[0]
	}
	if row := coverage(); !row.Covered || row.Delivered || row.Impacted || len(row.Items) != 1 {
		t.Fatalf("approved but unaccepted coverage = %#v", row)
	}
	call := func(method, path, body string) (int, objective) {
		t.Helper()
		response := harness.call(method, path, body)
		var updated objective
		_ = json.NewDecoder(response.Body).Decode(&updated)
		return response.Code, updated
	}
	_, child := call(http.MethodPost, "/api/v1/objectives", `{"title":"Card form","kind":"task","product_id":"`+item.ProductID+`","parent_id":"`+objectiveID+`"}`)
	accept := "/api/v1/objectives/" + objectiveID + "/accept"
	if code, _ := call(http.MethodPost, accept, `{"expected_revision":1,"evidence":"Checked"}`); code != http.StatusConflict {
		t.Fatalf("accepting an incomplete objective = %d, want 409", code)
	}
	// A parent cannot be completed over an open child (#624), and reopening the child reopens the completed parent.
	if code, _ := call(http.MethodPatch, "/api/v1/objectives/"+objectiveID, `{"status":"completed"}`); code != http.StatusConflict {
		t.Fatalf("completing a parent with an open child = %d, want 409", code)
	}
	call(http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"status":"completed"}`)
	_, done := call(http.MethodPatch, "/api/v1/objectives/"+objectiveID, `{"status":"completed"}`)
	call(http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"status":"in_progress"}`)
	if code, _ := call(http.MethodPost, accept, `{"expected_revision":`+strconv.Itoa(done.Revision)+`,"evidence":"Checked"}`); code != http.StatusConflict {
		t.Fatalf("accepting with an open child = %d, want 409", code)
	}
	call(http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"status":"completed"}`)
	if _, done = call(http.MethodPatch, "/api/v1/objectives/"+objectiveID, `{"status":"completed"}`); done.Status != "completed" {
		t.Fatalf("re-completing the parent = %#v", done)
	}
	if code, _ := call(http.MethodPost, accept, `{"expected_revision":1,"evidence":"Checked"}`); code != http.StatusConflict {
		t.Fatalf("stale acceptance = %d, want 409", code)
	}
	if code, _ := call(http.MethodPost, accept, `{"expected_revision":`+strconv.Itoa(done.Revision)+`}`); code != http.StatusBadRequest {
		t.Fatalf("acceptance without evidence = %d, want 400", code)
	}
	// No WorkGraph delivered this scope, so acceptance needs an explicit attestation of the manual evidence.
	if code, _ := call(http.MethodPost, accept, `{"expected_revision":`+strconv.Itoa(done.Revision)+`,"evidence":"Demoed checkout"}`); code != http.StatusConflict {
		t.Fatalf("acceptance without WorkGraph evidence or attestation = %d, want 409", code)
	}
	code, accepted := call(http.MethodPost, accept, `{"expected_revision":`+strconv.Itoa(done.Revision)+`,"evidence":"Demoed checkout to the client","attest":true}`)
	if code != http.StatusOK || accepted.Acceptance == nil || accepted.Acceptance.Evidence != "Demoed checkout to the client" ||
		accepted.Acceptance.Revision != accepted.Revision || accepted.Acceptance.Basis != acceptanceAttested {
		t.Fatalf("accept = %d %#v", code, accepted)
	}
	if row := coverage(); !row.Delivered || row.Impacted {
		t.Fatalf("accepted coverage = %#v", row)
	}

	// The client changes the requirement: the delivered work is flagged, not silently invalidated.
	decodeStory(t, harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed,
		`{"statement":"Ten payment methods including Apple Pay","expected_revision":2}`))
	if row := coverage(); !row.Impacted || !row.Items[0].Stale || row.Delivered {
		t.Fatalf("work accepted for an older requirement revision must not count as delivered: %#v", row)
	}

	// A new child changes the accepted scope, so the parent's acceptance is cleared.
	call(http.MethodPost, "/api/v1/objectives", `{"title":"Wallets","kind":"task","product_id":"`+item.ProductID+`","parent_id":"`+objectiveID+`"}`)
	if current, _ := harness.store.graphs.objectives.get(objectiveID); current.Acceptance != nil {
		t.Fatalf("a new child kept the parent's acceptance: %#v", current.Acceptance)
	}
	code, again := call(http.MethodPost, "/api/v1/objectives/"+child.ID+"/accept",
		`{"expected_revision":`+strconv.Itoa(mustGet(t, harness, child.ID).Revision)+`,"evidence":"Card form tested","attest":true}`)
	if code != http.StatusOK || again.Acceptance == nil {
		t.Fatalf("accept child = %d", code)
	}
	if _, edited := call(http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"description":"Scope grew"}`); edited.Acceptance != nil {
		t.Fatalf("a scope edit kept the acceptance: %#v", edited.Acceptance)
	}
	if _, reopened := call(http.MethodPatch, "/api/v1/objectives/"+objectiveID, `{"status":"in_progress"}`); reopened.Acceptance != nil {
		t.Fatalf("reopening kept the acceptance: %#v", reopened.Acceptance)
	}
}

func mustGet(t *testing.T, harness *graphHarness, id string) objective {
	t.Helper()
	item, exists := harness.store.graphs.objectives.get(id)
	if !exists {
		t.Fatalf("work item %s is missing", id)
	}
	return item
}

// Only a completed WorkGraph planned against the item's current scope is delivery evidence; a graph from before a
// scope change is not, and acceptance waits while a delivered requirement has a newer revision.
func TestAcceptanceEvidenceFollowsTheCurrentScope(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	objectiveID := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`)).Proposals[0].ID
	decodeStory(t, harness.call(http.MethodPost, proposals+"/"+objectiveID+"/approve", `{"expected_revision":1}`))
	objectives := harness.store.graphs.objectives
	// As newPersistentMux wires it: product records reach their stories.
	objectives.products.stories = harness.store.stories
	graphs := harness.store.graphs
	current := mustGet(t, harness, objectiveID)
	graphs.mu.Lock()
	graphs.plans[objectiveID] = []objectivePlan{{ObjectiveID: objectiveID, Revision: 1, Status: planApproved, GraphID: "g1",
		ObjectiveRevision: current.Revision}}
	graphs.graphs["g1"] = &workGraph{ID: "g1", ObjectiveID: objectiveID, Status: graphCompleted}
	graphs.mu.Unlock()
	if ids := objectives.completedGraphsOf(objectiveID); len(ids) != 1 {
		t.Fatalf("a graph planned against the current scope = %v, want it counted", ids)
	}
	// An archived graph counts from its index entry alone (#744).
	graphs.mu.Lock()
	graphs.archived = map[string]archivedGraph{"g1": graphs.graphs["g1"].summary()}
	delete(graphs.graphs, "g1")
	graphs.mu.Unlock()
	if ids := objectives.completedGraphsOf(objectiveID); len(ids) != 1 {
		t.Fatalf("an archived graph planned against the current scope = %v, want it counted", ids)
	}
	harness.call(http.MethodPatch, "/api/v1/objectives/"+objectiveID, `{"description":"Also refunds."}`)
	if ids := objectives.completedGraphsOf(objectiveID); len(ids) != 0 {
		t.Fatalf("a graph planned before a scope change still counts as delivery evidence: %v", ids)
	}
	done := mustGet(t, harness, objectiveID)
	harness.call(http.MethodPatch, "/api/v1/objectives/"+objectiveID, `{"status":"completed","expected_revision":`+strconv.Itoa(done.Revision)+`}`)
	decodeStory(t, harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed,
		`{"statement":"Ten payment methods including Apple Pay","expected_revision":2}`))
	done = mustGet(t, harness, objectiveID)
	// Acceptance is a person's decision: an unauthenticated remote client is refused outright.
	if code := harness.callFrom("203.0.113.7:41000", http.MethodPost, "/api/v1/objectives/"+objectiveID+"/accept",
		`{"expected_revision":`+strconv.Itoa(done.Revision)+`,"evidence":"Demoed","attest":true}`).Code; code != http.StatusForbidden {
		t.Fatalf("remote unauthenticated acceptance = %d, want 403", code)
	}
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+objectiveID+"/accept",
		`{"expected_revision":`+strconv.Itoa(done.Revision)+`,"evidence":"Demoed","attest":true}`).Code; code != http.StatusConflict {
		t.Fatalf("accepting while a delivered requirement changed = %d, want 409", code)
	}
}

// #630: a client's change request names the requirements it affects, shows as open on their coverage, and only a
// person decides it, once. The decision does not revise anything by itself: the requirement is revised through its
// own revision record, which is what flags dependent work as impacted.
func TestChangeRequestIsRecordedDecidedOnceAndShownOnCoverage(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	entries := "/api/v1/stories/" + item.ID + "/entries"
	coverage := func() requirementCoverage {
		t.Helper()
		var rows []requirementCoverage
		_ = json.NewDecoder(harness.call(http.MethodGet, "/api/v1/products/"+item.ProductID+"/coverage", "").Body).Decode(&rows)
		if len(rows) != 1 {
			t.Fatalf("coverage rows = %#v", rows)
		}
		return rows[0]
	}
	for name, body := range map[string]string{
		"no requirement":      `{"kind":"change_request","text":"Add Apple Pay."}`,
		"unknown requirement": `{"kind":"change_request","text":"Add Apple Pay.","affects":["` + strings.Repeat("e", 32) + `"]}`,
		"affects on a note":   `{"kind":"note","text":"x","affects":["` + confirmed + `"]}`,
		"outcome on a note":   `{"kind":"note","text":"x","outcome":"approved"}`,
		"decision on a note":  `{"kind":"decision","text":"x","replies_to":"` + item.Entries[0].ID + `","outcome":"approved"}`,
		"too many":            `{"kind":"change_request","text":"x","affects":[` + manyIDs(51) + `]}`,
	} {
		if code := harness.call(http.MethodPost, entries, body).Code; code != http.StatusBadRequest {
			t.Fatalf("%s: %d, want 400", name, code)
		}
	}
	// Ids are normalized: upper case and repeats name the same requirement once.
	upper := decodeStory(t, harness.call(http.MethodPost, entries, `{"kind":"change_request","text":"Wording.","affects":["`+
		strings.ToUpper(confirmed)+`","`+confirmed+`"]}`))
	if affects := upper.Entries[len(upper.Entries)-1].Affects; len(affects) != 1 || affects[0] != confirmed {
		t.Fatalf("normalized affects = %v", affects)
	}
	requested := decodeStory(t, harness.call(http.MethodPost, entries, `{"kind":"change_request","text":"Also accept Apple Pay.","affects":["`+confirmed+`"]}`))
	change := requested.Entries[len(requested.Entries)-1].ID
	if row := coverage(); len(row.ChangeRequests) != 2 || row.ChangeRequests[1].Status != "open" || row.ChangeRequests[1].EntryID != change {
		t.Fatalf("open change request on coverage = %#v", row.ChangeRequests)
	}
	if code := harness.call(http.MethodPost, entries, `{"kind":"decision","text":"Yes.","replies_to":"`+change+`","outcome":"maybe"}`).Code; code != http.StatusBadRequest {
		t.Fatalf("decision with an unknown outcome = %d", code)
	}
	if code := harness.call(http.MethodPost, entries, `{"kind":"decision","text":"Approved for the next release.","replies_to":"`+change+`","outcome":"approved"}`).Code; code != http.StatusCreated {
		t.Fatalf("decide = %d", code)
	}
	if code := harness.call(http.MethodPost, entries, `{"kind":"decision","text":"Rejected.","replies_to":"`+change+`","outcome":"rejected"}`).Code; code != http.StatusConflict {
		t.Fatalf("deciding twice = %d, want 409", code)
	}
	if row := coverage(); row.ChangeRequests[1].Status != changeApproved || row.ChangeRequests[1].DecidedBy == "" || row.Impacted {
		t.Fatalf("decided change request = %#v (deciding alone revises nothing)", row)
	}
}

// manyIDs returns n distinct quoted ids, joined for a JSON array.
func manyIDs(n int) string {
	ids := make([]string, n)
	for index := range ids {
		ids[index] = fmt.Sprintf("%q", fmt.Sprintf("%032x", index))
	}
	return strings.Join(ids, ",")
}

// #622: an agent's pending revision of a confirmed requirement does not change what is agreed until a person confirms it.
func TestPendingRevisionKeepsTheConfirmedRequirementInForce(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	approved := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`)).Proposals[0].ID
	decodeStory(t, harness.call(http.MethodPost, proposals+"/"+approved+"/approve", `{"expected_revision":1}`))
	pinned := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Wallets","requirement_ids":["`+confirmed+`"]}`)).Proposals[1].ID
	proposeRevision := func(statement string) {
		t.Helper()
		stories := harness.store.stories
		stories.mu.Lock()
		defer stories.mu.Unlock()
		stored := stories.items[item.ID]
		result := discoveryResult{Requirements: []proposedRequirement{{Statement: statement, Kind: "functional",
			Sources: stored.Requirements[0].Sources, Revises: confirmed}}}
		problems := stored.admitDiscovery(result, agentRun{AgentName: "Analyst"},
			storyDiscovery{RequirementRevisions: stored.requirementRevisions()}, stored.Entries)
		if len(problems) != 0 {
			t.Fatalf("revision refused: %v", problems)
		}
		stories.items[item.ID] = stored
	}
	coverage := func() requirementCoverage {
		t.Helper()
		var rows []requirementCoverage
		response := harness.call(http.MethodGet, "/api/v1/products/"+item.ProductID+"/coverage", "")
		if err := json.NewDecoder(response.Body).Decode(&rows); err != nil || len(rows) != 1 {
			t.Fatalf("coverage HTTP %d rows %#v: %v", response.Code, rows, err)
		}
		return rows[0]
	}
	requirementPath := "/api/v1/stories/" + item.ID + "/requirements/" + confirmed

	proposeRevision("Ten payment methods including Apple Pay")
	if row := coverage(); !row.Covered || row.Impacted || row.Revision != 2 || row.Statement != "Ten payment methods" {
		t.Fatalf("coverage with a pending revision = %#v", row)
	}
	if response := harness.call(http.MethodPost, proposals, `{"title":"Refunds","requirement_ids":["`+confirmed+`"]}`); response.Code >= 300 {
		t.Fatalf("proposing for a requirement with a pending revision = %d %s", response.Code, response.Body.String())
	}
	// #631 owner review: approval waits until a person decides the pending wording.
	if response := harness.call(http.MethodPost, proposals+"/"+pinned+"/approve", `{"expected_revision":1}`); response.Code != http.StatusConflict {
		t.Fatalf("approving a proposal while a revision is pending = %d %s, want 409", response.Code, response.Body.String())
	}

	objectives := harness.store.graphs.objectives
	work, found := objectives.get(approved)
	// Production links the objective store's products to the story store (workers.go); the harness keeps them apart.
	objectives.products.stories = harness.store.stories
	if !found || len(work.RequirementRefs) != 1 {
		t.Fatalf("approved work item %s: found %t, refs %#v", approved, found, work.RequirementRefs)
	}
	if stale := objectives.staleRequirementUnlocked(work); stale != "" {
		t.Fatalf("approved work is stale while a revision is only pending: %s", stale)
	}

	// Rejecting the agent's wording leaves the confirmed revision in force.
	decodeStory(t, harness.call(http.MethodPatch, requirementPath, `{"status":"rejected","expected_revision":3}`))
	if row := coverage(); row.Impacted || row.Revision != 2 || row.Statement != "Ten payment methods" {
		t.Fatalf("coverage after rejecting the pending revision = %#v", row)
	}
	if stale := objectives.staleRequirementUnlocked(work); stale != "" {
		t.Fatalf("approved work is stale after the pending revision was rejected: %s", stale)
	}
	if response := harness.call(http.MethodPost, proposals+"/"+pinned+"/approve", `{"expected_revision":1}`); response.Code >= 300 {
		t.Fatalf("approving a proposal pinned before the rejected revision = %d %s", response.Code, response.Body.String())
	}

	// Confirming the agent's wording is a real change: work approved at revision 2 is impacted.
	proposeRevision("Ten payment methods including Google Pay")
	decodeStory(t, harness.call(http.MethodPatch, requirementPath, `{"status":"confirmed","expected_revision":5}`))
	if row := coverage(); !row.Impacted || row.Revision != 6 || row.Statement != "Ten payment methods including Google Pay" {
		t.Fatalf("coverage after confirming the pending revision = %#v", row)
	}
	if stale := objectives.staleRequirementUnlocked(work); stale == "" {
		t.Fatal("approved work is not stale after its requirement's wording was confirmed changed")
	}
}
