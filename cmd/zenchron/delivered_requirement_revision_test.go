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
	passPostMerge(t, harness, commit(7))
	harness.store.registry.github = github
	objectives.markDelivered()
	if delivered, _ := objectives.get(child.ID); delivered.Status != "completed" {
		t.Fatalf("the merged task was not completed: %#v", delivered)
	}
	var impactOf func(id string) impactedItem
	impact := func() impactedItem { return impactOf(child.ID) }
	impactOf = func(id string) impactedItem {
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
			if impacted.ID == id {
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

	// An open sibling still follows the ancestor beside the pinned completed task.
	var sibling objective
	created := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Receipt","kind":"task","product_id":"`+
		item.ProductID+`","parent_id":"`+parentID+`"}`)
	if err := json.NewDecoder(created.Body).Decode(&sibling); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create sibling = %d: %v", created.Code, err)
	}
	if impacted := impactOf(sibling.ID); impacted.Stale || impacted.ApprovedRevision != 4 || impacted.InheritedFrom != parentID {
		t.Fatalf("impact of the open sibling = %#v", impacted)
	}
	// Completed without any completed graph, it has no delivered plan and follows the ancestor.
	harness.call(http.MethodPatch, "/api/v1/objectives/"+sibling.ID, `{"status":"completed"}`)
	if impacted := impactOf(sibling.ID); impacted.Status != "completed" || impacted.Stale || impacted.ApprovedRevision != 4 {
		t.Fatalf("impact of the sibling completed without a graph = %#v", impacted)
	}
	// A legacy plan without frozen revisions falls back to the ancestor too.
	graphs := harness.store.graphs
	graphs.mu.Lock()
	saved := graphs.plans[child.ID][0].RequirementRefs
	graphs.plans[child.ID][0].RequirementRefs = nil
	graphs.mu.Unlock()
	if impacted := impact(); impacted.Stale || impacted.ApprovedRevision != 4 {
		t.Fatalf("impact of the task with a legacy plan = %#v", impacted)
	}
	graphs.mu.Lock()
	graphs.plans[child.ID][0].RequirementRefs = saved
	graphs.mu.Unlock()
	// A completed task with refs of its own is judged by them, not by its plan.
	parent, _ := objectives.get(parentID)
	objectives.mu.Lock()
	owned := objectives.items[child.ID]
	owned.RequirementRefs = parent.RequirementRefs
	objectives.items[child.ID] = owned
	objectives.mu.Unlock()
	if impacted := impact(); impacted.Stale || impacted.ApprovedRevision != 4 || impacted.InheritedFrom != "" {
		t.Fatalf("impact of the completed task with its own refs = %#v", impacted)
	}
	objectives.mu.Lock()
	owned.RequirementRefs = nil
	objectives.items[child.ID] = owned
	objectives.mu.Unlock()
	if impacted := impact(); !impacted.Stale {
		t.Fatalf("restored task is not stale: %#v", impacted)
	}

	// A scope change leaves the earlier delivery behind: the task follows the ancestor until delivered again.
	harness.call(http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"description":"Scope changed"}`)
	if impacted := impact(); impacted.Status != "completed" || impacted.Stale || impacted.ApprovedRevision != 4 {
		t.Fatalf("impact after a scope change = %#v", impacted)
	}

	// Re-verified: a new plan, frozen at revision 4, is delivered; the task is current again.
	harness.pullNumber, harness.pullHead = 24, commit(6)
	deliverChildCandidate(t, harness, commit(6), "")
	if impacted := impact(); impacted.Stale || impacted.ApprovedRevision != 4 {
		t.Fatalf("impact after the task was delivered against the new revision = %#v", impacted)
	}
}
