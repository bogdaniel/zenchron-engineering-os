package main

import (
	"encoding/json"
	"net/http"
	"strconv"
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
	if code, _ := call(http.MethodPost, accept, `{"expected_revision":1}`); code != http.StatusConflict {
		t.Fatalf("accepting an incomplete objective = %d, want 409", code)
	}
	_, done := call(http.MethodPatch, "/api/v1/objectives/"+objectiveID, `{"status":"completed"}`)
	if code, _ := call(http.MethodPost, accept, `{"expected_revision":`+strconv.Itoa(done.Revision)+`}`); code != http.StatusConflict {
		t.Fatalf("accepting with an open child = %d, want 409", code)
	}
	call(http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"status":"completed"}`)
	if code, _ := call(http.MethodPost, accept, `{"expected_revision":1}`); code != http.StatusConflict {
		t.Fatalf("stale acceptance = %d, want 409", code)
	}
	code, accepted := call(http.MethodPost, accept, `{"expected_revision":`+strconv.Itoa(done.Revision)+`,"note":"Demoed to client"}`)
	if code != http.StatusOK || accepted.Acceptance == nil || accepted.Acceptance.Note != "Demoed to client" {
		t.Fatalf("accept = %d %#v", code, accepted)
	}
	if row := coverage(); !row.Delivered || row.Impacted {
		t.Fatalf("accepted coverage = %#v", row)
	}

	// The client changes the requirement: the delivered work is flagged, not silently invalidated.
	decodeStory(t, harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed,
		`{"statement":"Ten payment methods including Apple Pay","expected_revision":2}`))
	if row := coverage(); !row.Impacted || !row.Items[0].Stale || !row.Delivered {
		t.Fatalf("changed requirement coverage = %#v", row)
	}
	if _, reopened := call(http.MethodPatch, "/api/v1/objectives/"+objectiveID, `{"status":"in_progress"}`); reopened.Acceptance != nil {
		t.Fatalf("reopening kept the acceptance: %#v", reopened.Acceptance)
	}
}

