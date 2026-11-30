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
	ID          string    `json:"id"`
	ProductID   string    `json:"product_id"`
	ProjectID   string    `json:"project_id"`
	ProjectName string    `json:"project_name"`
	WorkerID    string    `json:"worker_id"`
	WorkerName  string    `json:"worker_name"`
	State       string    `json:"state"`
	AttemptID   string    `json:"attempt_id,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedBy   string    `json:"created_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type checkoutDeletionStore struct {
	mu       sync.Mutex
	items    map[string]checkoutDeletion
	path     string
	products *productStore
	// onlineProject and activeRun are set when the store is wired to the worker registry and run store.
	onlineProject func(id string) (projectRecord, bool)
	activeRun     func(projectID string) bool
}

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
		if item.ID != id || !validHexID(id) || !validHexID(item.ProductID) || !validHexID(item.ProjectID) ||
			!validHexID(item.WorkerID) || item.CreatedAt.IsZero() || !item.validState() {
			return nil, fmt.Errorf("load %s: deletion %q is invalid", checkoutDeletionStateKey, id)
		}
		store.items[id] = item
	}
	return store, nil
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
	if store.products.linkedToActiveProduct(projectID) || store.activeRun(projectID) {
		http.Error(w, "this checkout is still used by an active product or a queued or running agent run", http.StatusConflict)
		return
	}
	id, err := randomHexID()
	if err != nil {
		http.Error(w, "could not create deletion id", http.StatusInternalServerError)
		return
	}
	deletion := checkoutDeletion{ID: id, ProductID: productID, ProjectID: projectID, ProjectName: project.Name,
		WorkerID: project.WorkerID, WorkerName: project.WorkerName, State: checkoutDeletionPending, CreatedBy: access.user,
		CreatedAt: time.Now().UTC()}
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, existing := range store.items {
		if existing.ProjectID == projectID && (existing.State == checkoutDeletionPending || existing.State == checkoutDeletionSent) {
			http.Error(w, "a deletion of this checkout is already in progress", http.StatusConflict)
			return
		}
	}
	if len(store.items) >= maxCheckoutDeletions {
		http.Error(w, "checkout deletion history is full", http.StatusInsufficientStorage)
		return
	}
	store.items[id] = deletion
	if err := store.persistLocked(); err != nil {
		delete(store.items, id)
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

// retry sends a refused or unanswered deletion again as a new attempt; the worker repeats every safety check.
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
	if item.State != checkoutDeletionSent && item.State != checkoutDeletionRefused {
		http.Error(w, "this deletion has nothing to retry", http.StatusConflict)
		return
	}
	previous := item
	item.State, item.AttemptID, item.Error = checkoutDeletionPending, "", ""
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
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
	commands := []workerapi.DeletionCommand{}
	for id, item := range store.items {
		if item.WorkerID != workerID || item.State != checkoutDeletionPending {
			continue
		}
		attemptID, err := randomHexID()
		if err != nil {
			continue
		}
		previous[id] = item
		item.State, item.AttemptID = checkoutDeletionSent, attemptID
		store.items[id] = item
		commands = append(commands, workerapi.DeletionCommand{DeletionID: id, AttemptID: attemptID, ProjectID: item.ProjectID})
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
