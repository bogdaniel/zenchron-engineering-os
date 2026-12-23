package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Workflow revision history (#1044). workflows.json keeps each workflow's current version only, in its unchanged
// schema, so an earlier release still loads it. Every superseded version is kept immutable in the workflow's own
// append-only file under workflows.json.revisions/, written before workflows.json replaces that version; a plan or
// WorkGraph pinned to a version can therefore always read the definition it was compiled from.
//
// ponytail: one file per workflow, rewritten whole on each save and capped at maxStateFileSize (16 MiB); a workflow
// that reaches the cap fails its saves closed without affecting other workflows. Move to per-revision files or a
// database if a workflow approaches it. Nothing is pruned: pinned versions must stay readable.
type workflowRevisionState struct {
	Version int `json:"version"`
	// Revisions are one workflow's superseded versions in ascending order.
	Revisions []workflow `json:"revisions"`
}

type workflowVersionRange struct {
	From int `json:"from"`
	To   int `json:"to"`
}

type workflowRevisionSummary struct {
	Version   int       `json:"version"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	SavedAt   time.Time `json:"saved_at"`
	NodeCount int       `json:"node_count"`
	EdgeCount int       `json:"edge_count"`
}

func (store *workflowStore) revisionsPath(id string) (string, error) {
	if strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "" {
		return "", fmt.Errorf("workflow id %q cannot name a revision file", id)
	}
	return filepath.Join(store.path+".revisions", id+".json"), nil
}

// errRevisionHistoryAhead reports recorded versions above the current one: workflows.json was restored or rolled back
// behind its history. A save would reuse a version number a plan or WorkGraph may be pinned to, so it is refused.
var errRevisionHistoryAhead = errors.New("revision history holds versions above the current one")

// loadRevisionsLocked reads the recorded versions of current, ascending. A store without a path keeps no history.
// Invalid history, or a recorded copy of the current version that differs from workflows.json (a replaced or reset
// main file), is an error rather than a definition served as the wrong one.
func (store *workflowStore) loadRevisionsLocked(current workflow) ([]workflow, error) {
	if store.path == "" {
		return nil, nil
	}
	path, err := store.revisionsPath(current.ID)
	if err != nil {
		return nil, err
	}
	var state workflowRevisionState
	exists, err := loadStateFile(path, &state)
	if err != nil || !exists {
		return nil, err
	}
	if state.Version != stateFileVersion {
		return nil, fmt.Errorf("revision history of %q has an unsupported version", current.ID)
	}
	for index, item := range state.Revisions {
		if item.ID != current.ID || !validStoredWorkflow(item) ||
			index > 0 && item.Version <= state.Revisions[index-1].Version {
			return nil, fmt.Errorf("revision history of %q holds an invalid revision", current.ID)
		}
	}
	revisions := state.Revisions
	index := slices.IndexFunc(revisions, func(item workflow) bool { return item.Version == current.Version })
	if index < 0 {
		return revisions, nil
	}
	recorded, err := json.Marshal(revisions[index])
	if err != nil {
		return nil, err
	}
	stored, err := json.Marshal(current)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(recorded, stored) {
		return nil, fmt.Errorf("revision history of %q does not match its current version", current.ID)
	}
	return revisions, nil
}

// recordRevisionLocked keeps current in the history before a save supersedes it. It also records the head of a
// workflow last saved by an earlier release, which kept no history.
func (store *workflowStore) recordRevisionLocked(current workflow) error {
	revisions, err := store.loadRevisionsLocked(current)
	if err != nil || store.path == "" {
		return err
	}
	if len(revisions) > 0 && revisions[len(revisions)-1].Version > current.Version {
		return fmt.Errorf("workflow %q: %w", current.ID, errRevisionHistoryAhead)
	}
	if len(revisions) > 0 && revisions[len(revisions)-1].Version == current.Version {
		return nil
	}
	path, err := store.revisionsPath(current.ID)
	if err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create revision directory: %w", err)
	}
	return writeStateFile(path, workflowRevisionState{Version: stateFileVersion, Revisions: append(revisions, current)})
}

// historyLocked returns every readable version of a workflow, ascending, and the current version, which is among
// them. Recorded versions above the current one stay readable: plans and WorkGraphs may be pinned to them.
func (store *workflowStore) historyLocked(id string) ([]workflow, int, bool, error) {
	current, exists := store.items[id]
	if !exists {
		return nil, 0, false, nil
	}
	revisions, err := store.loadRevisionsLocked(current)
	if err != nil {
		return nil, 0, true, err
	}
	index, recorded := slices.BinarySearchFunc(revisions, current.Version,
		func(item workflow, version int) int { return item.Version - version })
	if !recorded {
		revisions = slices.Insert(revisions, index, current)
	}
	return revisions, current.Version, true, nil
}

func (store *workflowStore) readHistory(w http.ResponseWriter, r *http.Request) ([]workflow, int, bool) {
	store.mu.RLock()
	history, current, exists, err := store.historyLocked(r.PathValue("id"))
	store.mu.RUnlock()
	if !exists {
		http.NotFound(w, r)
		return nil, 0, false
	}
	if err != nil {
		http.Error(w, "could not read workflow revision history", http.StatusInternalServerError)
		return nil, 0, false
	}
	return history, current, true
}

// versions answers GET /api/v1/workflows/{id}/versions: the recorded versions newest first, and the ranges of
// versions that are not recorded because an earlier release saved over them. Any signed-in user may read workflows.
func (store *workflowStore) versions(w http.ResponseWriter, r *http.Request) {
	history, current, ok := store.readHistory(w, r)
	if !ok {
		return
	}
	items := make([]workflowRevisionSummary, 0, len(history))
	missing := []workflowVersionRange{}
	previous := 0
	for _, item := range history {
		if item.Version > previous+1 {
			missing = append(missing, workflowVersionRange{From: previous + 1, To: item.Version - 1})
		}
		previous = item.Version
		items = append(items, workflowRevisionSummary{Version: item.Version, Name: item.Name, Status: item.Status,
			SavedAt: item.UpdatedAt, NodeCount: len(item.Nodes), EdgeCount: len(item.Edges)})
	}
	slices.Reverse(items)
	writeJSON(w, http.StatusOK, map[string]any{"current": current, "items": items, "missing": missing})
}

// version answers GET /api/v1/workflows/{id}/versions/{version} with that version's full definition.
func (store *workflowStore) version(w http.ResponseWriter, r *http.Request) {
	version, err := strconv.Atoi(r.PathValue("version"))
	if err != nil || version < 1 {
		http.Error(w, "workflow version must be a positive integer", http.StatusBadRequest)
		return
	}
	history, _, ok := store.readHistory(w, r)
	if !ok {
		return
	}
	index := slices.IndexFunc(history, func(item workflow) bool { return item.Version == version })
	if index < 0 {
		http.Error(w, fmt.Sprintf("workflow version %d is not recorded", version), http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, history[index])
}
