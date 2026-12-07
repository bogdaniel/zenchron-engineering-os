package main

import (
	"cmp"
	"net/http"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func (store *agentRunStore) cancel(w http.ResponseWriter, r *http.Request) {
	runID := strings.ToLower(r.PathValue("id"))
	if !validHexID(runID) {
		http.Error(w, "agent run id is invalid", http.StatusBadRequest)
		return
	}
	store.mu.Lock()
	before := store.items[runID]
	store.mu.Unlock()
	// #747: the cancellation names who asked for it; an agent declares its delivery delegation.
	access := accessFor(r)
	by := cmp.Or(access.user, localOperator)
	if delegate := strings.TrimSpace(r.URL.Query().Get("as_delegate")); delegate != "" {
		if store.graphs == nil || store.graphs.objectives == nil {
			http.Error(w, "delegated cancellation is unavailable", http.StatusForbidden)
			return
		}
		grant, granted := store.graphs.objectives.products.deliveryGrant(access, delegate, before.ProjectID, false)
		if !granted {
			http.Error(w, "no active delivery delegation lets "+delegate+" cancel this run", http.StatusForbidden)
			return
		}
		by = "delegate:" + grant.Delegate
	}
	item, status, message := store.cancelRun(runID)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	if before.Status == "cancelled" {
		writeJSON(w, http.StatusOK, publicAgentRun(item))
		return
	}
	store.appendEvents(runID, item.Attempts, workerapi.AgentRunEvent{Kind: "status", Message: "Cancellation requested by " + by + "."})
	store.graphs.reconcileAll()
	writeJSON(w, http.StatusAccepted, publicAgentRun(item))
}

// cancelRun cancels a queued run at once and asks the worker to stop a running one. Cancelling a run
// that is already cancelled changes nothing.
func (store *agentRunStore) cancelRun(runID string) (agentRun, int, string) {
	return store.update(runID, func(item *agentRun) (int, string) {
		switch item.Status {
		case "cancelled":
		case "queued":
			item.Status, item.Error, item.UpdatedAt, item.PublishOnly = "cancelled", "Cancelled before worker claim.", time.Now().UTC(), false
		case "running":
			if item.PublishOnly {
				return http.StatusConflict, "an authorized publication pass is in progress and cannot be cancelled"
			}
			item.CancelRequested, item.UpdatedAt = true, time.Now().UTC()
		default:
			return http.StatusConflict, "only queued or running agent runs can be cancelled"
		}
		return 0, ""
	})
}

// cancelGraphRuns persists every cancellation for a graph in one run-store write.
func (store *agentRunStore) cancelGraphRuns(graphID string) (int, string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, item := range store.items {
		if item.GraphID == graphID && item.Status == "running" && item.PublishOnly {
			return http.StatusConflict, "an authorized publication pass is in progress and cannot be cancelled"
		}
	}
	previous := make(map[string]agentRun)
	now := time.Now().UTC()
	for id, item := range store.items {
		if item.GraphID != graphID {
			continue
		}
		switch item.Status {
		case "queued":
			previous[id] = item
			item.Status, item.Error, item.UpdatedAt, item.PublishOnly = "cancelled", "Cancelled before worker claim.", now, false
		case "running":
			if item.CancelRequested {
				continue
			}
			previous[id] = item
			item.CancelRequested, item.UpdatedAt = true, now
		default:
			continue
		}
		store.items[id] = item
	}
	if len(previous) == 0 {
		return 0, ""
	}
	if err := store.persistLocked(); err != nil {
		for id, item := range previous {
			store.items[id] = item
		}
		return http.StatusInternalServerError, "could not persist work-graph run cancellations"
	}
	return 0, ""
}

func (store *agentRunStore) cancelUnlinkedPlannerRuns(linked map[string]struct{}) (int, string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	previous := make(map[string]agentRun)
	now := time.Now().UTC()
	for id, item := range store.items {
		if !item.ObjectivePlanner || (item.Status != "queued" && item.Status != "running") {
			continue
		}
		if _, exists := linked[id]; exists {
			continue
		}
		previous[id] = item
		if item.Status == "queued" {
			item.Status, item.Error = "cancelled", "Cancelled because its objective plan was not persisted."
		} else {
			item.CancelRequested = true
		}
		item.UpdatedAt = now
		store.items[id] = item
	}
	if len(previous) == 0 {
		return 0, ""
	}
	if err := store.persistLocked(); err != nil {
		for id, item := range previous {
			store.items[id] = item
		}
		return http.StatusInternalServerError, "could not persist orphan planner run recovery"
	}
	return 0, ""
}
