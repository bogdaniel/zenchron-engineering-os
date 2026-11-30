package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Checkout and registration (#540, step 3). A created repository is cloned by the request's worker, which is told
// through its heartbeat reply. The worker uses its own Git credentials, never the owner's discarded token. The
// product is registered only when that worker reports a checkout whose origin is exactly the created repository.
const (
	repositoryRequestCloning            = "cloning"
	repositoryRequestCloneFailed        = "clone_failed"
	repositoryRequestRegistered         = "registered"
	repositoryRequestRegistrationFailed = "registration_failed"
)

// checkouts advances this worker's created requests and returns the clone commands it should run now.
func (store *repositoryRequestStore) checkouts(workerID string, projects []projectRecord, results []workerapi.CloneResult) []workerapi.CloneCommand {
	store.mu.Lock()
	defer store.mu.Unlock()
	failures := make(map[string]string, len(results))
	for _, result := range results {
		failures[result.RequestID] = result.Error
	}
	commands := []workerapi.CloneCommand{}
	changed := false
	for id, item := range store.items {
		if item.WorkerID != workerID || (item.State != repositoryRequestCreated && item.State != repositoryRequestCloning) {
			continue
		}
		previous := item
		if project, found := checkoutOf(item, projects); found {
			item.State, item.Error = repositoryRequestRegistered, ""
			productID, err := store.registerProduct(item, project)
			if err != nil {
				item.State, item.Error = repositoryRequestRegistrationFailed, err.Error()
			}
			item.ProductID = productID
		} else if problem, failed := failures[id]; failed {
			item.State, item.Error = repositoryRequestCloneFailed, "the worker could not clone the repository: "+problem
		} else {
			item.State = repositoryRequestCloning
			commands = append(commands, workerapi.CloneCommand{RequestID: id, Owner: item.Owner, Name: item.Name})
		}
		if item != previous {
			store.items[id] = item
			changed = true
		}
	}
	if changed {
		// A failed write keeps the in-memory state, which the next heartbeat writes again.
		if err := store.persistLocked(); err != nil {
			log.Printf("could not persist repository requests: %v", err)
		}
	}
	return commands
}

// checkoutOf finds the worker's checkout whose origin is exactly the created repository.
func checkoutOf(item repositoryRequest, projects []projectRecord) (projectRecord, bool) {
	for _, project := range projects {
		if strings.EqualFold(project.GitRemote, "github.com/"+item.Owner+"/"+item.Name) {
			return project, true
		}
	}
	return projectRecord{}, false
}

// registerCreatedRepository adds the product for a cloned repository on behalf of the request's creator.
func (store *productStore) registerCreatedRepository(item repositoryRequest, project projectRecord) (string, error) {
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return "", fmt.Errorf("could not create a product id")
	}
	now := time.Now().UTC()
	created := product{ID: hex.EncodeToString(idBytes), Name: item.Name, ConfigurationRevision: 1,
		RepositoryIDs: []string{project.ID}, CreatedAt: now, UpdatedAt: now, CreatedBy: item.CreatedBy,
		AccessRepositories: map[string]string{project.ID: project.GitRemote}}
	created.ConfigurationHistory = []productConfigurationRevision{created.configurationSnapshot(item.CreatedBy, now)}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.nameExists(requestAccess{user: item.CreatedBy}, created.Name, "") {
		return "", fmt.Errorf("the repository was cloned, but a product named %s already exists; rename it and add the repository yourself", item.Name)
	}
	store.items[created.ID] = created
	if err := store.persistLocked(); err != nil {
		delete(store.items, created.ID)
		return "", fmt.Errorf("the repository was cloned, but the product could not be saved")
	}
	return created.ID, nil
}
