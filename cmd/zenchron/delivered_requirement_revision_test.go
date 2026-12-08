package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// #793: a Task completed against an inherited requirement revision keeps that revision. When the parent Objective
// adopts a newer revision, the completed Task stays impacted (and cannot be accepted) until it is delivered again
// against the revision in force.
func TestCompletedInheritedWorkKeepsTheRevisionItWasDeliveredAgainst(t *testing.T) {
	harness, item, confirmed, parentID, child := inheritingTask(t)
	objectives := harness.store.graphs.objectives
	deliverChildCandidate(t, harness, commit(4), "")
	github := harness.store.registry.github
	if code := operatorMerge(t, harness); code != http.StatusOK {
		t.Fatalf("operator merge = %d", code)
	}
	harness.store.registry.github = github
	objectives.markDelivered()
	if delivered, _ := objectives.get(child.ID); delivered.Status != "completed" {
		t.Fatalf("the merged task was not completed: %#v", delivered)
	}
	impact := func() impactedItem {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed+"/impact", nil)
		request.SetPathValue("id", item.ID)
		request.SetPathValue("requirement", confirmed)
		recorder := httptest.NewRecorder()
		harness.store.stories.requirementImpact(recorder, request)
		var report requirementImpact
		if err := json.NewDecoder(recorder.Body).Decode(&report); err != nil || recorder.Code != http.StatusOK {
			t.Fatalf("impact = %d: %v", recorder.Code, err)
		}
		for _, impacted := range report.Items {
			if impacted.ID == child.ID {
				return impacted
			}
		}
		t.Fatalf("impact does not list the completed task: %#v", report.Items)
		return impactedItem{}
	}
	if impacted := impact(); impacted.Stale || impacted.ApprovedRevision != 2 {
		t.Fatalf("impact before any change = %#v", impacted)
	}

	// The owner confirms a change and approves it into the parent Objective.
	stories := harness.store.stories
	stories.mu.Lock()
	stored := stories.items[item.ID]
	if problems := stored.admitDiscovery(discoveryResult{Requirements: []proposedRequirement{{Statement: "Ten payment methods; unpaid orders expire after 30 minutes",
		Kind: "functional", Sources: stored.Requirements[0].Sources, Revises: confirmed}}}, agentRun{AgentName: "Analyst"},
		storyDiscovery{RequirementRevisions: stored.requirementRevisions()}, stored.Entries); len(problems) != 0 {
		t.Fatalf("revision refused: %v", problems)
	}
	stories.items[item.ID] = stored
	stories.mu.Unlock()
	harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed, `{"status":"confirmed","expected_revision":3}`)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	reproposed := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments with expiry","requirement_ids":["`+confirmed+`"]}`)).Proposals[1].ID
	if response := harness.call(http.MethodPost, proposals+"/"+reproposed+"/approve", `{"expected_revision":1,"objective_id":"`+parentID+`"}`); response.Code != http.StatusCreated {
		t.Fatalf("approve the change into the objective = %d %s", response.Code, response.Body.String())
	}

	// The completed task was delivered against revision 2 and stays impacted although its parent now holds revision 4.
	if impacted := impact(); !impacted.Stale || impacted.ApprovedRevision != 2 || impacted.InheritedFrom != parentID {
		t.Fatalf("impact of the completed task after the parent adopted the change = %#v", impacted)
	}
	completed, _ := objectives.get(child.ID)
	accept := harness.call(http.MethodPost, "/api/v1/objectives/"+child.ID+"/accept", `{"expected_revision":`+
		fmt.Sprint(completed.Revision)+`,"evidence":"Checked"}`)
	if accept.Code != http.StatusConflict || !strings.Contains(accept.Body.String(), "changed after") {
		t.Fatalf("accepting the task delivered against the old revision = %d %s", accept.Code, accept.Body.String())
	}

	// Re-verified: a new plan, frozen at revision 4, is delivered; the task is current again.
	harness.pullNumber, harness.pullHead = 24, commit(6)
	deliverChildCandidate(t, harness, commit(6), "")
	if impacted := impact(); impacted.Stale || impacted.ApprovedRevision != 4 {
		t.Fatalf("impact after the task was delivered against the new revision = %#v", impacted)
	}
}
