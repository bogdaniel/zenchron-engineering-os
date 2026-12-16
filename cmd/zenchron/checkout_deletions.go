package main

import (
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Checkout deletion (#540) removes the local checkout of a removed (archived) product, only when the owner confirms
// by typing the checkout's name. The control plane checks the product and the checkout's use, saves the request,
// and sends it once per attempt to the checkout's worker through the heartbeat reply. The worker deletes only a
// clean checkout with nothing unpushed. It never touches GitHub; the product and its history stay archived.
const (
	checkoutDeletionPending  = "pending"
	checkoutDeletionSent     = "deleting"
	checkoutDeletionDeleted  = "deleted"
	checkoutDeletionRefused  = "refused"
	maxCheckoutDeletions     = 200
	checkoutDeletionStateKey = "checkout deletions"
)

type checkoutDeletion struct {
	ID          string `json:"id"`
	ProductID   string `json:"product_id"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	WorkerID    string `json:"worker_id"`
	WorkerName  string `json:"worker_name"`
	// Remote and Head identify the confirmed checkout; the worker refuses a folder whose origin or commit changed.
	Remote    string    `json:"remote"`
	Head      string    `json:"head"`
	State     string    `json:"state"`
	AttemptID string    `json:"attempt_id,omitempty"`
	Error     string    `json:"error,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type checkoutDeletionStore struct {
	mu       sync.Mutex
	items    map[string]checkoutDeletion
	path     string
	products *productStore
	// onlineProject and activeRun are set when the store is wired to the worker registry and run store.
	onlineProject func(id string) (projectRecord, bool)
	activeRun     func(projectID string) bool
	// reserved holds the projects of pending and in-flight deletions. It is read without mu by product links and
	// restores, which refuse a reserved project; see productStore.reservedForDeletion.
	reserved sync.Map
}

const checkoutDeletionReservedProblem = "a deletion of this checkout is in progress; wait for it to finish"

func openCheckoutDeletionStore(path string) (*checkoutDeletionStore, error) {
	store := &checkoutDeletionStore{items: map[string]checkoutDeletion{}, path: path}
	var state struct {
		Version int                         `json:"version"`
		Items   map[string]checkoutDeletion `json:"items"`
	}
	exists, err := loadStateFile(path, &state)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", checkoutDeletionStateKey, err)
	}
	if !exists {
		return store, nil
	}
	if state.Version != stateFileVersion || state.Items == nil || len(state.Items) > maxCheckoutDeletions {
		return nil, fmt.Errorf("load %s: unsupported or invalid state", checkoutDeletionStateKey)
	}
	for id, item := range state.Items {
		// Accept legacy persisted heads that passed validCommitSHA so older state files still open;
		// ineligible() refuses any unsupported head before dispatch or retry.
		if item.ID != id || !validHexID(id) || !validHexID(item.ProductID) || !validHexID(item.ProjectID) ||
			!validHexID(item.WorkerID) || item.CreatedAt.IsZero() || !item.validState() || !validCommitSHA(item.Head) || item.Remote == "" {
			return nil, fmt.Errorf("load %s: deletion %q is invalid", checkoutDeletionStateKey, id)
		}
		store.items[id] = item
		if item.inProgress() {
			store.reserved.Store(item.ProjectID, id)
		}
	}
	return store, nil
}

func (item checkoutDeletion) inProgress() bool {
	return item.State == checkoutDeletionPending || item.State == checkoutDeletionSent
}

// isReserved reports whether a pending or in-flight deletion holds the project.
func (store *checkoutDeletionStore) isReserved(projectID string) bool {
	_, reserved := store.reserved.Load(projectID)
	return reserved
}

// ineligible says why the checkout may not be deleted now, or returns "". The project must already be reserved, so
// no product can link or restore it while this check runs.
func (store *checkoutDeletionStore) ineligible(item checkoutDeletion) string {
	owner, exists := store.products.get(item.ProductID)
	switch {
	case !exists || owner.active():
		return "the product is no longer removed"
	case store.products.linkedToActiveProduct(item.ProjectID):
		return "an active product links this checkout"
	case store.activeRun(item.ProjectID):
		return "an agent run is queued or running on this checkout"
	case !workerapi.ValidDeletionCommit(item.Head):
		return "the checkout's confirmed commit id is missing or unsupported"
	}
	return ""
}

func (item checkoutDeletion) validState() bool {
	switch item.State {
	case checkoutDeletionPending, checkoutDeletionDeleted, checkoutDeletionRefused:
		return true
	case checkoutDeletionSent:
		return validHexID(item.AttemptID)
	}
	return false
}

func (store *checkoutDeletionStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	return writeStateFile(store.path, struct {
		Version int                         `json:"version"`
		Items   map[string]checkoutDeletion `json:"items"`
	}{Version: stateFileVersion, Items: store.items})
}

// create checks and saves a deletion request. It does not delete anything itself.
func (store *checkoutDeletionStore) create(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProductID   string `json:"product_id"`
		ProjectID   string `json:"project_id"`
		ConfirmName string `json:"confirm_name"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	access := accessFor(r)
	productID, projectID := strings.ToLower(input.ProductID), strings.ToLower(input.ProjectID)
	item, exists := store.products.get(productID)
	if !exists || !item.visible(access) {
		http.NotFound(w, r)
		return
	}
	if item.active() {
		http.Error(w, "remove the product before deleting its local checkout", http.StatusConflict)
		return
	}
	if !slices.Contains(item.RepositoryIDs, projectID) {
		http.Error(w, "project_id must be one of this product's repositories", http.StatusBadRequest)
		return
	}
	project, online := store.onlineProject(projectID)
	if !online || !access.mayDispatchTo(project.WorkerID) {
		http.Error(w, "the checkout's worker must be online and one you may use", http.StatusConflict)
		return
	}
	if input.ConfirmName != project.Name {
		http.Error(w, "type the checkout's name exactly to confirm deleting it", http.StatusBadRequest)
		return
	}
	if !workerapi.ValidDeletionCommit(project.Head) || project.GitRemote == "" {
		http.Error(w, "the worker has not reported a supported checkout origin and commit yet; try again shortly", http.StatusConflict)
		return
	}
	id, err := randomHexID()
	if err != nil {
		http.Error(w, "could not create deletion id", http.StatusInternalServerError)
		return
	}
	deletion := checkoutDeletion{ID: id, ProductID: productID, ProjectID: projectID, ProjectName: project.Name,
		WorkerID: project.WorkerID, WorkerName: project.WorkerName, Remote: project.GitRemote, Head: project.Head,
		State: checkoutDeletionPending, CreatedBy: access.user, CreatedAt: time.Now().UTC()}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.items) >= maxCheckoutDeletions {
		http.Error(w, "checkout deletion history is full", http.StatusInsufficientStorage)
		return
	}
	// Reserve first, then check: a product link or restore committed before the reservation is seen here, and one
	// attempted after it is refused.
	if _, taken := store.reserved.LoadOrStore(projectID, id); taken {
		http.Error(w, checkoutDeletionReservedProblem, http.StatusConflict)
		return
	}
	if problem := store.ineligible(deletion); problem != "" {
		store.reserved.Delete(projectID)
		http.Error(w, problem+"; nothing will be deleted", http.StatusConflict)
		return
	}
	store.items[id] = deletion
	if err := store.persistLocked(); err != nil {
		delete(store.items, id)
		store.reserved.Delete(projectID)
		log.Printf("could not persist checkout deletion: %v", err)
		http.Error(w, "could not persist the checkout deletion", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, deletion)
}

func (store *checkoutDeletionStore) list(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	store.mu.Lock()
	items := make([]checkoutDeletion, 0, len(store.items))
	for _, item := range store.items {
		if product, exists := store.products.get(item.ProductID); exists && product.visible(access) {
			items = append(items, item)
		}
	}
	store.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	writeJSON(w, http.StatusOK, items)
}

// retry sends a refused or unanswered deletion again as a new attempt. It applies the same checks as create: the
// caller may still use the worker, and the checkout is still eligible. The worker repeats every safety check.
func (store *checkoutDeletionStore) retry(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[id]
	if product, found := store.products.get(item.ProductID); !exists || !found || !product.visible(access) {
		http.NotFound(w, r)
		return
	}
	if !access.mayDispatchTo(item.WorkerID) {
		http.Error(w, "you may no longer use this checkout's worker", http.StatusForbidden)
		return
	}
	if item.State != checkoutDeletionSent && item.State != checkoutDeletionRefused {
		http.Error(w, "this deletion has nothing to retry", http.StatusConflict)
		return
	}
	if holder, taken := store.reserved.LoadOrStore(item.ProjectID, id); taken && holder != id {
		http.Error(w, checkoutDeletionReservedProblem, http.StatusConflict)
		return
	}
	if problem := store.ineligible(item); problem != "" {
		if item.State == checkoutDeletionRefused {
			store.reserved.Delete(item.ProjectID)
		}
		http.Error(w, problem+"; nothing will be deleted", http.StatusConflict)
		return
	}
	previous := item
	item.State, item.AttemptID, item.Error = checkoutDeletionPending, "", ""
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		if previous.State == checkoutDeletionRefused {
			store.reserved.Delete(item.ProjectID)
		}
		http.Error(w, "could not persist the checkout deletion", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// deletions records this worker's results and returns its deletion commands. Each new attempt is saved before its
// command is returned; a result applies only to the attempt that produced it.
func (store *checkoutDeletionStore) deletions(workerID string, results []workerapi.DeletionResult) ([]workerapi.DeletionCommand, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	previous := map[string]checkoutDeletion{}
	for _, result := range results {
		item, exists := store.items[result.DeletionID]
		if !exists || item.WorkerID != workerID || item.State != checkoutDeletionSent || item.AttemptID != result.AttemptID {
			continue
		}
		previous[item.ID] = item
		item.State, item.Error = checkoutDeletionDeleted, ""
		if result.Error != "" {
			item.State, item.Error = checkoutDeletionRefused, result.Error
		}
		store.items[item.ID] = item
	}
	settled := []checkoutDeletion{}
	commands := []workerapi.DeletionCommand{}
	for id, item := range store.items {
		if item.WorkerID != workerID || item.State != checkoutDeletionPending {
			continue
		}
		previous[id] = item
		// Eligibility is checked again at dispatch: the product may have changed since the request was made.
		if problem := store.ineligible(item); problem != "" {
			item.State, item.Error = checkoutDeletionRefused, problem+"; nothing was sent to the worker"
			store.items[id] = item
			continue
		}
		attemptID, err := randomHexID()
		if err != nil {
			delete(previous, id)
			continue
		}
		item.State, item.AttemptID = checkoutDeletionSent, attemptID
		store.items[id] = item
		commands = append(commands, workerapi.DeletionCommand{DeletionID: id, AttemptID: attemptID, ProjectID: item.ProjectID,
			Name: item.ProjectName, Remote: item.Remote, Head: item.Head})
	}
	if len(previous) == 0 {
		return commands, nil
	}
	if err := store.persistLocked(); err != nil {
		log.Printf("could not persist checkout deletions; holding them: %v", err)
		for id, item := range previous {
			store.items[id] = item
		}
		return nil, err
	}
	for id := range previous {
		if item := store.items[id]; !item.inProgress() {
			settled = append(settled, item)
		}
	}
	for _, item := range settled {
		store.reserved.CompareAndDelete(item.ProjectID, item.ID)
	}
	return commands, nil
}

// linkedToActiveProduct reports whether any product that is not removed still links the checkout.
func (store *productStore) linkedToActiveProduct(projectID string) bool {
	store.mu.RLock()
	defer store.mu.RUnlock()
	for _, item := range store.items {
		if item.active() && slices.Contains(item.RepositoryIDs, projectID) {
			return true
		}
	}
	return false
}

// hasActiveRun reports whether a queued or running agent run uses the checkout.
func (store *agentRunStore) hasActiveRun(projectID string) bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, item := range store.items {
		if item.ProjectID == projectID && (item.Status == "queued" || item.Status == "running") {
			return true
		}
	}
	return false
}
