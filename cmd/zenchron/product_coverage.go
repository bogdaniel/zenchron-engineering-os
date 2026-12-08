package main

import (
	"cmp"
	"net/http"
	"slices"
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
	// AcceptanceBasis tells verified WorkGraph delivery apart from an attested manual acceptance.
	AcceptanceBasis string `json:"acceptance_basis,omitempty"`
	Revision        int    `json:"revision"`
	Stale           bool   `json:"stale"`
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
	// ChangeRequests are the client's requests to change this requirement and their decisions (#630).
	ChangeRequests []coverageChange `json:"change_requests"`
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
			current := requirement.effective()
			if current.Status != requirementConfirmed {
				continue
			}
			row := requirementCoverage{StoryID: item.ID, StoryTitle: item.Title, RequirementID: requirement.ID,
				Statement: current.Statement, Revision: current.Revision, Items: []coverageItem{}, Delivered: true,
				ChangeRequests: changeRequestsOf(item, requirement.ID)}
			for _, candidate := range work {
				for _, ref := range candidate.RequirementRefs {
					if ref.StoryID != item.ID || ref.RequirementID != requirement.ID {
						continue
					}
					stale := ref.Revision < current.Revision
					row.Items = append(row.Items, coverageItem{ID: candidate.ID, Title: candidate.Title, Kind: candidate.Kind,
						Status: candidate.Status, Accepted: candidate.Acceptance != nil, AcceptanceBasis: candidate.Acceptance.basis(),
						Revision: ref.Revision, Stale: stale})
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
	// Basis says what the acceptance rests on: completed WorkGraphs for the current scope, or a person's explicit
	// attestation of manual evidence when no WorkGraph delivered it.
	Basis string `json:"basis"`
}

const (
	acceptanceVerified = "work_graphs"
	acceptanceAttested = "attestation"
)

// accept records a person's acceptance of a completed work item whose descendants are all completed, with a written
// evidence statement. A completed status, merged pull requests or closed GitHub issues alone are never acceptance.
func (store *objectiveStore) accept(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ExpectedRevision int    `json:"expected_revision"`
		Evidence         string `json:"evidence"`
		// Attest is required when no completed WorkGraph delivered the current scope: the person vouches for the
		// manual evidence instead.
		Attest     bool   `json:"attest"`
		AsDelegate string `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Evidence = strings.TrimSpace(input.Evidence)
	if input.Evidence == "" || len(input.Evidence) > 2000 {
		http.Error(w, "acceptance needs an evidence statement of 1 to 2000 bytes: what was verified and how", http.StatusBadRequest)
		return
	}
	// Final acceptance is a person's decision: never a worker, an agent or delegated automation.
	if strings.TrimSpace(cmp.Or(input.AsDelegate, r.URL.Query().Get("as_delegate"))) != "" || !localOrAuthorizedClient(r) {
		http.Error(w, "acceptance is recorded only by a local or signed-in person, never by a delegate", http.StatusForbidden)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	// Completed graphs are read before any lock here: graph code reads objectives under its own lock.
	graphIDs := store.completedGraphsOf(id)
	scoped, _ := store.get(id)
	planRefs := store.completedPlanRefs(scoped)
	basis := acceptanceVerified
	if len(graphIDs) == 0 {
		basis = acceptanceAttested
	}
	// The story lock is held through the commit (stories before objectives), so a requirement cannot change between
	// the revision check and the acceptance being recorded.
	if stories := store.products.stories; stories != nil {
		stories.mu.Lock()
		defer stories.mu.Unlock()
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[id]
	if !exists || !store.visible(access, item) {
		http.NotFound(w, r)
		return
	}
	if !store.mayAcceptLocked(access, item) {
		http.Error(w, "acceptance needs access to every repository of the item's product", http.StatusForbidden)
		return
	}
	if stale := store.staleRequirementLocked(item, planRefs); stale != "" {
		http.Error(w, "requirement "+stale+" changed after this item was approved; review the change before accepting", http.StatusConflict)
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
	case basis == acceptanceAttested && !input.Attest:
		http.Error(w, "no completed WorkGraph delivered this item's current scope; accept on manual evidence only by attesting to it", http.StatusConflict)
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
		Revision: item.Revision, Evidence: input.Evidence, GraphIDs: graphIDs, Basis: basis}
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
	scopeRevisions := make(map[string]int, len(ids))
	for _, itemID := range ids {
		current, _ := store.get(itemID)
		scopeRevisions[itemID] = current.ScopeRevision
	}
	graphs := store.runs.graphs
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	var completed []string
	for _, itemID := range ids {
		for _, plan := range graphs.plans[itemID] {
			// A graph planned before the item's last scope change delivered a different scope.
			if plan.ObjectiveRevision < scopeRevisions[itemID] {
				continue
			}
			if graph, exists := graphs.summaryLocked(plan.GraphID); exists && graph.Status == graphCompleted {
				completed = append(completed, plan.GraphID)
			}
		}
	}
	return completed
}

// invalidateAncestorsLocked removes acceptance from every ancestor of parentID: a changed or new descendant means the
// accepted scope is no longer the delivered one. A completed ancestor with an open descendant, after a child is
// reopened, moved or added beneath it, returns to in progress (#624). Its delivery is cleared as contribute clears it
// and its scope revision moves, so the old merge cannot complete it again while a new merge can; the merge audit stays
// on the run record. Progress 0 means the progress must be re-estimated for the reopened scope. The caller holds
// store.mu, has already stored the changed descendant, and persists.
func (store *objectiveStore) invalidateAncestorsLocked(parentID string) {
	for depth := 0; parentID != "" && depth <= maxHierarchyDepth; depth++ {
		ancestor, exists := store.items[parentID]
		if !exists {
			return
		}
		reopened := ancestor.Status == "completed" && store.openDescendantLocked(parentID, 0) != ""
		if reopened {
			ancestor.Status, ancestor.Progress, ancestor.Delivery = "in_progress", 0, nil
		}
		if ancestor.Acceptance != nil || reopened {
			ancestor.Acceptance = nil
			ancestor.Revision++
			if reopened {
				ancestor.ScopeRevision = ancestor.Revision
			}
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
	// Oldest child first, so the descendant named in a refusal is the same on every call.
	var children []objective
	for _, child := range store.items {
		if child.ParentID == id {
			children = append(children, child)
		}
	}
	slices.SortFunc(children, func(a, b objective) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	for _, child := range children {
		if child.Status != "completed" {
			return child.Kind + " " + strconv.Quote(child.Title)
		}
		if open := store.openDescendantLocked(child.ID, depth+1); open != "" {
			return open
		}
	}
	return ""
}

// mayAcceptLocked reports whether access may accept item: a person who can access every repository linked to the
// item's product. This reuses the existing repository grants; there is no separate acceptance role.
func (store *objectiveStore) mayAcceptLocked(access requestAccess, item objective) bool {
	linked, exists := store.products.get(item.ProductID)
	if item.ProductID == "" || !exists || store.runs == nil {
		return true
	}
	for _, projectID := range linked.RepositoryIDs {
		if remote, known := store.runs.registry.repositoryOf(projectID); known && !access.allows(remote) {
			return false
		}
	}
	return true
}

// deliveredRefs returns the requirement revisions item delivers: its own, else its nearest ancestor's. A Task
// decomposed from an Objective carries no refs of its own yet delivers its parent's requirements (#632). items is the
// objective map the caller read under the objective lock; hierarchyProblem keeps it acyclic and bounded in depth.
func deliveredRefs(items map[string]objective, item objective) []requirementRef {
	for depth := 0; len(item.RequirementRefs) == 0 && item.ParentID != "" && depth < maxHierarchyDepth; depth++ {
		parent, exists := items[item.ParentID]
		if !exists {
			return nil
		}
		item = parent
	}
	return item.RequirementRefs
}

// deliveredRefs takes the objective lock for the package function; call it without the story lock held.
func (store *objectiveStore) deliveredRefs(item objective) []requirementRef {
	store.mu.RLock()
	defer store.mu.RUnlock()
	return deliveredRefs(store.items, item)
}

// completedPlanRefs returns the requirement revisions frozen in the plan of the item's latest completed WorkGraph for its
// current scope, or nil when it has none or that plan predates frozen revisions. It takes the graph lock: call it
// holding no objective or story lock.
func (store *objectiveStore) completedPlanRefs(item objective) []requirementRef {
	if store.runs == nil || store.runs.graphs == nil {
		return nil
	}
	graphs := store.runs.graphs
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	plans := graphs.plans[item.ID]
	for index := len(plans) - 1; index >= 0; index-- {
		// A graph planned before the item's last scope change delivered a different scope.
		if plans[index].ObjectiveRevision < item.ScopeRevision {
			continue
		}
		if graph, exists := graphs.summaryLocked(plans[index].GraphID); exists && graph.Status == graphCompleted {
			return plans[index].RequirementRefs
		}
	}
	return nil
}

// pinnedInheritedRefs returns the revisions a completed item without refs of its own was delivered against: those
// planRefs (from completedPlanRefs) froze, not what its ancestor holds now (#793). Nil means the item delivers its
// own or its ancestor's current refs.
func pinnedInheritedRefs(item objective, planRefs []requirementRef) []requirementRef {
	if item.Status != "completed" || len(item.RequirementRefs) > 0 {
		return nil
	}
	return planRefs
}

// deliveredRefsUnlocked returns the revisions item delivers, pinned to its delivery when it is completed inherited
// work (#793). Call it holding no graph, story or objective lock.
func (store *objectiveStore) deliveredRefsUnlocked(item objective) []requirementRef {
	if pinned := pinnedInheritedRefs(item, store.completedPlanRefs(item)); len(pinned) > 0 {
		return pinned
	}
	return store.deliveredRefs(item)
}

// staleRequirementLocked returns the short ID of a requirement the item delivers that has a newer revision than the one
// the item was approved against, or "". planRefs are the item's completedPlanRefs. The caller holds the story lock and
// the objective lock.
func (store *objectiveStore) staleRequirementLocked(item objective, planRefs []requirementRef) string {
	if pinned := pinnedInheritedRefs(item, planRefs); len(pinned) > 0 {
		return store.staleRefLocked(pinned)
	}
	return store.staleRefLocked(deliveredRefs(store.items, item))
}

// staleRefLocked returns the short ID of the first ref whose requirement is no longer in force at the pinned
// revision, or "". The caller holds the story lock.
func (store *objectiveStore) staleRefLocked(refs []requirementRef) string {
	stories := store.products.stories
	if stories == nil {
		return ""
	}
	for _, ref := range refs {
		requirement, found := stories.items[ref.StoryID].requirementByID(ref.RequirementID)
		// Only a change to the agreed (effective) revision makes approved work stale; a pending or rejected
		// rewording leaves the confirmed revision in force (#622).
		if found && requirement.effective().Revision != ref.Revision {
			return requirement.ID[:8]
		}
	}
	return ""
}

// basis returns how an acceptance was established, or "" when there is none.
func (acceptance *objectiveAcceptance) basis() string {
	if acceptance == nil {
		return ""
	}
	return acceptance.Basis
}

// staleRequirementUnlocked is staleRequirementLocked for a caller holding neither the story nor the objective lock.
func (store *objectiveStore) staleRequirementUnlocked(item objective) string {
	return store.staleRefsUnlocked(store.deliveredRefs(item))
}

// confirmedAfterUnlocked returns the short ID of the first ref whose revision in force was confirmed after at, or "".
// It takes the story lock.
func (store *objectiveStore) confirmedAfterUnlocked(refs []requirementRef, at time.Time) string {
	stories := store.products.stories
	if stories == nil {
		return ""
	}
	stories.mu.Lock()
	defer stories.mu.Unlock()
	for _, ref := range refs {
		requirement, found := stories.items[ref.StoryID].requirementByID(ref.RequirementID)
		if found && confirmedAfter(requirement, at) {
			return requirement.ID[:8]
		}
	}
	return ""
}

// confirmedAfter reports whether the requirement's revision in force was confirmed after at.
func confirmedAfter(item requirement, at time.Time) bool {
	agreed := item.effective()
	return agreed.Status == requirementConfirmed && agreed.At.After(at)
}

// staleRefsUnlocked takes the story lock for staleRefLocked.
func (store *objectiveStore) staleRefsUnlocked(refs []requirementRef) string {
	if stories := store.products.stories; stories != nil {
		stories.mu.Lock()
		defer stories.mu.Unlock()
	}
	return store.staleRefLocked(refs)
}
