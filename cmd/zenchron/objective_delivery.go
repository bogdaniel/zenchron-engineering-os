package main

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Delivery states of a child work item under a composite Objective (#629). They are derived from the item, its
// dependencies and its existing plans and WorkGraphs; nothing here schedules work.
const (
	deliveryReady     = "ready"
	deliveryBlocked   = "blocked"
	deliveryPlanned   = "planned"
	deliveryExecuting = "executing"
	deliveryAttention = "needs_attention"
	deliveryCompleted = "completed"
)

type childDelivery struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Kind         string `json:"kind"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	PlanRevision int    `json:"plan_revision,omitempty"`
	GraphID      string `json:"graph_id,omitempty"`
	// Evidence (#630): what was observed for this child. None of it is acceptance on its own.
	PullRequestURL string `json:"pull_request_url,omitempty"`
	IssueURL       string `json:"issue_url,omitempty"`
	IssueState     string `json:"issue_state,omitempty"`
	Accepted       bool   `json:"accepted"`
	// CostUSD sums the provider-reported cost of the child's WorkGraph runs; CostUnknownRuns counts runs whose provider
	// reported none, so a partial sum is never presented as the whole cost.
	CostUSD         float64 `json:"cost_usd"`
	CostKnownRuns   int     `json:"cost_known_runs"`
	CostUnknownRuns int     `json:"cost_unknown_runs"`
}

// objectiveDelivery reports, for each direct child of an Objective, whether it is ready to plan, waiting for a
// dependency, already planned or executing in its own WorkGraph, needing attention, or completed.
func (store *workGraphStore) objectiveDelivery(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.objectives.get(id)
	if !exists || !store.objectives.visible(access, item) {
		http.NotFound(w, r)
		return
	}
	children := store.objectives.ofParent(id)
	dependencies := map[string]objective{}
	for _, child := range children {
		for _, dependency := range child.DependsOn {
			if found, ok := store.objectives.get(dependency); ok {
				dependencies[dependency] = found
			}
		}
	}
	store.mu.Lock()
	report := make([]childDelivery, 0, len(children))
	for _, child := range children {
		row := store.childDeliveryLocked(child, dependencies)
		store.addPullRequestLocked(&row)
		report = append(report, row)
	}
	store.mu.Unlock()
	order := map[string]int{deliveryAttention: 0, deliveryReady: 1, deliveryExecuting: 2, deliveryPlanned: 3,
		deliveryBlocked: 4, deliveryCompleted: 5}
	sort.SliceStable(report, func(i, j int) bool {
		if order[report[i].State] != order[report[j].State] {
			return order[report[i].State] < order[report[j].State]
		}
		return report[i].Title < report[j].Title
	})
	writeJSON(w, http.StatusOK, report)
}

// childDeliveryLocked derives one child's state. The caller holds store.mu.
func (store *workGraphStore) childDeliveryLocked(child objective, dependencies map[string]objective) childDelivery {
	row := childDelivery{ID: child.ID, Title: child.Title, Kind: child.Kind, Accepted: child.Acceptance != nil}
	if child.GitHubIssue != nil {
		row.IssueURL, row.IssueState = child.GitHubIssue.URL, child.GitHubIssue.State
	}
	if child.Status == "completed" {
		row.State = deliveryCompleted
		return row
	}
	// An open dependency is shown before any plan or graph state: it blocks approval and holds undispatched units.
	for _, dependency := range child.DependsOn {
		if found, ok := dependencies[dependency]; !ok || found.Status != "completed" {
			title := found.Title
			if !ok {
				title = "an unavailable work item"
			}
			row.State, row.Reason = deliveryBlocked, "waits for "+title
			if plans := store.plans[child.ID]; len(plans) > 0 {
				row.PlanRevision, row.GraphID = plans[len(plans)-1].Revision, plans[len(plans)-1].GraphID
			}
			return row
		}
	}
	if plans := store.plans[child.ID]; len(plans) > 0 {
		latest := plans[len(plans)-1]
		row.PlanRevision = latest.Revision
		switch latest.Status {
		case planPlanning, planProposed:
			row.State, row.Reason = deliveryPlanned, "plan revision "+strconv.Itoa(latest.Revision)+" awaits approval"
			return row
		case planInvalid:
			row.State, row.Reason = deliveryAttention, "the latest plan is invalid; propose a new revision"
			return row
		case planApproved:
			row.GraphID = latest.GraphID
			graph := store.graphs[latest.GraphID]
			if graph == nil {
				break
			}
			switch graph.Status {
			case graphActive:
				row.State = deliveryExecuting
				return row
			case graphBlocked:
				row.State, row.Reason = deliveryAttention, "its WorkGraph is blocked"
				return row
			case graphFailed, graphCancelled:
				row.State, row.Reason = deliveryAttention, "its WorkGraph "+graph.Status+"; propose a new plan"
				return row
			case graphCompleted:
				row.State, row.Reason = deliveryExecuting, "its WorkGraph completed; mark the item completed when verified"
				return row
			}
		}
	}
	row.State = deliveryReady
	return row
}

// addPullRequestLocked records the pull request the child's WorkGraph published, if any. The caller holds store.mu.
func (store *workGraphStore) addPullRequestLocked(row *childDelivery) {
	graph := store.graphs[row.GraphID]
	if graph == nil {
		return
	}
	// Graph lock, then run lock: the existing order used when claiming work.
	for _, run := range store.runs.unitRuns(graph.ID) {
		if run.Usage != nil && run.Usage.CostUSD != nil {
			row.CostUSD += *run.Usage.CostUSD
			row.CostKnownRuns++
		} else {
			row.CostUnknownRuns++
		}
	}
	for _, unit := range graph.Units {
		if unit.PullRequestURL != "" {
			row.PullRequestURL = unit.PullRequestURL
		}
	}
}
