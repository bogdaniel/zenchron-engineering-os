package main

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type objective struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Owner       string    `json:"owner"`
	Product     string    `json:"product"`
	ProductID   string    `json:"product_id,omitempty"`
	Status      string    `json:"status"`
	Progress    int       `json:"progress"`
	DueDate     string    `json:"due_date"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// CreatedBy is the GitHub login that created the objective under an access policy.
	CreatedBy string `json:"created_by,omitempty"`
	// Kind is objective, task or subtask; ParentID is the single structural parent (#620).
	Kind     string `json:"kind"`
	ParentID string `json:"parent_id,omitempty"`
	// Revision increments on every write; PATCH with expected_revision rejects stale edits.
	Revision int `json:"revision"`
	// DependsOn lists work items in the same product that must finish first; independent of hierarchy.
	DependsOn []string `json:"depends_on,omitempty"`
	// Related links work items of the same product that inform each other without ordering delivery (#620, #624).
	Related []string `json:"related,omitempty"`
	// WorkflowID binds a reusable workflow to this item and, unless overridden, its descendants (#626).
	WorkflowID string `json:"workflow_id,omitempty"`
	// WorkflowHistory records every change of WorkflowID, oldest first; entries are only appended (#626).
	WorkflowHistory []workflowBindingChange `json:"workflow_history,omitempty"`
	// Decompositions are the AI passes that broke this Objective into Tasks (#627); DecomposedByRun names the pass
	// run that created this item.
	Decompositions  []decompositionPass `json:"decompositions,omitempty"`
	DecomposedByRun string              `json:"decomposed_by_run,omitempty"`
	// GitHubIssue is the issue that tracks this item in a product repository (#628).
	GitHubIssue *gitHubIssueLink `json:"github_issue,omitempty"`
	// Acceptance is a person's acceptance after delivery (#630); leaving completed clears it.
	Acceptance *objectiveAcceptance `json:"acceptance,omitempty"`
	// AdmittedRun is the finished run whose candidate this item's plan should admit instead of regenerating (#723).
	AdmittedRun string `json:"admitted_run,omitempty"`
	// Delivery is the governed merge that delivered this scope (#721); a scope change clears it.
	Delivery *objectiveDelivery `json:"delivery,omitempty"`
	// ScopeRevision is the revision of the last scope change (title, description, parent, product or dependencies);
	// only WorkGraphs planned at or after it are delivery evidence for the current scope. Zero means never changed.
	ScopeRevision int `json:"scope_revision,omitempty"`
	// Delegation replaces the product's plan-approval delegation for this item and its descendants (#629).
	Delegation *planDelegation `json:"delegation,omitempty"`
	// AcceptanceChecks are advisory AI reviews against the acceptance criteria; they never accept by themselves.
	AcceptanceChecks []acceptanceCheck `json:"acceptance_checks,omitempty"`
	// RequirementRefs pin the story requirement revisions an approved proposal delivered (#623).
	// Proposal is the receipt of the approved proposal revision that created this item, if any (#623).
	Proposal        *proposalReceipt `json:"proposal,omitempty"`
	RequirementRefs []requirementRef `json:"requirement_refs,omitempty"`
	// Contributions are receipts of proposals from other Stories approved into this item (#623). They let an approval
	// interrupted after this write be finished, as Proposal does for a created item.
	Contributions []contributionReceipt `json:"contributions,omitempty"`
}

type contributionReceipt struct {
	StoryID    string `json:"story_id"`
	ProposalID string `json:"proposal_id"`
	Revision   int    `json:"revision"`
	By         string `json:"by"`
}

type requirementRef struct {
	StoryID       string `json:"story_id"`
	RequirementID string `json:"requirement_id"`
	Revision      int    `json:"revision"`
}

// visible reports whether the caller may see and edit an objective. An objective follows its product;
// one without a product belongs to its creator and to administrators.
func (store *objectiveStore) visible(access requestAccess, item objective) bool {
	if product, exists := store.products.get(item.ProductID); item.ProductID != "" && exists {
		return product.visible(access)
	}
	return access.owns(item.CreatedBy)
}

type objectiveStore struct {
	mu       sync.RWMutex
	items    map[string]objective
	path     string
	products *productStore
	// runs queues decomposition passes; nil in stores that never dispatch.
	runs *agentRunStore
	// issueInFlight marks GitHub issue creations running in this process; it is not persisted.
	issueInFlight map[string]bool
	// obligations are the products' regression obligations (#734).
	obligations *regressionStore
}

func newObjectiveStore(products *productStore) *objectiveStore {
	// An in-memory obligation store reads no file, so it cannot fail.
	return &objectiveStore{items: make(map[string]objective), products: products,
		obligations: &regressionStore{items: map[string]regressionObligation{}}}
}

func openObjectiveStore(path string, products *productStore) (*objectiveStore, error) {
	store := newObjectiveStore(products)
	store.path = path
	obligations, err := openRegressionStore(filepath.Join(filepath.Dir(path), "regression-obligations.json"))
	if err != nil {
		return nil, err
	}
	store.obligations = obligations
	var state struct {
		Version int                  `json:"version"`
		Items   map[string]objective `json:"items"`
	}
	exists, err := loadStateFile(path, &state)
	if err != nil {
		return nil, fmt.Errorf("load objectives: %w", err)
	}
	if !exists {
		return store, nil
	}
	if state.Version != stateFileVersion || state.Items == nil {
		return nil, fmt.Errorf("load objectives: unsupported or invalid state")
	}
	for id, item := range state.Items {
		item = migrateLegacyObjective(item)
		state.Items[id] = item
		if id != item.ID || !validStoredObjective(item) {
			return nil, fmt.Errorf("load objectives: invalid record %q", id)
		}
		if item.ProductID != "" {
			if _, exists := products.get(item.ProductID); !exists {
				return nil, fmt.Errorf("load objectives: product %q does not exist", item.ProductID)
			}
		}
	}
	for id, item := range state.Items {
		for _, dependency := range item.DependsOn {
			if other, ok := state.Items[dependency]; !ok || dependency == id || other.ProductID != item.ProductID {
				return nil, fmt.Errorf("load objectives: invalid dependency for %q", id)
			}
		}
		for _, related := range item.Related {
			if other, ok := state.Items[related]; !ok || related == id || other.ProductID != item.ProductID {
				return nil, fmt.Errorf("load objectives: invalid related item for %q", id)
			}
		}
	}
	if err := hierarchyProblem(state.Items); err != nil {
		return nil, fmt.Errorf("load objectives: %w", err)
	}
	if deliveryCycle(state.Items) {
		return nil, fmt.Errorf("load objectives: dependencies and hierarchy form a delivery cycle")
	}
	store.items = state.Items
	return store, nil
}

func (store *objectiveStore) get(id string) (objective, bool) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	item, exists := store.items[id]
	return item, exists
}

// ofProduct returns the objectives linked to a product.
func (store *objectiveStore) ofProduct(productID string) []objective {
	store.mu.RLock()
	defer store.mu.RUnlock()
	var items []objective
	for _, item := range store.items {
		if item.ProductID == productID {
			items = append(items, item)
		}
	}
	return items
}

func (store *objectiveStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	return writeStateFile(store.path, struct {
		Version int                  `json:"version"`
		Items   map[string]objective `json:"items"`
	}{stateFileVersion, store.items})
}

func validStoredObjective(item objective) bool {
	id, err := hex.DecodeString(item.ID)
	if err != nil || len(id) != 16 || item.ID != strings.ToLower(item.ID) ||
		strings.TrimSpace(item.Title) == "" || len(item.Title) > 200 ||
		len(item.Description) > 5000 || len(item.Owner) > 128 || len(item.Product) > 100 ||
		(item.ProductID != "" && !validProductID(item.ProductID)) ||
		len(item.RequirementRefs) > maxProposalRequirements || len(item.Contributions) > maxProposalRequirements ||
		!validObjectiveStatus(item.Status) || !validWorkItemKind(item.Kind) || item.Revision < 1 ||
		(item.ParentID != "" && !validProductID(item.ParentID)) || item.ParentID == item.ID || len(item.WorkflowID) > 100 || item.Progress < 0 || item.Progress > 100 ||
		(item.Status == "completed" && item.Progress != 100) || item.CreatedAt.IsZero() || item.UpdatedAt.IsZero() {
		return false
	}
	if item.DueDate != "" {
		if _, err := time.Parse("2006-01-02", item.DueDate); err != nil {
			return false
		}
	}
	for _, pass := range item.Decompositions {
		deciding := pass.Status == decisionWaiting || pass.Status == decisionDecided
		if !slices.Contains([]string{"running", "admitted", "proposed", "approved", "failed", decisionWaiting, decisionDecided}, pass.Status) ||
			deciding != (pass.Decision != nil) {
			return false
		}
	}
	return true
}

// objectiveListItem is the list response: the stored record plus state derived on read and never persisted.
type objectiveListItem struct {
	objective
	// BlockedBy lists the DependsOn items that are not completed (#624).
	BlockedBy []string `json:"blocked_by"`
}

// blockedByLocked lists item's dependencies that are not completed. The caller holds store.mu.
func (store *objectiveStore) blockedByLocked(item objective) []string {
	blocked := []string{}
	for _, id := range item.DependsOn {
		if store.items[id].Status != "completed" {
			blocked = append(blocked, id)
		}
	}
	return blocked
}

func (store *objectiveStore) list(w http.ResponseWriter, r *http.Request) {
	store.admitDecompositions()
	store.admitAcceptanceChecks()
	access := accessFor(r)
	store.mu.RLock()
	items := make([]objectiveListItem, 0, len(store.items))
	for _, item := range store.items {
		if store.visible(access, item) {
			items = append(items, objectiveListItem{objective: item, BlockedBy: store.blockedByLocked(item)})
		}
	}
	store.mu.RUnlock()
	for i := range items {
		if product, exists := store.products.get(items[i].ProductID); items[i].ProductID != "" && exists {
			items[i].Product = product.Name
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	writeJSON(w, http.StatusOK, items)
}

func (store *objectiveStore) create(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Owner       string   `json:"owner"`
		Product     string   `json:"product"`
		ProductID   string   `json:"product_id"`
		DueDate     string   `json:"due_date"`
		Kind        string   `json:"kind"`
		ParentID    string   `json:"parent_id"`
		DependsOn   []string `json:"depends_on"`
		Related     []string `json:"related"`
		WorkflowID  string   `json:"workflow_id"`
		AsDelegate  string   `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if input.Kind == "" {
		input.Kind = kindObjective
	}
	input.ParentID = strings.ToLower(strings.TrimSpace(input.ParentID))
	if input.WorkflowID = strings.TrimSpace(input.WorkflowID); input.WorkflowID != "" && !store.products.validWorkflow(input.WorkflowID) {
		http.Error(w, "workflow_id does not identify a saved workflow", http.StatusBadRequest)
		return
	}
	if !validWorkItemKind(input.Kind) || (input.ParentID != "" && !validProductID(input.ParentID)) {
		http.Error(w, "kind must be objective, task or subtask and parent_id a 32-character hexadecimal id", http.StatusBadRequest)
		return
	}
	input.Title = strings.TrimSpace(input.Title)
	input.Description = strings.TrimSpace(input.Description)
	input.Owner = strings.TrimSpace(input.Owner)
	input.Product = strings.TrimSpace(input.Product)
	input.ProductID = strings.ToLower(strings.TrimSpace(input.ProductID))
	if input.Title == "" || len(input.Title) > 200 {
		http.Error(w, "title must be between 1 and 200 bytes", http.StatusBadRequest)
		return
	}
	if len(input.Description) > 5000 || len(input.Owner) > 128 || len(input.Product) > 100 {
		http.Error(w, "objective field exceeds its maximum length", http.StatusBadRequest)
		return
	}
	if input.DueDate != "" {
		if _, err := time.Parse("2006-01-02", input.DueDate); err != nil {
			http.Error(w, "due_date must use YYYY-MM-DD format", http.StatusBadRequest)
			return
		}
	}
	if input.ProductID != "" {
		if !validProductID(input.ProductID) {
			http.Error(w, "product_id must be a 32-character hexadecimal id", http.StatusBadRequest)
			return
		}
		product, exists := store.products.get(input.ProductID)
		if !exists || !product.visible(accessFor(r)) || !product.active() {
			http.Error(w, "product_id does not identify a saved product", http.StatusBadRequest)
			return
		}
		input.Product = product.Name
	}
	delegate, ok := store.products.delegateActor(w, r, input.AsDelegate, input.ProductID)
	if !ok {
		return
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		http.Error(w, "could not create objective id", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	item := objective{
		ID: hex.EncodeToString(idBytes), Title: input.Title, Description: input.Description,
		Owner: input.Owner, Product: input.Product, ProductID: input.ProductID,
		Status: "in_progress", DueDate: input.DueDate,
		CreatedAt: now, UpdatedAt: now, CreatedBy: cmp.Or(delegate, accessFor(r).user),
		Kind: input.Kind, ParentID: input.ParentID, Revision: 1, DependsOn: input.DependsOn, Related: input.Related,
		WorkflowID: strings.TrimSpace(input.WorkflowID),
	}
	store.recordBindingChange(&item, "", item.CreatedBy, now)
	item, status, err := store.insert(accessFor(r), item)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

// insert validates and persists a new work item; on failure it returns the HTTP status and reason.
func (store *objectiveStore) insert(access requestAccess, item objective) (objective, int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	// IDs are never reused: an approval whose receipt does not match an existing item must not overwrite it.
	if _, taken := store.items[item.ID]; taken {
		return objective{}, http.StatusConflict, fmt.Errorf("a work item with this id already exists; reload the story")
	}
	// Recheck under the objective lock: archive also takes this lock to inspect linked objectives
	// and the product state can have changed since validation by the caller.
	if item.ProductID != "" {
		linked, exists := store.products.get(item.ProductID)
		if !exists || !linked.visible(access) || !linked.active() {
			return objective{}, http.StatusBadRequest, fmt.Errorf("product_id does not identify a saved product")
		}
		item.Product = linked.Name
	}
	if err := store.checkPlacementLocked(access, item); err != nil {
		return objective{}, http.StatusBadRequest, err
	}
	snapshot := maps.Clone(store.items)
	store.items[item.ID] = item
	store.invalidateAncestorsLocked(item.ParentID)
	if err := store.persistLocked(); err != nil {
		store.items = snapshot
		return objective{}, http.StatusInternalServerError, fmt.Errorf("could not persist objective")
	}
	return item, 0, nil
}

// contribute adds an approved proposal's pinned requirements to an existing work item of the same product and kind, so
// several Stories can feed one Objective (#623), and records the proposal's receipt there. New or re-pinned requirements
// are a scope change: acceptance and delivery evidence of the old scope are cleared and ancestors lose their acceptance,
// as in update. Unlike an edit of title or description, they also reopen a completed item: they are scope nobody has
// delivered yet. A requirement already pinned at the same revision is kept once, so a retry changes nothing.
func (store *objectiveStore) contribute(access requestAccess, id, kind, productID string, receipt contributionReceipt,
	refs []requirementRef) (objective, int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[id]
	switch {
	case !exists || !store.visible(access, item):
		return objective{}, http.StatusNotFound, fmt.Errorf("objective_id does not identify a work item you can see")
	case item.ProductID != productID:
		return objective{}, http.StatusBadRequest, fmt.Errorf("the work item belongs to another product")
	case item.Kind != kind:
		return objective{}, http.StatusBadRequest, fmt.Errorf("a %s proposal can only be added to a %s", kind, kind)
	case item.Status == "cancelled":
		return objective{}, http.StatusConflict, fmt.Errorf("the work item is cancelled; choose another or create a new one")
	}
	item.RequirementRefs = slices.Clone(item.RequirementRefs)
	scopeChanged := false
	for _, ref := range refs {
		index := slices.IndexFunc(item.RequirementRefs, func(held requirementRef) bool {
			return held.StoryID == ref.StoryID && held.RequirementID == ref.RequirementID
		})
		switch {
		case index < 0:
			item.RequirementRefs = append(item.RequirementRefs, ref)
			scopeChanged = true
		case item.RequirementRefs[index].Revision != ref.Revision:
			item.RequirementRefs[index] = ref
			scopeChanged = true
		}
	}
	recorded := slices.ContainsFunc(item.Contributions, func(held contributionReceipt) bool {
		return held.StoryID == receipt.StoryID && held.ProposalID == receipt.ProposalID && held.Revision == receipt.Revision
	})
	if !scopeChanged && recorded {
		return item, 0, nil
	}
	// One bound serves both: an item takes at most maxProposalRequirements requirements, and each contribution adds or
	// re-pins at least one, so a full item has no room for a further contribution either.
	if len(item.RequirementRefs) > maxProposalRequirements || len(item.Contributions) >= maxProposalRequirements {
		return objective{}, http.StatusConflict, fmt.Errorf("the work item would carry more than %d requirements or contributions", maxProposalRequirements)
	}
	if !recorded {
		item.Contributions = append(slices.Clone(item.Contributions), receipt)
	}
	snapshot := maps.Clone(store.items)
	if scopeChanged {
		if item.Status == "completed" {
			item.Status, item.Progress = "in_progress", 0
		}
		item.Acceptance, item.Delivery = nil, nil
	}
	item.Revision++
	if scopeChanged {
		item.ScopeRevision = item.Revision
	}
	item.UpdatedAt = time.Now().UTC()
	store.items[id] = item
	if scopeChanged {
		store.invalidateAncestorsLocked(item.ParentID)
	}
	if err := store.persistLocked(); err != nil {
		store.items = snapshot
		return objective{}, http.StatusInternalServerError, fmt.Errorf("could not persist objective")
	}
	return item, 0, nil
}

// deliveredRunIDs names the runs whose merge is recorded as a work item's delivery.
func (store *objectiveStore) deliveredRunIDs() map[string]bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	delivered := map[string]bool{}
	for _, item := range store.items {
		if item.Delivery != nil {
			delivered[item.Delivery.RunID] = true
		}
	}
	return delivered
}

// contributionTo finds the work item a proposal revision was approved into, with who approved it.
// ponytail: scans every item; index receipts by proposal if products hold thousands of items.
func (store *objectiveStore) contributionTo(storyID, proposalID string, revision int) (string, string, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for id, item := range store.items {
		for _, receipt := range item.Contributions {
			if receipt.StoryID == storyID && receipt.ProposalID == proposalID && receipt.Revision == revision {
				return id, receipt.By, true
			}
		}
	}
	return "", "", false
}

func (store *objectiveStore) update(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Title       *string   `json:"title"`
		Description *string   `json:"description"`
		Owner       *string   `json:"owner"`
		DueDate     *string   `json:"due_date"`
		Status      *string   `json:"status"`
		Progress    *int      `json:"progress"`
		ProductID   *string   `json:"product_id"`
		ParentID    *string   `json:"parent_id"`
		DependsOn   *[]string `json:"depends_on"`
		Related     *[]string `json:"related"`
		WorkflowID  *string   `json:"workflow_id"`
		// ExpectedRevision, when sent, must equal the stored revision or the edit is rejected as stale.
		ExpectedRevision *int `json:"expected_revision"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if input.Title == nil && input.Description == nil && input.Owner == nil && input.DueDate == nil &&
		input.Status == nil && input.Progress == nil && input.ProductID == nil && input.ParentID == nil && input.DependsOn == nil && input.Related == nil &&
		input.WorkflowID == nil {
		http.Error(w, "at least one objective field is required", http.StatusBadRequest)
		return
	}
	if input.Title != nil {
		*input.Title = strings.TrimSpace(*input.Title)
		if *input.Title == "" || len(*input.Title) > 200 {
			http.Error(w, "title must be between 1 and 200 bytes", http.StatusBadRequest)
			return
		}
	}
	if input.Description != nil {
		*input.Description = strings.TrimSpace(*input.Description)
		if len(*input.Description) > 5000 {
			http.Error(w, "description exceeds its maximum length", http.StatusBadRequest)
			return
		}
	}
	if input.Owner != nil {
		*input.Owner = strings.TrimSpace(*input.Owner)
		if len(*input.Owner) > 128 {
			http.Error(w, "owner exceeds its maximum length", http.StatusBadRequest)
			return
		}
	}
	if input.DueDate != nil && *input.DueDate != "" {
		if _, err := time.Parse("2006-01-02", *input.DueDate); err != nil {
			http.Error(w, "due_date must use YYYY-MM-DD format", http.StatusBadRequest)
			return
		}
	}
	if input.Status != nil && !validObjectiveStatus(*input.Status) {
		http.Error(w, "invalid objective status", http.StatusBadRequest)
		return
	}
	if input.Progress != nil && (*input.Progress < 0 || *input.Progress > 100) {
		http.Error(w, "progress must be between 0 and 100", http.StatusBadRequest)
		return
	}
	var linkedProduct product
	if input.ProductID != nil {
		*input.ProductID = strings.ToLower(strings.TrimSpace(*input.ProductID))
	}
	if input.ProductID != nil && *input.ProductID != "" {
		if !validProductID(*input.ProductID) {
			http.Error(w, "product_id must be empty or a 32-character hexadecimal id", http.StatusBadRequest)
			return
		}
	}
	id := strings.ToLower(r.PathValue("id"))
	if decoded, err := hex.DecodeString(id); err != nil || len(decoded) != 16 {
		http.Error(w, "objective id must be 32 hexadecimal characters", http.StatusBadRequest)
		return
	}
	store.mu.Lock()
	item, exists := store.items[id]
	// An objective the caller may not see is reported exactly like one that does not exist.
	if !exists || !store.visible(accessFor(r), item) {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	// Existing objective links survive archival for history and harmless metadata edits,
	// but no objective may acquire a NEW link to an archived product.
	if input.ProductID != nil && *input.ProductID != "" {
		var productExists bool
		linkedProduct, productExists = store.products.get(*input.ProductID)
		if !productExists || !linkedProduct.visible(accessFor(r)) ||
			(*input.ProductID != item.ProductID && !linkedProduct.active()) {
			store.mu.Unlock()
			http.Error(w, "product_id does not identify a saved product", http.StatusBadRequest)
			return
		}
	}
	if input.ExpectedRevision != nil && *input.ExpectedRevision != item.Revision {
		store.mu.Unlock()
		http.Error(w, "objective changed since it was read; reload and retry", http.StatusConflict)
		return
	}
	previous := item
	if input.Title != nil {
		item.Title = *input.Title
	}
	if input.Description != nil {
		item.Description = *input.Description
	}
	if input.Owner != nil {
		item.Owner = *input.Owner
	}
	if input.DueDate != nil {
		item.DueDate = *input.DueDate
	}
	if input.Status != nil {
		item.Status = *input.Status
	}
	if input.Progress != nil {
		item.Progress = *input.Progress
	}
	if input.ProductID != nil {
		item.ProductID = *input.ProductID
		item.Product = linkedProduct.Name
	}
	if input.ParentID != nil {
		item.ParentID = strings.ToLower(strings.TrimSpace(*input.ParentID))
	}
	if input.Related != nil {
		item.Related = *input.Related
	}
	if input.DependsOn != nil {
		item.DependsOn = *input.DependsOn
	}
	if input.WorkflowID != nil {
		item.WorkflowID = strings.TrimSpace(*input.WorkflowID)
		// A new binding must name a saved workflow; an existing binding is re-checked when a plan is proposed.
		if item.WorkflowID != "" && item.WorkflowID != previous.WorkflowID && !store.products.validWorkflow(item.WorkflowID) {
			store.mu.Unlock()
			http.Error(w, "workflow_id does not identify a saved workflow", http.StatusBadRequest)
			return
		}
	}
	if err := store.checkPlacementLocked(accessFor(r), item); err != nil {
		store.mu.Unlock()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if item.ProductID != previous.ProductID && store.hasRelationOutsideProductLocked(id, item.ProductID) {
		store.mu.Unlock()
		http.Error(w, "move child, dependent and related work items before changing the product", http.StatusBadRequest)
		return
	}
	if item.Status == "completed" && previous.Status != "completed" {
		if open := store.openDescendantLocked(id, 0); open != "" {
			store.mu.Unlock()
			http.Error(w, "complete "+open+" before completing its parent", http.StatusConflict)
			return
		}
	}
	if item.Status == "completed" {
		item.Progress = 100
	}
	// Acceptance applies to the exact scope that was accepted; leaving completed or changing scope clears it, and a
	// changed descendant clears it on every ancestor.
	scopeChanged := item.Title != previous.Title || item.Description != previous.Description || item.ParentID != previous.ParentID ||
		item.ProductID != previous.ProductID || !slices.Equal(item.DependsOn, previous.DependsOn)
	if item.Status != "completed" || scopeChanged {
		item.Acceptance = nil
	}
	if scopeChanged {
		item.Delivery = nil
	}
	snapshot := maps.Clone(store.items)
	item.Revision++
	if scopeChanged {
		item.ScopeRevision = item.Revision
	}
	item.UpdatedAt = time.Now().UTC()
	store.recordBindingChange(&item, previous.WorkflowID, accessFor(r).user, item.UpdatedAt)
	store.items[id] = item
	if scopeChanged || item.Status != previous.Status {
		store.invalidateAncestorsLocked(previous.ParentID)
		store.invalidateAncestorsLocked(item.ParentID)
	}
	if err := store.persistLocked(); err != nil {
		store.items = snapshot
		store.items[id] = previous
		store.mu.Unlock()
		http.Error(w, "could not persist objective", http.StatusInternalServerError)
		return
	}
	store.mu.Unlock()
	writeJSON(w, http.StatusOK, item)
}

func validProductID(id string) bool {
	decoded, err := hex.DecodeString(id)
	return err == nil && len(decoded) == 16 && id == strings.ToLower(id)
}

func validObjectiveStatus(status string) bool {
	switch status {
	case "on_track", "at_risk", "blocked", "in_progress", "completed":
		return true
	default:
		return false
	}
}
