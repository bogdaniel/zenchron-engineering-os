package main

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
)

// Bounds of one impact report; each list says when it was cut.
const (
	maxImpactItems       = 100
	maxImpactPlans       = 20
	maxImpactGraphs      = 10
	maxImpactObligations = 50
)

// requirementImpact is the read-only change-impact analysis of one requirement (#632): what is in force, what is
// pending, and every work item delivering it with the plans, WorkGraphs, candidates, evidence and regression
// obligations that a confirmed change would make stale.
type requirementImpact struct {
	StoryID       string `json:"story_id"`
	RequirementID string `json:"requirement_id"`
	// EffectiveRevision is the confirmed revision in force; zero when none is.
	EffectiveRevision int                   `json:"effective_revision"`
	Statement         string                `json:"statement"`
	PendingRevisions  []requirementRevision `json:"pending_revisions"`
	Items             []impactedItem        `json:"items"`
	ItemsTruncated    bool                  `json:"items_truncated"`
}

type impactedItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Status string `json:"status"`
	// ApprovedRevision is the requirement revision the item, or the ancestor named by InheritedFrom, was approved against.
	ApprovedRevision int             `json:"approved_revision"`
	InheritedFrom    string          `json:"inherited_from,omitempty"`
	Stale            bool            `json:"stale"`
	Plans            []impactedPlan  `json:"plans"`
	PlansTruncated   bool            `json:"plans_truncated"`
	Graphs           []impactedGraph `json:"graphs"`
	GraphsTruncated  bool            `json:"graphs_truncated"`
}

type impactedPlan struct {
	Revision int    `json:"revision"`
	Status   string `json:"status"`
	// RequirementRevision is the revision the plan's requirement context was frozen at.
	RequirementRevision int  `json:"requirement_revision"`
	Stale               bool `json:"stale"`
}

type impactedGraph struct {
	ID                   string               `json:"id"`
	Status               string               `json:"status"`
	PlanRevision         int                  `json:"plan_revision"`
	ActiveUnits          []string             `json:"active_units"`
	CandidateSHA         string               `json:"candidate_sha,omitempty"`
	Evidence             []impactedEvidence   `json:"evidence"`
	Obligations          []impactedObligation `json:"obligations"`
	ObligationsTruncated bool                 `json:"obligations_truncated"`
}

type impactedEvidence struct {
	Kind      string `json:"kind"`
	Result    string `json:"result"`
	CommitSHA string `json:"commit_sha"`
}

type impactedObligation struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Criterion string `json:"criterion"`
}

// requirementImpact answers GET /api/v1/stories/{id}/requirements/{requirement}/impact. It changes nothing.
func (store *storyStore) requirementImpact(w http.ResponseWriter, r *http.Request) {
	item, ok := store.visibleStory(w, r, false)
	if !ok {
		return
	}
	store.mu.Lock()
	current, found := store.items[item.ID].requirementByID(strings.ToLower(r.PathValue("requirement")))
	store.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	agreed := current.effective()
	report := requirementImpact{StoryID: item.ID, RequirementID: current.ID, Statement: agreed.Statement,
		PendingRevisions: pendingRevisions(current), Items: []impactedItem{}}
	if agreed.Status == requirementConfirmed {
		report.EffectiveRevision = agreed.Revision
	}
	if store.objectives == nil {
		writeJSON(w, http.StatusOK, report)
		return
	}
	access := accessFor(r)
	for _, delivering := range store.objectives.delivering(item.ID, current.ID) {
		if !store.objectives.visible(access, delivering.item) {
			continue
		}
		if len(report.Items) == maxImpactItems {
			report.ItemsTruncated = true
			break
		}
		// Completed inherited work keeps the revision it was delivered against when its ancestor adopts a newer one (#793).
		pinned := pinnedInheritedRefs(delivering.item, store.objectives.completedPlanRefs(delivering.item.ID))
		if index := slices.IndexFunc(pinned, func(ref requirementRef) bool { return ref.RequirementID == current.ID }); index >= 0 {
			delivering.ref = pinned[index]
		}
		impacted := impactedItem{ID: delivering.item.ID, Kind: delivering.item.Kind, Title: delivering.item.Title,
			Status: delivering.item.Status, ApprovedRevision: delivering.ref.Revision, InheritedFrom: delivering.inheritedFrom,
			Stale: delivering.ref.Revision != agreed.Revision, Plans: []impactedPlan{}, Graphs: []impactedGraph{}}
		if store.objectives.runs != nil && store.objectives.runs.graphs != nil {
			store.objectives.runs.graphs.describeDelivery(access, &impacted, current)
		}
		report.Items = append(report.Items, impacted)
	}
	writeJSON(w, http.StatusOK, report)
}

// pendingRevisions are the revisions after the one in force that a person has not yet decided.
func pendingRevisions(item requirement) []requirementRevision {
	agreed := item.effective()
	start := agreed.Revision
	if agreed.Status != requirementConfirmed {
		start = 0
	}
	pending := []requirementRevision{}
	for _, revision := range item.Revisions[start:] {
		if revision.Status == requirementProposed || revision.Status == requirementConflicting {
			pending = append(pending, revision)
		}
	}
	return pending
}

type deliveringItem struct {
	item          objective
	ref           requirementRef
	inheritedFrom string
}

// delivering returns every work item that delivers the requirement, directly or through an ancestor, ordered by title.
// ponytail: linear scan of every work item with an ancestor walk each; index refs by requirement if products grow large.
func (store *objectiveStore) delivering(storyID, requirementID string) []deliveringItem {
	store.mu.RLock()
	defer store.mu.RUnlock()
	var found []deliveringItem
	for _, item := range store.items {
		refs := deliveredRefs(store.items, item)
		index := slices.IndexFunc(refs, func(ref requirementRef) bool {
			return ref.StoryID == storyID && ref.RequirementID == requirementID
		})
		if index < 0 {
			continue
		}
		inheritedFrom := ""
		if len(item.RequirementRefs) == 0 {
			inheritedFrom = deliveringAncestor(store.items, item)
		}
		found = append(found, deliveringItem{item: item, ref: refs[index], inheritedFrom: inheritedFrom})
	}
	slices.SortFunc(found, func(a, b deliveringItem) int {
		return cmp.Or(strings.Compare(a.item.Title, b.item.Title), strings.Compare(a.item.ID, b.item.ID))
	})
	return found
}

// deliveringAncestor is the ID of the nearest ancestor that carries the refs deliveredRefs returned for item.
func deliveringAncestor(items map[string]objective, item objective) string {
	for depth := 0; len(item.RequirementRefs) == 0 && item.ParentID != "" && depth < maxHierarchyDepth; depth++ {
		parent, exists := items[item.ParentID]
		if !exists {
			return ""
		}
		item = parent
	}
	return item.ID
}

// describeDelivery fills the item's latest plans and their WorkGraphs, hiding those of repositories access may not read.
func (store *workGraphStore) describeDelivery(access requestAccess, impacted *impactedItem, current requirement) {
	inForce := current.effective().Revision
	store.mu.Lock()
	plans := slices.Clone(store.plans[impacted.ID])
	slices.Reverse(plans)
	var graphs []workGraph
	for _, plan := range plans {
		if !access.allows(plan.Repository) {
			continue
		}
		if len(impacted.Plans) == maxImpactPlans {
			impacted.PlansTruncated = true
			break
		}
		// A plan proposed before plans froze revisions is judged as staleRequirementOf judges it.
		frozen, stale := impacted.ApprovedRevision, impacted.Stale || confirmedAfter(current, plan.CreatedAt)
		if index := slices.IndexFunc(plan.RequirementRefs, func(ref requirementRef) bool { return ref.RequirementID == current.ID }); index >= 0 {
			frozen = plan.RequirementRefs[index].Revision
			stale = frozen != inForce
		}
		impacted.Plans = append(impacted.Plans, impactedPlan{Revision: plan.Revision, Status: plan.Status,
			RequirementRevision: frozen, Stale: stale})
		if plan.GraphID == "" {
			continue
		}
		if len(graphs) == maxImpactGraphs {
			impacted.GraphsTruncated = true
			continue
		}
		if graph := store.findGraphLocked(plan.GraphID); graph != nil && access.allows(graph.Repository) {
			graphs = append(graphs, *graph)
		}
	}
	store.mu.Unlock()
	for _, graph := range graphs {
		impacted.Graphs = append(impacted.Graphs, store.describeGraph(graph))
	}
}

// describeGraph reports a graph's running work, its integrated candidate with the evidence recorded on it, and the
// regression obligations it delivered. Called without the graph lock: it reads the run and obligation stores.
func (store *workGraphStore) describeGraph(graph workGraph) impactedGraph {
	described := impactedGraph{ID: graph.ID, Status: graph.Status, PlanRevision: graph.PlanRevision, ActiveUnits: []string{},
		Evidence: []impactedEvidence{}, Obligations: []impactedObligation{}}
	for _, unit := range graph.Units {
		if unit.State == unitQueued || unit.State == unitRunning {
			described.ActiveUnits = append(described.ActiveUnits, unit.Key)
		}
		if unit.Kind != unitIntegrate || len(unit.RunIDs) == 0 {
			continue
		}
		described.CandidateSHA = unit.Candidate
		run, found := store.runs.get(unit.RunIDs[len(unit.RunIDs)-1])
		if !found {
			continue
		}
		// Bounded by maxRunEvidence.
		for _, record := range effectiveEvidence(run.Evidence) {
			described.Evidence = append(described.Evidence, impactedEvidence{Kind: record.Kind, Result: record.Result, CommitSHA: record.CommitSHA})
		}
	}
	if store.objectives.obligations == nil {
		return described
	}
	for _, obligation := range store.objectives.obligations.originatingFrom(graph.ID) {
		if len(described.Obligations) == maxImpactObligations {
			described.ObligationsTruncated = true
			break
		}
		described.Obligations = append(described.Obligations, impactedObligation{ID: obligation.ID, Status: obligation.Status,
			Criterion: obligation.Criterion})
	}
	return described
}
