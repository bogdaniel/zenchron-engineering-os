package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// A repository request records an operator's intent to create a GitHub repository for a new product (#540). This
// first step only validates and previews: it makes no GitHub call, creates nothing, and clones nothing. Later steps
// (user authorization, creation, clone, registration) advance its state.
const (
	repositoryRequestAwaitingAuthorization = "awaiting_authorization"
	maxRepositoryRequests                  = 200
)

var (
	gitHubOwnerPattern      = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	gitHubRepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

type repositoryRequest struct {
	ID         string `json:"id"`
	Owner      string `json:"owner"`
	Name       string `json:"name"`
	Private    bool   `json:"private"`
	WorkerID   string `json:"worker_id"`
	WorkerName string `json:"worker_name"`
	State      string `json:"state"`
	// RepositoryURL is set once GitHub created the repository; Error says why a request failed.
	RepositoryURL string `json:"repository_url,omitempty"`
	Error         string `json:"error,omitempty"`
	// GitHubID is GitHub's immutable repository ID, recorded when creation is verified.
	GitHubID int64 `json:"github_id,omitempty"`
	// ProductID is the product registered once the worker's checkout of the repository is reported.
	ProductID string `json:"product_id,omitempty"`
	// ProjectID is the checkout the worker reported for this request's clone.
	ProjectID string `json:"project_id,omitempty"`
	// AttemptID identifies the current clone dispatch; CloneHead is the commit that attempt reported cloning.
	AttemptID string    `json:"attempt_id,omitempty"`
	CloneHead string    `json:"clone_head,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type repositoryRequestStore struct {
	mu    sync.Mutex
	items map[string]repositoryRequest
	path  string
	// onlineWorker resolves a worker that is currently online; set when the store is wired to the registry.
	onlineWorker func(id string) (workerRecord, bool)
	// oauth is the GitHub sign-in configuration; nil when sign-in is not configured, which disables creation.
	oauth   *authConfig
	pending map[string]pendingRepositoryAuthorization
	// registerProduct adds the product for a cloned repository; repositoryID reads a repository's immutable GitHub
	// ID. Both are set when the store is wired. registering marks requests whose registration is in flight.
	registerProduct func(repositoryRequest) error
	repositoryID    func(ctx context.Context, owner, name string) (int64, error)
	registering     map[string]bool
}

func openRepositoryRequestStore(path string) (*repositoryRequestStore, error) {
	store := &repositoryRequestStore{items: map[string]repositoryRequest{}, path: path, pending: map[string]pendingRepositoryAuthorization{}, registering: map[string]bool{}}
	var state struct {
		Version int                          `json:"version"`
		Items   map[string]repositoryRequest `json:"items"`
	}
	exists, err := loadStateFile(path, &state)
	if err != nil {
		return nil, fmt.Errorf("load repository requests: %w", err)
	}
	if exists {
		if state.Version != stateFileVersion || state.Items == nil || len(state.Items) > maxRepositoryRequests {
			return nil, fmt.Errorf("load repository requests: unsupported or invalid state")
		}
		for id, item := range state.Items {
			if item.ID != id || !validHexID(id) || validateRepositoryTarget(item.Owner, item.Name) != "" || item.CreatedAt.IsZero() ||
				!validRepositoryRequestState(item.State) || !validHexID(item.WorkerID) ||
				!item.checkoutStateComplete() {
				return nil, fmt.Errorf("load repository requests: request %q is invalid", id)
			}
			store.items[id] = item
		}
	}
	return store, nil
}

func (store *repositoryRequestStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	return writeStateFile(store.path, struct {
		Version int                          `json:"version"`
		Items   map[string]repositoryRequest `json:"items"`
	}{Version: stateFileVersion, Items: store.items})
}

// validateRepositoryTarget applies GitHub's account and repository naming rules and says what is wrong, if anything.
func validateRepositoryTarget(owner, name string) string {
	switch {
	case !gitHubOwnerPattern.MatchString(owner) || strings.Contains(owner, "--"):
		return "owner must be a GitHub account or organization name"
	case !gitHubRepositoryPattern.MatchString(name) || name == "." || name == ".." ||
		strings.HasSuffix(strings.ToLower(name), ".git"):
		return "name must be 1–100 letters, digits, '.', '-' or '_', not '.', '..' or ending in .git"
	}
	return ""
}

func (store *repositoryRequestStore) create(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Owner    string `json:"owner"`
		Name     string `json:"name"`
		Private  *bool  `json:"private"`
		WorkerID string `json:"worker_id"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Owner, input.Name = strings.TrimSpace(input.Owner), strings.TrimSpace(input.Name)
	if problem := validateRepositoryTarget(input.Owner, input.Name); problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	// A signed-in user may only target their own account here; organizations need their own permission check later.
	if (access.enforced || access.user != "") && !strings.EqualFold(input.Owner, access.user) {
		http.Error(w, "owner must be your own GitHub account", http.StatusForbidden)
		return
	}
	worker, online := store.onlineWorker(strings.ToLower(input.WorkerID))
	if !online || !access.mayDispatchTo(worker.ID) {
		http.Error(w, "worker_id must name an online worker you may use", http.StatusBadRequest)
		return
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		http.Error(w, "could not create request id", http.StatusInternalServerError)
		return
	}
	request := repositoryRequest{ID: hex.EncodeToString(idBytes), Owner: input.Owner, Name: input.Name,
		Private: input.Private == nil || *input.Private, WorkerID: worker.ID, WorkerName: worker.Name,
		State: repositoryRequestAwaitingAuthorization, CreatedBy: access.user, CreatedAt: time.Now().UTC()}
	store.mu.Lock()
	if len(store.items) >= maxRepositoryRequests {
		store.mu.Unlock()
		http.Error(w, "repository request history is full", http.StatusInsufficientStorage)
		return
	}
	store.items[request.ID] = request
	if err := store.persistLocked(); err != nil {
		delete(store.items, request.ID)
		store.mu.Unlock()
		log.Printf("could not persist repository request: %v", err)
		http.Error(w, "could not persist the repository request", http.StatusInternalServerError)
		return
	}
	store.mu.Unlock()
	writeJSON(w, http.StatusCreated, request)
}

func (store *repositoryRequestStore) list(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	store.mu.Lock()
	items := make([]repositoryRequest, 0, len(store.items))
	for _, item := range store.items {
		if store.visibleTo(access, item) {
			items = append(items, item)
		}
	}
	store.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	writeJSON(w, http.StatusOK, items)
}

func validRepositoryRequestState(state string) bool {
	switch state {
	case repositoryRequestAwaitingAuthorization, repositoryRequestCreating, repositoryRequestCreated, repositoryRequestFailed,
		repositoryRequestCloning, repositoryRequestCloneFailed, repositoryRequestCloned, repositoryRequestRegistering, repositoryRequestRegistered,
		repositoryRequestRegistrationFailed:
		return true
	}
	return false
}

// visibleTo reports whether a caller may see and act on a request. A signed-in session without an access file still
// has an authenticated login; only a truly unsigned local workspace may see every operator's requests.
func (store *repositoryRequestStore) visibleTo(access requestAccess, item repositoryRequest) bool {
	return (!access.enforced && access.user == "") || (access.enforced && access.admin) ||
		(access.user != "" && item.CreatedBy != "" && strings.EqualFold(access.user, item.CreatedBy))
}

// checkoutStateComplete reports whether a stored request has the evidence its checkout state depends on.
func (item repositoryRequest) checkoutStateComplete() bool {
	switch item.State {
	case repositoryRequestCloning:
		return validHexID(item.AttemptID)
	case repositoryRequestCloned:
		return validHexID(item.ProjectID) && validCommitSHA(item.CloneHead)
	case repositoryRequestRegistering, repositoryRequestRegistered:
		return validHexID(item.ProjectID) && validCommitSHA(item.CloneHead) && validHexID(item.ProductID)
	}
	return true
}
