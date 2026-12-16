package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Backlog states of a leaf work item under a delegation that advances the backlog (#59, #269). They are derived on
// every pass from durable records (items, plans, graphs, deliveries), so a restart loses nothing.
const (
	backlogCompleted = "completed"
	backlogActive    = "active"
	backlogNeedsHand = "needs_person"
	backlogBlocked   = "blocked"
	backlogDeferred  = "deferred"
	backlogEligible  = "eligible"
)

// backlogEntry says where one item stands and why.
type backlogEntry struct {
	ItemID       string `json:"item_id"`
	Title        string `json:"title"`
	Kind         string `json:"kind"`
	ProductID    string `json:"product_id"`
	State        string `json:"state"`
	Reason       string `json:"reason"`
	PlanRevision int    `json:"plan_revision,omitempty"`
	GraphID      string `json:"graph_id,omitempty"`

	delegation *planDelegation
	dueDate    string
	item       objective
	// blockedBy is the unfinished dependency; refusal is the delegating person's proposal error. Both are shown only
	// to callers who may see them (listBacklog).
	blockedBy string
	refusal   string
}

// backlogRetryAfter is how long a refused automatic proposal waits before the next pass tries it again.
const backlogRetryAfter = 5 * time.Minute

// backlogRefusal is the last refused automatic proposal of an item.
type backlogRefusal struct {
	reason string
	at     time.Time
}

// backlogEntries classifies every leaf item whose effective delegation advances the backlog, in priority order: due
// date (undated last), then creation. With productID empty it covers every product.
func (store *workGraphStore) backlogEntries(productID string) []backlogEntry {
	items := store.objectives.snapshot()
	hasChildren := map[string]bool{}
	for _, item := range items {
		hasChildren[item.ParentID] = true
	}
	var entries []backlogEntry
	for _, item := range items {
		if hasChildren[item.ID] || productID != "" && item.ProductID != productID {
			continue
		}
		delegation := store.objectives.effectiveDelegation(item)
		if delegation == nil || !delegation.AdvanceBacklog {
			continue
		}
		entry := backlogEntry{ItemID: item.ID, Title: item.Title, Kind: item.Kind, ProductID: item.ProductID,
			delegation: delegation, dueDate: item.DueDate, item: item}
		store.classifyBacklogEntry(&entry)
		entries = append(entries, entry)
	}
	active := countActiveByDelegation(entries)
	for i := range entries {
		if entries[i].State != backlogEligible {
			continue
		}
		if count := active[delegationKey(entries[i].delegation)]; count >= entries[i].delegation.MaxActiveItems {
			entries[i].State = backlogDeferred
			entries[i].Reason = fmt.Sprintf("the delegation's active-item limit is reached (%d of %d)",
				count, entries[i].delegation.MaxActiveItems)
		}
	}
	slices.SortFunc(entries, func(a, b backlogEntry) int {
		if (a.dueDate == "") != (b.dueDate == "") {
			if a.dueDate == "" {
				return 1 // undated last
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.dueDate, b.dueDate), a.item.CreatedAt.Compare(b.item.CreatedAt),
			cmp.Compare(a.ItemID, b.ItemID))
	})
	return entries
}

func (store *workGraphStore) classifyBacklogEntry(entry *backlogEntry) {
	item, delegation := entry.item, entry.delegation
	if item.Status == "completed" {
		entry.State, entry.Reason = backlogCompleted, "completed"
		if item.Delivery != nil {
			entry.Reason = "delivered by " + item.Delivery.PullRequestURL
		}
		return
	}
	store.mu.Lock()
	plans := store.plans[item.ID]
	var latest objectivePlan
	graphStatus := ""
	if len(plans) > 0 {
		latest = plans[len(plans)-1]
		if graph := store.graphs[latest.GraphID]; graph != nil {
			graphStatus = graph.Status
		}
	}
	refusal := store.backlogRefusals[item.ID]
	store.mu.Unlock()
	if time.Since(refusal.at) >= backlogRetryAfter {
		refusal = backlogRefusal{}
	}
	if len(plans) > 0 {
		entry.PlanRevision, entry.GraphID = latest.Revision, latest.GraphID
		entry.State, entry.Reason = backlogPlannedState(latest, graphStatus)
		return
	}
	// ponytail: walks the product's runs once per unplanned item; count once per product if backlogs grow large.
	monthRuns, runLimitReached := store.monthlyRunLimit(item.ProductID, delegation)
	switch blocker := store.unresolvedDependencyID(item); {
	case blocker != "":
		entry.State, entry.Reason, entry.blockedBy = backlogBlocked, "waits for another work item", blocker
	case delegation.Paused:
		entry.State, entry.Reason = backlogDeferred, "the delegation is paused"
	case len(delegation.RepositoryIDs) != 1:
		// ponytail: one delegated checkout per backlog scope; choose per item if a product needs several.
		entry.State, entry.Reason = backlogDeferred, "the delegation names several checkouts; plan this item by hand"
	case !slices.Contains(delegation.WorkflowIDs, store.backlogWorkflow(item)):
		entry.State, entry.Reason = backlogDeferred, "the item's workflow is not delegated; plan it by hand"
	case refusal.reason != "":
		entry.State, entry.Reason, entry.refusal = backlogDeferred,
			"the last automatic proposal was refused; it is retried after "+backlogRetryAfter.String(), refusal.reason
	case runLimitReached:
		entry.State, entry.Reason = backlogDeferred, fmt.Sprintf("the delegation's monthly run limit is reached (%d of %d)",
			monthRuns, delegation.MaxRunsPerMonth)
	default:
		entry.State, entry.Reason = backlogEligible, "dependencies completed and no plan yet"
	}
}

// backlogPlannedState describes an item that already has a plan. Only unplanned items are proposed automatically, so a
// failed or invalid plan waits for a person instead of looping.
func backlogPlannedState(latest objectivePlan, graphStatus string) (string, string) {
	revision := "plan revision " + strconv.Itoa(latest.Revision)
	switch {
	case latest.Status == planPlanning || latest.Status == planProposed:
		return backlogActive, revision + " is " + latest.Status + " and waits for approval"
	case latest.Status == planApproved && (graphStatus == graphActive || graphStatus == graphBlocked):
		return backlogActive, revision + " is executing (graph " + graphStatus + ")"
	case latest.Status == planApproved && graphStatus == graphCompleted:
		return backlogActive, revision + " completed; waiting for publication and an authorized merge"
	case latest.Status == planApproved && graphStatus == graphFailed:
		return backlogNeedsHand, revision + " failed; recover or re-plan it"
	case latest.Status == planApproved && graphStatus == graphCancelled:
		return backlogNeedsHand, revision + " was cancelled; re-plan it to continue"
	case latest.Status == planInvalid:
		return backlogNeedsHand, revision + " is invalid: " + strings.Join(latest.Problems, "; ")
	}
	return backlogNeedsHand, revision + " is " + cmp.Or(latest.Status, "unknown") + "; plan it again by hand"
}

// delegationKey identifies one delegation across items and passes.
func delegationKey(delegation *planDelegation) string {
	return delegation.DelegatedBy + "@" + delegation.DelegatedAt.String()
}

// advanceBacklog proposes the plan of each eligible item, highest priority first, while its delegation's active-item
// and monthly run limits allow. A proposal goes through the ordinary propose handler as the delegating person, and
// approval stays with approveDelegated. It must be called without store.mu held.
func (store *workGraphStore) advanceBacklog(base requestAccess) {
	if store == nil || store.objectives == nil || (base.enforced && base.policy == nil) || !store.backlogPass.TryLock() {
		return
	}
	defer store.backlogPass.Unlock()
	store.proposeEligible(base, store.backlogEntries(""))
}

// countActiveByDelegation counts active backlog entries per delegation so classification and proposal enforce one rule.
func countActiveByDelegation(entries []backlogEntry) map[string]int {
	active := map[string]int{}
	for _, entry := range entries {
		if entry.State == backlogActive {
			active[delegationKey(entry.delegation)]++
		}
	}
	return active
}

// proposeEligible proposes the eligible entries of one classification snapshot. The monthly run limit is checked
// again before each proposal because runs can start after the snapshot was taken.
func (store *workGraphStore) proposeEligible(base requestAccess, entries []backlogEntry) {
	active := countActiveByDelegation(entries)
	for _, entry := range entries {
		key := delegationKey(entry.delegation)
		if entry.State != backlogEligible || active[key] >= entry.delegation.MaxActiveItems {
			continue
		}
		if _, reached := store.monthlyRunLimit(entry.ProductID, entry.delegation); reached {
			continue
		}
		revision, refusal := store.proposeForBacklog(base, entry)
		store.mu.Lock()
		if refusal != "" {
			if store.backlogRefusals == nil {
				store.backlogRefusals = map[string]backlogRefusal{}
			}
			store.backlogRefusals[entry.ItemID] = backlogRefusal{reason: refusal, at: time.Now()}
		} else {
			delete(store.backlogRefusals, entry.ItemID)
		}
		store.mu.Unlock()
		if refusal == "" {
			active[key]++
			store.markAutoProposed(entry.ItemID, revision, entry.delegation.DelegatedBy)
		}
	}
}

// proposeForBacklog compiles the item's bound workflow on the delegated checkout, returning the new revision or why
// it was refused.
func (store *workGraphStore) proposeForBacklog(base requestAccess, entry backlogEntry) (int, string) {
	body := fmt.Sprintf(`{"project_id":%q}`, entry.delegation.RepositoryIDs[0])
	request := (&http.Request{Method: http.MethodPost, Header: http.Header{"Content-Type": {"application/json"}},
		URL: &url.URL{Path: "/api/v1/objectives/" + entry.ItemID + "/plans"}, Body: io.NopCloser(strings.NewReader(body))})
	request.SetPathValue("id", entry.ItemID)
	request = withRequestAccess(request, base.forUser(entry.delegation.DelegatedBy))
	recorder := &bodyRecorder{statusRecorder: statusRecorder{header: http.Header{}}}
	store.proposePlan(recorder, request)
	if recorder.status != http.StatusCreated {
		return 0, "automatic proposal refused: " + strings.TrimSpace(recorder.body.String())
	}
	// The created revision is the handler's answer, never re-read: a person may propose in between.
	var created struct {
		Revision int `json:"revision"`
	}
	if err := json.Unmarshal([]byte(recorder.body.String()), &created); err != nil || created.Revision < 1 {
		return 0, "automatic proposal returned no revision"
	}
	return created.Revision, ""
}

// backlogWorkflow is the workflow a proposal for the item would compile: its nearest binding, then the product's.
func (store *workGraphStore) backlogWorkflow(item objective) string {
	linked, _ := store.objectives.products.get(item.ProductID)
	return store.objectives.resolveWorkflow(item, linked.DefaultWorkflowID).WorkflowID
}

func (store *workGraphStore) markAutoProposed(itemID string, revision int, by string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	plans := store.plans[itemID]
	if revision < 1 || revision > len(plans) {
		return
	}
	plans[revision-1].AutoProposedBy = by
	if err := store.persistLocked(); err != nil {
		plans[revision-1].AutoProposedBy = ""
	}
}

// listBacklog returns the backlog of a product the caller can see.
func (store *workGraphStore) listBacklog(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	linked, exists := store.objectives.products.get(strings.ToLower(r.PathValue("id")))
	if !exists || !linked.visible(access) {
		http.NotFound(w, r)
		return
	}
	entries := []backlogEntry{}
	for _, entry := range store.backlogEntries(linked.ID) {
		if !store.objectives.visible(access, entry.item) {
			continue
		}
		if dependency, exists := store.objectives.get(entry.blockedBy); exists && store.objectives.visible(access, dependency) {
			entry.Reason = "waits for " + strconv.Quote(dependency.Title)
		}
		// The refusal was produced with the delegating person's rights; only they, or the local operator, read it.
		if entry.refusal != "" && (!access.enforced || access.user == entry.delegation.DelegatedBy) {
			entry.Reason += ": " + entry.refusal
		}
		entries = append(entries, entry)
	}
	writeJSON(w, http.StatusOK, entries)
}

// bodyRecorder keeps an internally called handler's status and its bounded error text.
type bodyRecorder struct {
	statusRecorder
	body strings.Builder
}

func (recorder *bodyRecorder) Write(body []byte) (int, error) {
	if recorder.body.Len() < maxJSONRequestBody {
		recorder.body.Write(body[:min(len(body), maxJSONRequestBody-recorder.body.Len())])
	}
	return recorder.statusRecorder.Write(body)
}

// snapshot returns a copy of every work item.
func (store *objectiveStore) snapshot() []objective {
	store.mu.RLock()
	defer store.mu.RUnlock()
	items := make([]objective, 0, len(store.items))
	for _, item := range store.items {
		items = append(items, item)
	}
	return items
}
