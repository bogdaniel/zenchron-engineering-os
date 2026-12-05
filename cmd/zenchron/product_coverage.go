package main

import (
	"cmp"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// coverageItem is one work item that delivers a requirement, and whether it was approved against the
// requirement's current revision (#630).
type coverageItem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Accepted bool   `json:"accepted"`
	Revision int    `json:"revision"`
	Stale    bool   `json:"stale"`
}

// requirementCoverage reports how a confirmed requirement is delivered. Delivered means every delivering item is
// accepted; Impacted means some delivering item was approved against an older revision of the requirement.
type requirementCoverage struct {
	StoryID       string         `json:"story_id"`
	StoryTitle    string         `json:"story_title"`
	RequirementID string         `json:"requirement_id"`
	Statement     string         `json:"statement"`
	Revision      int            `json:"revision"`
	Items         []coverageItem `json:"items"`
	Covered       bool           `json:"covered"`
	Delivered     bool           `json:"delivered"`
	Impacted      bool           `json:"impacted"`
}

// coverage lists every confirmed requirement of a product's stories with the work items that deliver it.
func (store *storyStore) coverage(w http.ResponseWriter, r *http.Request) {
	productID := strings.ToLower(r.PathValue("id"))
	if !store.productFor(w, r, productID, false) {
		return
	}
	work := store.objectives.ofProduct(productID)
	store.mu.Lock()
	var report []requirementCoverage
	for _, item := range store.items {
		if item.ProductID != productID {
			continue
		}
		for _, requirement := range item.Requirements {
			current := requirement.current()
			if current.Status != requirementConfirmed {
				continue
			}
			row := requirementCoverage{StoryID: item.ID, StoryTitle: item.Title, RequirementID: requirement.ID,
				Statement: current.Statement, Revision: current.Revision, Items: []coverageItem{}, Delivered: true}
			for _, candidate := range work {
				for _, ref := range candidate.RequirementRefs {
					if ref.StoryID != item.ID || ref.RequirementID != requirement.ID {
						continue
					}
					stale := ref.Revision < current.Revision
					row.Items = append(row.Items, coverageItem{ID: candidate.ID, Title: candidate.Title, Kind: candidate.Kind,
						Status: candidate.Status, Accepted: candidate.Acceptance != nil, Revision: ref.Revision, Stale: stale})
					row.Impacted = row.Impacted || stale
					// Work accepted against an older revision does not deliver the current requirement.
					row.Delivered = row.Delivered && candidate.Acceptance != nil && !stale
				}
			}
			row.Covered = len(row.Items) > 0
			row.Delivered = row.Delivered && row.Covered
			report = append(report, row)
		}
	}
	store.mu.Unlock()
	sort.Slice(report, func(i, j int) bool {
		return cmp.Or(strings.Compare(report[i].StoryTitle, report[j].StoryTitle),
			strings.Compare(report[i].Statement, report[j].Statement)) < 0
	})
	if report == nil {
		report = []requirementCoverage{}
	}
	writeJSON(w, http.StatusOK, report)
}

// objectiveAcceptance records a person accepting one exact revision of a work item, with the evidence they relied
// on. Any later change to the item's scope or to a descendant clears it.
type objectiveAcceptance struct {
	AcceptedBy string    `json:"accepted_by"`
	AcceptedAt time.Time `json:"accepted_at"`
	// Revision is the item revision the acceptance applies to; Evidence is the person's statement of what they verified.
	Revision int    `json:"revision"`
	Evidence string `json:"evidence"`
	// GraphIDs are completed WorkGraphs of the item and its descendants at acceptance, recorded automatically.
	GraphIDs []string `json:"graph_ids,omitempty"`
}

// accept records a person's acceptance of a completed work item whose descendants are all completed, with a written
// evidence statement. A completed status, merged pull requests or closed GitHub issues alone are never acceptance.
func (store *objectiveStore) accept(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ExpectedRevision int    `json:"expected_revision"`
		Evidence         string `json:"evidence"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Evidence = strings.TrimSpace(input.Evidence)
	if input.Evidence == "" || len(input.Evidence) > 2000 {
		http.Error(w, "acceptance needs an evidence statement of 1 to 2000 bytes: what was verified and how", http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	// Completed graphs are read before the objective lock: graph code reads objectives under its own lock.
	graphIDs := store.completedGraphsOf(id)
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[id]
	if !exists || !store.visible(access, item) {
		http.NotFound(w, r)
		return
	}
	switch {
	case item.Revision != input.ExpectedRevision:
		http.Error(w, "the work item changed since it was read; reload and retry", http.StatusConflict)
		return
	case item.Acceptance != nil:
		http.Error(w, "this work item is already accepted", http.StatusConflict)
		return
	case item.Status != "completed":
		http.Error(w, "only a completed work item can be accepted", http.StatusConflict)
		return
	}
	if open := store.openDescendantLocked(id, 0); open != "" {
		http.Error(w, "acceptance waits for "+open, http.StatusConflict)
		return
	}
	previous := item
	item.Revision++
	item.UpdatedAt = time.Now().UTC()
	item.Acceptance = &objectiveAcceptance{AcceptedBy: cmp.Or(access.user, "local"), AcceptedAt: item.UpdatedAt,
		Revision: item.Revision, Evidence: input.Evidence, GraphIDs: graphIDs}
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		http.Error(w, "could not persist the acceptance", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// completedGraphsOf lists completed WorkGraphs of id and its descendants. It takes no objective lock while the graph
// store is locked.
func (store *objectiveStore) completedGraphsOf(id string) []string {
	if store.runs == nil || store.runs.graphs == nil {
		return nil
	}
	ids := []string{id}
	for index := 0; index < len(ids) && index < 1000; index++ {
		for _, child := range store.ofParent(ids[index]) {
			ids = append(ids, child.ID)
		}
	}
	graphs := store.runs.graphs
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	var completed []string
	for _, itemID := range ids {
		for _, plan := range graphs.plans[itemID] {
			if graph := graphs.graphs[plan.GraphID]; graph != nil && graph.Status == graphCompleted {
				completed = append(completed, graph.ID)
			}
		}
	}
	return completed
}

// clearAncestorAcceptanceLocked removes acceptance from every ancestor of parentID: a changed or new descendant
// means the accepted scope is no longer the delivered one. The caller holds store.mu and persists.
func (store *objectiveStore) clearAncestorAcceptanceLocked(parentID string) {
	for depth := 0; parentID != "" && depth <= maxHierarchyDepth; depth++ {
		ancestor, exists := store.items[parentID]
		if !exists {
			return
		}
		if ancestor.Acceptance != nil {
			ancestor.Acceptance = nil
			ancestor.Revision++
			store.items[parentID] = ancestor
		}
		parentID = ancestor.ParentID
	}
}

// openDescendantLocked names the first descendant that is not completed, or returns "". The caller holds store.mu.
func (store *objectiveStore) openDescendantLocked(id string, depth int) string {
	if depth > maxHierarchyDepth {
		return ""
	}
	for _, child := range store.items {
		if child.ParentID != id {
			continue
		}
		if child.Status != "completed" {
			return child.Kind + " " + strconv.Quote(child.Title)
		}
		if open := store.openDescendantLocked(child.ID, depth+1); open != "" {
			return open
		}
	}
	return ""
}
