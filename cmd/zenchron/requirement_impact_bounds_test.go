package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// #632: every list of the impact report is bounded and says when it was cut.
func TestRequirementImpactListsAreBounded(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	objectives := harness.store.graphs.objectives
	objectives.products.stories = harness.store.stories
	if objectives.obligations == nil {
		objectives.obligations, _ = openRegressionStore("")
	}
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	parentID := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`)).Proposals[0].ID
	decodeStory(t, harness.call(http.MethodPost, proposals+"/"+parentID+"/approve", `{"expected_revision":1}`))
	now := time.Now().UTC()
	objectives.mu.Lock()
	for index := range maxImpactItems {
		id := fmt.Sprintf("%032x", index+1)
		objectives.items[id] = objective{ID: id, Title: "A task " + id, Kind: "task", ProductID: item.ProductID, ParentID: parentID,
			Status: "in_progress", Revision: 1, CreatedAt: now, UpdatedAt: now}
	}
	objectives.mu.Unlock()
	busy := fmt.Sprintf("%032x", 1)
	graphs := harness.store.graphs
	graphs.mu.Lock()
	for index := range maxImpactPlans + 1 {
		graphs.plans[busy] = append(graphs.plans[busy], objectivePlan{ObjectiveID: busy, Revision: index + 1, Status: planApproved,
			Repository: "github.com/acme/platform", GraphID: fmt.Sprintf("%030x%02d", 0, index), CreatedAt: now})
		graphs.graphs[fmt.Sprintf("%030x%02d", 0, index)] = &workGraph{ID: fmt.Sprintf("%030x%02d", 0, index), ObjectiveID: busy,
			Status: graphCompleted, Repository: "github.com/acme/platform"}
	}
	graphs.mu.Unlock()
	newest := fmt.Sprintf("%030x%02d", 0, maxImpactPlans)
	var obligations []regressionObligation
	for index := range maxImpactObligations + 1 {
		obligations = append(obligations, regressionObligation{ID: fmt.Sprintf("%032x", 500+index), ProductID: item.ProductID,
			OriginGraph: newest, Status: obligationActive, Criterion: "Loads",
			History: []obligationEvent{{At: now.Add(time.Duration(index) * time.Second), By: "test", Action: "created"}}})
	}
	objectives.obligations.add(obligations)

	response := harness.call(http.MethodGet, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed+"/impact", "")
	var report requirementImpact
	if err := json.NewDecoder(response.Body).Decode(&report); err != nil || response.Code != http.StatusOK {
		t.Fatalf("impact = %d: %v", response.Code, err)
	}
	if len(report.Items) != maxImpactItems || !report.ItemsTruncated {
		t.Fatalf("items = %d truncated %t, want %d truncated", len(report.Items), report.ItemsTruncated, maxImpactItems)
	}
	var loaded impactedItem
	for _, impacted := range report.Items {
		if impacted.ID == busy {
			loaded = impacted
		}
	}
	if len(loaded.Plans) != maxImpactPlans || !loaded.PlansTruncated || len(loaded.Graphs) != maxImpactGraphs || !loaded.GraphsTruncated {
		t.Fatalf("plans %d/%t graphs %d/%t", len(loaded.Plans), loaded.PlansTruncated, len(loaded.Graphs), loaded.GraphsTruncated)
	}
	if loaded.Graphs[0].ID != newest || len(loaded.Graphs[0].Obligations) != maxImpactObligations || !loaded.Graphs[0].ObligationsTruncated {
		t.Fatalf("newest graph = %s with %d obligations, truncated %t", loaded.Graphs[0].ID, len(loaded.Graphs[0].Obligations),
			loaded.Graphs[0].ObligationsTruncated)
	}
}

// A requirement with no confirmed revision in force lists every undecided revision as pending.
func TestPendingRevisionsWithoutAConfirmedRevision(t *testing.T) {
	proposed := requirementRevision{Revision: 1, Statement: "Expire unpaid orders", Status: requirementProposed, By: "agent:Analyst"}
	if pending := pendingRevisions(requirement{Revisions: []requirementRevision{proposed}}); len(pending) != 1 || pending[0].Revision != 1 {
		t.Fatalf("pending = %#v, want revision 1", pending)
	}
	confirmed := requirementRevision{Revision: 2, Statement: "Expire unpaid orders after 30 minutes", Status: requirementConfirmed, By: "owner"}
	if pending := pendingRevisions(requirement{Revisions: []requirementRevision{proposed, confirmed}}); len(pending) != 0 {
		t.Fatalf("pending after confirmation = %#v", pending)
	}
}
