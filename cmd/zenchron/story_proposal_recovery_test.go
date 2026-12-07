package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestStaleProposalApprovalIsRejectedAndInterruptedApprovalRecovers(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	reviewed := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`)).Proposals[0]
	// The client changes the requirement after the owner reviewed the proposal.
	decodeStory(t, harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed,
		`{"statement":"Ten payment methods including Apple Pay","expected_revision":2}`))
	if response := harness.call(http.MethodPost, proposals+"/"+reviewed.ID+"/approve", `{"expected_revision":1}`); response.Code != http.StatusConflict {
		t.Fatalf("approving a proposal whose requirement changed = %d, want 409", response.Code)
	}
	if _, exists := harness.store.graphs.objectives.get(reviewed.ID); exists {
		t.Fatal("a stale approval created a work item")
	}

	// Re-pin by editing, approve, then simulate a story write that failed after the work item was created.
	edited := decodeStory(t, harness.call(http.MethodPatch, proposals+"/"+reviewed.ID,
		`{"requirement_ids":["`+confirmed+`"],"expected_revision":1}`)).Proposals[0]
	approved := decodeStory(t, harness.call(http.MethodPost, proposals+"/"+edited.ID+"/approve", `{"expected_revision":2}`))
	work, _ := harness.store.graphs.objectives.get(edited.ID)
	if len(work.RequirementRefs) != 1 || work.RequirementRefs[0].Revision != 3 {
		t.Fatalf("the work item must pin the reviewed revision 3: %#v", work.RequirementRefs)
	}
	stories := harness.store.stories
	stories.mu.Lock()
	lost := stories.items[item.ID]
	// A failed story write leaves the proposal exactly as it was approved: proposed, at the approved revision.
	lost.Proposals[0].Status, lost.Proposals[0].ObjectiveID, lost.Proposals[0].DecidedBy = proposalProposed, "", ""
	lost.Proposals[0].Revision = edited.Revision
	stories.items[item.ID] = lost
	stories.mu.Unlock()
	// An edit arriving before any read cannot change what was approved: the pending approval is finished first.
	if response := harness.call(http.MethodPatch, proposals+"/"+edited.ID, `{"title":"Something else","expected_revision":2}`); response.Code != http.StatusConflict {
		t.Fatalf("editing a proposal whose approval is pending = %d, want 409", response.Code)
	}
	recovered := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+item.ID, ""))
	if recovered.Proposals[0].Status != proposalApproved || recovered.Proposals[0].ObjectiveID != approved.Proposals[0].ObjectiveID ||
		recovered.Proposals[0].Title != "Payments" || recovered.Proposals[0].DecidedBy != work.CreatedBy {
		t.Fatalf("interrupted approval was not recovered as approved: %#v", recovered.Proposals[0])
	}
}

// #631: a proposal cannot be approved while one of its requirements has a conflicting revision waiting for a decision.
func TestProposalApprovalWaitsForPendingRequirementRevision(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	proposal := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`)).Proposals[0]
	conflictWith(t, harness, item.ID, confirmed, "Eleven payment methods")
	response := harness.call(http.MethodPost, proposals+"/"+proposal.ID+"/approve", `{"expected_revision":1}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "requirement "+confirmed+" has a proposed or conflicting revision") {
		t.Fatalf("approving with a pending conflicting revision = %d %s, want 409 naming the requirement", response.Code, response.Body.String())
	}
	if _, exists := harness.store.graphs.objectives.get(proposal.ID); exists {
		t.Fatal("a blocked approval created a work item")
	}
	if response := harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed,
		`{"status":"rejected","expected_revision":3}`); response.Code < 200 || response.Code > 299 {
		t.Fatalf("rejecting the conflicting revision = %d %s, want 2xx", response.Code, response.Body.String())
	}
	if response := harness.call(http.MethodPost, proposals+"/"+proposal.ID+"/approve", `{"expected_revision":1}`); response.Code != http.StatusCreated {
		t.Fatalf("approving once the conflict was rejected = %d %s, want 201", response.Code, response.Body.String())
	}
}
