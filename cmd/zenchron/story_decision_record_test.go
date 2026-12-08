package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

// #788: a proposal records when it was made, and the decision keeps who decided and when.
func TestStoryProposalRecordsCreationAndDecisionTime(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	created := harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`)
	var wire struct {
		Proposals []map[string]any `json:"proposals"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &wire); err != nil || wire.Proposals[0]["created_at"] == nil {
		t.Fatalf("a new proposal must carry created_at: %s", created.Body.String())
	}
	proposal := decodeStory(t, created).Proposals[0]
	rejected := decodeStory(t, harness.call(http.MethodPatch, proposals+"/"+proposal.ID,
		`{"status":"rejected","expected_revision":1}`)).Proposals[0]
	if rejected.CreatedAt != proposal.CreatedAt || rejected.DecidedBy == "" || rejected.UpdatedAt.Before(proposal.CreatedAt) {
		t.Fatalf("rejection lost the record: %#v", rejected)
	}
}

// #790: a person's rewording of a confirmed requirement waits beside it until a person confirms it.
func TestPersonRewordingWaitsBesideConfirmedRevision(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	path := "/api/v1/stories/" + item.ID + "/requirements/" + confirmed
	revised := decodeStory(t, harness.call(http.MethodPatch, path,
		`{"statement":"Eleven payment methods","acceptance_criteria":["Each completes a test order"],"status":"proposed","expected_revision":2}`))
	if got := revised.Requirements[0]; got.effective().Revision != 2 || got.current().Statement != "Eleven payment methods" {
		t.Fatalf("the rewording replaced the confirmed revision: %#v", got)
	}
	reopened := decodeStory(t, harness.call(http.MethodPatch, path, `{"status":"confirmed","expected_revision":3}`))
	if got := reopened.Requirements[0].effective(); got.Revision != 4 || got.Statement != "Eleven payment methods" {
		t.Fatalf("confirming the rewording must put it in force: %#v", got)
	}
	// Reopening without new wording still takes effect at once.
	again := decodeStory(t, harness.call(http.MethodPatch, path, `{"status":"proposed","expected_revision":4}`))
	if got := again.Requirements[0].effective(); got.Status != requirementProposed {
		t.Fatalf("reopening must take effect at once: %#v", got)
	}
}

// #790: rejecting a person's rewording leaves the confirmed revision in force.
func TestRejectedPersonRewordingKeepsConfirmedRevision(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	path := "/api/v1/stories/" + item.ID + "/requirements/" + confirmed
	decodeStory(t, harness.call(http.MethodPatch, path, `{"statement":"Eleven payment methods","status":"proposed","expected_revision":2}`))
	rejected := decodeStory(t, harness.call(http.MethodPatch, path, `{"status":"rejected","expected_revision":3}`))
	if got := rejected.Requirements[0].effective(); got.Revision != 2 || got.Statement != "Ten payment methods" {
		t.Fatalf("rejecting the rewording must keep revision 2 in force: %#v", got)
	}
}

// A person's wording edit without a status stays confirmed, as before #790.
func TestPersonWordingEditWithoutStatusStaysConfirmed(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	path := "/api/v1/stories/" + item.ID + "/requirements/" + confirmed
	edited := decodeStory(t, harness.call(http.MethodPatch, path, `{"statement":"Eleven payment methods","expected_revision":2}`))
	if got := edited.Requirements[0].effective(); got.Revision != 3 || got.Status != requirementConfirmed ||
		got.Statement != "Eleven payment methods" {
		t.Fatalf("an edit without status must stay confirmed and in force: %#v", got)
	}
}
