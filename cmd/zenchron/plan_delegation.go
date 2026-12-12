package main

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// planDelegation is a person's explicit delegation of engineering plan approval to Zenchron (#629). Manual approval
// stays the default: without a delegation nothing is approved automatically. A delegation approves only plans that
// fall entirely inside it, under the delegating person's current access, through the ordinary approval path (source
// check, product, dependency, freshness and repository checks). It never approves Objectives or proposals, publishes,
// merges, reviews or accepts anything.
type planDelegation struct {
	DelegatedBy string    `json:"delegated_by"`
	DelegatedAt time.Time `json:"delegated_at"`
	// Paused keeps the delegation recorded but approves nothing.
	Paused bool `json:"paused,omitempty"`
	// WorkflowIDs are the engineering workflows whose compiled plans may be approved; manual and planner-written plans
	// never are.
	WorkflowIDs []string `json:"workflow_ids"`
	// AgentIDs are the agent profiles every unit must use; RepositoryIDs are the product checkouts plans may run on.
	AgentIDs      []string `json:"agent_ids"`
	RepositoryIDs []string `json:"repository_ids"`
	// MaxParallel caps a plan's concurrency; MaxPlansPerItem caps automatic approvals per work item, which bounds
	// re-planning after failures; MaxRunsPerMonth caps the product's agent runs in the current UTC month.
	MaxParallel     int `json:"max_parallel"`
	MaxPlansPerItem int `json:"max_plans_per_item"`
	MaxRunsPerMonth int `json:"max_runs_per_month"`
	// AdvanceBacklog additionally lets Zenchron propose the plan of each eligible unplanned leaf item in scope, in
	// priority order, so approved work advances without a person choosing the next item (#59). MaxActiveItems caps how
	// many items in scope may have a plan in flight at once. Approval still goes through this delegation's limits.
	AdvanceBacklog bool `json:"advance_backlog,omitempty"`
	MaxActiveItems int  `json:"max_active_items,omitempty"`
}

func (delegation planDelegation) problem() error {
	switch {
	case len(delegation.WorkflowIDs) == 0 || len(delegation.WorkflowIDs) > 20 || len(delegation.AgentIDs) == 0 ||
		len(delegation.AgentIDs) > 50 || len(delegation.RepositoryIDs) == 0 || len(delegation.RepositoryIDs) > 50:
		return fmt.Errorf("a delegation names 1 to 20 workflows, 1 to 50 agent profiles and 1 to 50 repositories")
	case delegation.MaxParallel < 1 || delegation.MaxParallel > 20 || delegation.MaxPlansPerItem < 1 ||
		delegation.MaxPlansPerItem > 10 || delegation.MaxRunsPerMonth < 1 || delegation.MaxRunsPerMonth > 10000:
		return fmt.Errorf("max_parallel is 1 to 20, max_plans_per_item 1 to 10 and max_runs_per_month 1 to 10000")
	case delegation.AdvanceBacklog != (delegation.MaxActiveItems > 0) || delegation.MaxActiveItems > 20:
		return fmt.Errorf("advance_backlog needs max_active_items 1 to 20, and max_active_items needs advance_backlog")
	}
	return nil
}

// delegationInput reads and checks a delegation request against the product it applies to. The caller must be a
// local or signed-in person with access to every repository of the product.
func (store *objectiveStore) delegationInput(w http.ResponseWriter, r *http.Request, productID string) (*planDelegation, bool) {
	if !localOrAuthorizedClient(r) {
		http.Error(w, "only a local or signed-in person may delegate plan approval", http.StatusForbidden)
		return nil, false
	}
	access := accessFor(r)
	linked, exists := store.products.get(productID)
	if !exists || !linked.visible(access) || !linked.active() {
		http.Error(w, "delegation needs an active product", http.StatusConflict)
		return nil, false
	}
	if !store.mayAcceptLocked(access, objective{ProductID: productID}) {
		http.Error(w, "delegation needs access to every repository of the product", http.StatusForbidden)
		return nil, false
	}
	if r.Method == http.MethodDelete {
		return nil, true
	}
	var delegation planDelegation
	if !decodeJSONBody(w, r, &delegation) {
		return nil, false
	}
	if err := delegation.problem(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	for _, id := range delegation.RepositoryIDs {
		if !slices.Contains(linked.RepositoryIDs, id) {
			return nil, store.refuse(w, "every delegated repository must belong to the product")
		}
	}
	for _, id := range delegation.WorkflowIDs {
		if !store.products.validWorkflow(id) {
			return nil, store.refuse(w, "every delegated workflow must be a saved engineering workflow")
		}
	}
	if store.runs != nil {
		store.runs.agents.mu.RLock()
		defer store.runs.agents.mu.RUnlock()
		for _, id := range delegation.AgentIDs {
			if _, known := store.runs.agents.items[id]; !known {
				return nil, store.refuse(w, "every delegated agent profile must exist")
			}
		}
	}
	delegation.DelegatedBy, delegation.DelegatedAt = cmp.Or(access.user, localOperator), time.Now().UTC()
	return &delegation, true
}

func (store *objectiveStore) refuse(w http.ResponseWriter, message string) bool {
	http.Error(w, message, http.StatusBadRequest)
	return false
}

// setProductDelegation records (PUT) or revokes (DELETE) a product's plan-approval delegation.
func (store *objectiveStore) setProductDelegation(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	delegation, ok := store.delegationInput(w, r, id)
	if !ok {
		return
	}
	products := store.products
	products.mu.Lock()
	defer products.mu.Unlock()
	current, exists := products.items[id]
	if !exists {
		http.NotFound(w, r)
		return
	}
	previous := current
	current.Delegation, current.UpdatedAt = delegation, time.Now().UTC()
	products.items[id] = current
	if err := products.persistLocked(); err != nil {
		products.items[id] = previous
		http.Error(w, "could not persist the delegation", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"delegation": current.Delegation})
}

// setObjectiveDelegation records (PUT) or revokes (DELETE) a work item's own delegation, which replaces the
// product's for the item and its descendants.
func (store *objectiveStore) setObjectiveDelegation(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.get(id)
	if !exists || !store.visible(accessFor(r), item) {
		http.NotFound(w, r)
		return
	}
	delegation, ok := store.delegationInput(w, r, item.ProductID)
	if !ok {
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	current := store.items[id]
	previous := current
	current.Delegation, current.UpdatedAt = delegation, time.Now().UTC()
	store.items[id] = current
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		http.Error(w, "could not persist the delegation", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, current)
}

// effectiveDelegation is the nearest delegation on the item or its ancestors, then the product's, or nil.
func (store *objectiveStore) effectiveDelegation(item objective) *planDelegation {
	for current, depth := item, 0; depth <= maxHierarchyDepth; depth++ {
		if current.Delegation != nil {
			return current.Delegation
		}
		parent, exists := store.get(current.ParentID)
		if current.ParentID == "" || !exists {
			break
		}
		current = parent
	}
	if linked, exists := store.products.get(item.ProductID); exists && linked.Delegation != nil {
		return linked.Delegation
	}
	return nil
}

// delegatedRefusal says why a proposed plan falls outside its delegation, or "" when it may be approved. Every unknown
// or missing value fails closed.
func delegatedRefusal(delegation *planDelegation, plan objectivePlan, approvedBefore int) string {
	switch {
	case delegation == nil || delegation.Paused:
		return "no active delegation"
	case plan.ObjectiveRevision == 0:
		return "the plan predates revision binding and must be proposed again"
	case plan.WorkflowID == "" || !slices.Contains(delegation.WorkflowIDs, plan.WorkflowID):
		return "the plan was not compiled from a delegated workflow"
	case !slices.Contains(delegation.RepositoryIDs, plan.ProjectID):
		return "the plan's checkout is not delegated"
	case plan.MaxParallel < 1 || plan.MaxParallel > delegation.MaxParallel:
		return "the plan's concurrency exceeds the delegation"
	case approvedBefore >= delegation.MaxPlansPerItem:
		return "the item reached its automatic approval limit"
	}
	for _, unit := range plan.Units {
		if unit.AgentID != "" && !slices.Contains(delegation.AgentIDs, unit.AgentID) {
			return "a unit uses an agent profile outside the delegation"
		}
	}
	return ""
}

// approveDelegated approves eligible proposed plans through the ordinary approval handler, acting as the delegating
// person with their current rights (base.forUser). The source check runs as for any approval: a first pass queues
// it, a later pass approves once origin is verified. It must be called without store.mu held.
func (store *workGraphStore) approveDelegated(base requestAccess) {
	// Without the access policy the delegating person's rights cannot be established: approve nothing.
	if store == nil || store.objectives == nil || (base.enforced && base.policy == nil) {
		return
	}
	type candidate struct {
		plan           objectivePlan
		approvedBefore int
	}
	var candidates []candidate
	store.mu.Lock()
	for _, plans := range store.plans {
		if len(plans) == 0 || plans[len(plans)-1].Status != planProposed {
			continue
		}
		automatic := 0
		for _, plan := range plans {
			if plan.AutoApprovedBy != "" {
				automatic++
			}
		}
		candidates = append(candidates, candidate{plans[len(plans)-1], automatic})
	}
	store.mu.Unlock()
	for _, next := range candidates {
		item, exists := store.objectives.get(next.plan.ObjectiveID)
		if !exists {
			continue
		}
		delegation := store.objectives.effectiveDelegation(item)
		if delegatedRefusal(delegation, next.plan, next.approvedBefore) != "" {
			continue
		}
		if _, reached := store.monthlyRunLimit(item.ProductID, delegation); reached {
			continue
		}
		if store.objectives.staleRequirementUnlocked(item) != "" {
			continue
		}
		request := (&http.Request{Method: http.MethodPost, Header: http.Header{},
			URL: &url.URL{Path: "/api/v1/objectives/" + item.ID + "/plans/" + strconv.Itoa(next.plan.Revision) + "/approve"}})
		request.SetPathValue("id", item.ID)
		request.SetPathValue("revision", strconv.Itoa(next.plan.Revision))
		request = withRequestAccess(request, base.forUser(delegation.DelegatedBy))
		recorder := &statusRecorder{header: http.Header{}}
		store.approvePlan(recorder, request)
		if recorder.status == http.StatusCreated {
			store.markAutoApproved(item.ID, next.plan.Revision, delegation.DelegatedBy)
		}
	}
}

func (store *workGraphStore) markAutoApproved(itemID string, revision int, by string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	plans := store.plans[itemID]
	if revision < 1 || revision > len(plans) {
		return
	}
	plans[revision-1].AutoApprovedBy = by
	if err := store.persistLocked(); err != nil {
		plans[revision-1].AutoApprovedBy = ""
	}
}

// monthlyRunLimit returns the product's runs this month and whether they reach the delegation's monthly limit; it is
// the one place that rule is decided.
func (store *workGraphStore) monthlyRunLimit(productID string, delegation *planDelegation) (int, bool) {
	runs := store.monthRunsOfProduct(productID)
	return runs, runs >= delegation.MaxRunsPerMonth
}

// monthRunsOfProduct counts agent runs of the product's WorkGraphs created in the current UTC month.
func (store *workGraphStore) monthRunsOfProduct(productID string) int {
	return len(store.productRunsThisMonth(productID))
}

// productRunsThisMonth returns the usage records of the product's WorkGraph runs created in the current UTC month, live
// and archived (#744), each once.
func (store *workGraphStore) productRunsThisMonth(productID string) []archivedRun {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.productRunsThisMonthLocked(productID)
}

// productRunsThisMonthLocked is productRunsThisMonth for a caller holding store.mu; it takes the run lock after it.
func (store *workGraphStore) productRunsThisMonthLocked(productID string) []archivedRun {
	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	graphIDs := map[string]bool{}
	for itemID, plans := range store.plans {
		item, _ := store.objectives.get(itemID)
		if item.ProductID != productID {
			continue
		}
		for _, plan := range plans {
			if plan.GraphID != "" {
				graphIDs[plan.GraphID] = true
			}
		}
	}
	var runs []archivedRun
	store.runs.mu.Lock()
	defer store.runs.mu.Unlock()
	for _, run := range store.runs.items {
		if graphIDs[run.GraphID] && !run.CreatedAt.Before(monthStart) {
			runs = append(runs, archivedRun{GraphID: run.GraphID, CreatedAt: run.CreatedAt, Usage: run.totalUsage()})
		}
	}
	// Archived runs still count against the delegation's monthly budget (#744).
	for id, entry := range store.runs.archived {
		if _, live := store.runs.items[id]; !live && graphIDs[entry.GraphID] && !entry.CreatedAt.Before(monthStart) {
			runs = append(runs, entry)
		}
	}
	return runs
}

// statusRecorder keeps the status of an internally called handler; the body is not needed.
type statusRecorder struct {
	header http.Header
	status int
}

func (recorder *statusRecorder) Header() http.Header { return recorder.header }
func (recorder *statusRecorder) Write(body []byte) (int, error) {
	if recorder.status == 0 {
		recorder.status = http.StatusOK
	}
	return len(body), nil
}
func (recorder *statusRecorder) WriteHeader(status int) { recorder.status = status }
