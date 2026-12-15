package main

import (
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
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
	// GraphIDs and PullRequestURLs cover every delivery cycle of the child, oldest first; GraphID and PullRequestURL
	// are the current (latest) ones.
	GraphIDs        []string `json:"graph_ids,omitempty"`
	PullRequestURLs []string `json:"pull_request_urls,omitempty"`
	IssueURL        string   `json:"issue_url,omitempty"`
	IssueState      string   `json:"issue_state,omitempty"`
	Accepted        bool     `json:"accepted"`
	// CostUSD sums the provider-reported cost of the child's WorkGraph runs; CostUnknownRuns counts runs whose provider
	// reported none, so a partial sum is never presented as the whole cost.
	CostUSD         float64 `json:"cost_usd"`
	CostKnownRuns   int     `json:"cost_known_runs"`
	CostUnknownRuns int     `json:"cost_unknown_runs"`
	// CostThisMonthUSD is the reported cost of runs created in the current UTC month, comparable to a monthly budget.
	CostThisMonthUSD float64 `json:"cost_this_month_usd"`
	// InputTokens and OutputTokens sum provider-reported usage of the same runs, each counted once; UsageUnknownRuns
	// counts runs that reported none, so zero tokens never stands for "unknown".
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	UsageUnknownRuns int   `json:"usage_unknown_runs"`
	// UsagePartialRuns counts runs whose usage and cost are a lower bound (#1000): an attempt was cut off before it
	// reported everything it used, or a token count was not reported, so the row's sums are a lower bound whenever it
	// is non-zero.
	UsagePartialRuns int `json:"usage_partial_runs"`
	// CachedInputTokens sums the cached part of InputTokens over runs that reported it; CacheUnknownRuns counts the
	// rest, including runs without usage, so the cached share is never read as complete when it is not (#276).
	CachedInputTokens int64 `json:"cached_input_tokens"`
	CacheUnknownRuns  int   `json:"cache_unknown_runs"`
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
		store.addEvidenceLocked(&row)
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
			// The index describes archived graphs, so the listing reads no archived record (#744).
			graph, exists := store.summaryLocked(latest.GraphID)
			if !exists {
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

// addEvidenceLocked records what every delivery cycle of the child produced, whatever its state: each approved
// graph, each published pull request once, and the reported cost of each run once. The caller holds store.mu.
func (store *workGraphStore) addEvidenceLocked(row *childDelivery) {
	monthStart := time.Now().UTC()
	monthStart = time.Date(monthStart.Year(), monthStart.Month(), 1, 0, 0, 0, 0, time.UTC)
	seenRuns := map[string]bool{}
	for _, plan := range store.plans[row.ID] {
		graph, exists := store.summaryLocked(plan.GraphID)
		if plan.GraphID == "" || !exists {
			continue
		}
		row.GraphIDs = append(row.GraphIDs, plan.GraphID)
		row.GraphID = plan.GraphID
		for _, url := range graph.PullRequestURLs {
			if !slices.Contains(row.PullRequestURLs, url) {
				row.PullRequestURLs = append(row.PullRequestURLs, url)
			}
		}
		// Graph lock, then run lock: the existing order used when claiming work.
		// Archived runs count from the archive index, so the listing reads no archived records (#744).
		for id, run := range store.runs.graphUsage(plan.GraphID) {
			if seenRuns[id] {
				continue
			}
			seenRuns[id] = true
			if run.Usage == nil {
				row.UsageUnknownRuns++
			} else {
				input, output, lowerBound := run.Usage.KnownTokens()
				if lowerBound {
					row.UsagePartialRuns++
				}
				row.InputTokens += input
				row.OutputTokens += output
			}
			if run.Usage == nil || run.Usage.CachedInputTokens == nil {
				row.CacheUnknownRuns++
			} else {
				row.CachedInputTokens += *run.Usage.CachedInputTokens
			}
			if run.Usage == nil || run.Usage.CostUSD == nil {
				row.CostUnknownRuns++
				continue
			}
			row.CostUSD += *run.Usage.CostUSD
			row.CostKnownRuns++
			if !run.CreatedAt.Before(monthStart) {
				row.CostThisMonthUSD += *run.Usage.CostUSD
			}
		}
	}
	if len(row.PullRequestURLs) > 0 {
		row.PullRequestURL = row.PullRequestURLs[len(row.PullRequestURLs)-1]
	}
}
