package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Checkout and registration (#540, step 3). A created repository is sent once to its worker in a heartbeat reply.
// The worker clones it with its own Git credentials and reports a request-bound result naming the new checkout.
// The product is registered only after GitHub confirms that owner/name still has the immutable ID recorded at
// creation. Uncertain outcomes stay visible until the creator retries; nothing is resent or adopted on its own.
const (
	repositoryRequestCloning            = "cloning"
	repositoryRequestCloneFailed        = "clone_failed"
	repositoryRequestRegistering        = "registering"
	repositoryRequestRegistered         = "registered"
	repositoryRequestRegistrationFailed = "registration_failed"
	repositoryIdentityTimeout           = 15 * time.Second
)

// checkouts records this worker's clone results, dispatches newly created requests once, and resumes any
// registration a crash or failed write interrupted. It returns the clone commands for this heartbeat.
func (store *repositoryRequestStore) checkouts(workerID string, projects []projectRecord, results []workerapi.CloneResult) []workerapi.CloneCommand {
	store.mu.Lock()
	defer store.mu.Unlock()
	changed := false
	for _, result := range results {
		item, exists := store.items[result.RequestID]
		if !exists || item.WorkerID != workerID || item.State != repositoryRequestCloning {
			continue
		}
		item.State, item.Error = repositoryRequestCloneFailed, "the worker could not clone the repository: "+result.Error
		if result.Error == "" {
			item = item.withCheckout(result, projects)
		}
		store.items[item.ID] = item
		changed = true
	}
	commands := []workerapi.CloneCommand{}
	for id, item := range store.items {
		if item.WorkerID != workerID {
			continue
		}
		switch item.State {
		case repositoryRequestCreated:
			item.State = repositoryRequestCloning
			store.items[id] = item
			changed = true
			commands = append(commands, workerapi.CloneCommand{RequestID: id, Owner: item.Owner, Name: item.Name})
		case repositoryRequestRegistering:
			store.startRegistrationLocked(item)
		}
	}
	if changed {
		store.persistOrLogLocked()
	}
	return commands
}

// withCheckout moves a successful clone result to registering. The checkout must be the one this heartbeat
// registered with exactly the created repository's origin and the commit the worker cloned.
func (item repositoryRequest) withCheckout(result workerapi.CloneResult, projects []projectRecord) repositoryRequest {
	for _, project := range projects {
		if project.ID == result.ProjectID && strings.EqualFold(project.GitRemote, item.remote()) &&
			result.Head != "" && project.Head == result.Head {
			idBytes := make([]byte, 16)
			if _, err := rand.Read(idBytes); err != nil {
				item.State, item.Error = repositoryRequestRegistrationFailed, "could not create a product id"
				return item
			}
			item.State, item.Error, item.ProjectID = repositoryRequestRegistering, "", project.ID
			item.ProductID = hex.EncodeToString(idBytes)
			return item
		}
	}
	item.State, item.Error = repositoryRequestRegistrationFailed,
		"the worker's clone is not registered with the created repository's origin and commit"
	return item
}

func (item repositoryRequest) remote() string { return "github.com/" + item.Owner + "/" + item.Name }

// startRegistrationLocked verifies the repository's identity on GitHub in the background, at most once at a time
// per request, so a slow GitHub never delays a worker heartbeat.
func (store *repositoryRequestStore) startRegistrationLocked(item repositoryRequest) {
	if store.registering[item.ID] {
		return
	}
	store.registering[item.ID] = true
	go store.register(item)
}

func (store *repositoryRequestStore) register(item repositoryRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), repositoryIdentityTimeout)
	defer cancel()
	state, problem := repositoryRequestRegistered, ""
	if gitHubID, err := store.repositoryID(ctx, item.Owner, item.Name); err != nil {
		state, problem = repositoryRequestRegistrationFailed, "could not confirm the repository's identity on GitHub: "+err.Error()
	} else if gitHubID != item.GitHubID {
		state, problem = repositoryRequestRegistrationFailed, "the repository on GitHub is not the one that was created; nothing was registered"
	} else if err := store.registerProduct(item); err != nil {
		state, problem = repositoryRequestRegistrationFailed, err.Error()
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.registering, item.ID)
	current := store.items[item.ID]
	if current.State != repositoryRequestRegistering {
		return
	}
	current.State, current.Error = state, problem
	store.items[item.ID] = current
	store.persistOrLogLocked()
}

// persistOrLogLocked writes the requests. On failure the in-memory state stays authoritative and the next change
// writes it again; registration itself is idempotent by product ID.
func (store *repositoryRequestStore) persistOrLogLocked() {
	if err := store.persistLocked(); err != nil {
		log.Printf("could not persist repository requests: %v", err)
	}
}

// retry lets the creator resolve an uncertain or failed checkout explicitly: a clone is dispatched again (the
// worker still refuses an existing folder), and a registration is verified again.
func (store *repositoryRequestStore) retry(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[id]
	if !exists || !store.visibleTo(access, item) {
		http.NotFound(w, r)
		return
	}
	switch {
	case item.State == repositoryRequestCloning || item.State == repositoryRequestCloneFailed:
		item.State = repositoryRequestCreated
	case item.State == repositoryRequestRegistrationFailed && item.ProjectID != "" && item.ProductID != "":
		item.State = repositoryRequestRegistering
	default:
		http.Error(w, "this request has no checkout step to retry", http.StatusConflict)
		return
	}
	previous := store.items[id]
	item.Error = ""
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		http.Error(w, "could not persist the repository request", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// registerCreatedRepository adds the product for a cloned repository under the request's pre-assigned product ID.
// A product already saved under that ID means an earlier attempt succeeded, so it is not created twice.
func (store *productStore) registerCreatedRepository(item repositoryRequest) error {
	now := time.Now().UTC()
	created := product{ID: item.ProductID, Name: item.Name, ConfigurationRevision: 1,
		RepositoryIDs: []string{item.ProjectID}, CreatedAt: now, UpdatedAt: now, CreatedBy: item.CreatedBy,
		AccessRepositories: map[string]string{item.ProjectID: item.remote()}}
	created.ConfigurationHistory = []productConfigurationRevision{created.configurationSnapshot(item.CreatedBy, now)}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, exists := store.items[item.ProductID]; exists {
		return nil
	}
	if store.nameExists(requestAccess{user: item.CreatedBy}, created.Name, "") {
		return fmt.Errorf("the repository was cloned, but a product named %s already exists; rename it and retry", item.Name)
	}
	store.items[created.ID] = created
	if err := store.persistLocked(); err != nil {
		delete(store.items, created.ID)
		return fmt.Errorf("the repository was cloned, but the product could not be saved; retry")
	}
	return nil
}

// gitHubRepositoryID returns the immutable ID of owner/name through the control plane's GitHub client.
func (client gitHubClient) repositoryID(ctx context.Context, owner, name string) (int64, error) {
	if !client.authConfigured() {
		return 0, fmt.Errorf("GitHub access is not configured")
	}
	var repository struct {
		ID int64 `json:"id"`
	}
	if err := client.get(ctx, "/repos/"+owner+"/"+name, nil, &repository); err != nil {
		return 0, err
	}
	return repository.ID, nil
}
