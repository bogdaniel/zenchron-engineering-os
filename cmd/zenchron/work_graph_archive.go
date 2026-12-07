package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// graphArchiveIndex names every archived WorkGraph with what listings and rollups need from it, so they read no
// archived record (#744). Costs and usage are not repeated here: they come from the agent run archive index.
// ponytail: the index is rewritten whole on each pass, about 300 bytes a graph, so it fits the 16 MiB state file for
// roughly 50,000 archived graphs; shard it by month before installs approach that.
type graphArchiveIndex struct {
	Version int                      `json:"version"`
	Graphs  map[string]archivedGraph `json:"graphs"`
}

type archivedGraph struct {
	ObjectiveID     string    `json:"objective_id"`
	Repository      string    `json:"repository"`
	Status          string    `json:"status"`
	PlanRevision    int       `json:"plan_revision"`
	CreatedAt       time.Time `json:"created_at"`
	PullRequestURLs []string  `json:"pull_request_urls,omitempty"`
}

func (graph *workGraph) summary() archivedGraph {
	entry := archivedGraph{ObjectiveID: graph.ObjectiveID, Repository: graph.Repository, Status: graph.Status,
		PlanRevision: graph.PlanRevision, CreatedAt: graph.CreatedAt}
	for _, unit := range graph.Units {
		if unit.PullRequestURL != "" && !slices.Contains(entry.PullRequestURLs, unit.PullRequestURL) {
			entry.PullRequestURLs = append(entry.PullRequestURLs, unit.PullRequestURL)
		}
	}
	return entry
}

func (store *workGraphStore) graphArchiveIndexPath() string {
	return filepath.Join(store.archiveDir, "index.json")
}

// openGraphArchiveLocked loads the archive index. A graph present both live and in the index was being archived when
// the process stopped; the live copy wins and is archived again later, which rewrites the same file.
func (store *workGraphStore) openGraphArchiveLocked() error {
	store.archived = map[string]archivedGraph{}
	if store.archiveDir == "" {
		return nil
	}
	var index graphArchiveIndex
	exists, err := loadStateFile(store.graphArchiveIndexPath(), &index)
	if err != nil {
		return fmt.Errorf("load work graph archive index: %w", err)
	}
	if exists && index.Graphs != nil {
		store.archived = index.Graphs
	}
	return nil
}

// summaryLocked describes a live or archived graph from the index alone. The caller holds store.mu.
func (store *workGraphStore) summaryLocked(id string) (archivedGraph, bool) {
	if graph := store.graphs[id]; graph != nil {
		return graph.summary(), true
	}
	entry, archived := store.archived[id]
	return entry, archived
}

// graphLocked returns a live graph, or else an archived one read from its record. found is false only for a graph
// that was never stored; an archived graph that cannot be read is an error, never reported as missing. The returned
// archived graph is a copy: it can no longer change. The caller holds store.mu.
func (store *workGraphStore) graphLocked(id string) (graph *workGraph, archived bool, err error) {
	if live := store.graphs[id]; live != nil {
		return live, false, nil
	}
	if _, exists := store.archived[id]; !exists {
		return nil, false, nil
	}
	if store.archiveDir == "" {
		item, exists := store.archive[id]
		if !exists {
			return nil, true, fmt.Errorf("archived work graph %s is missing", id)
		}
		return item, true, nil
	}
	var item workGraph
	exists, err := loadStateFileWithLimit(filepath.Join(store.archiveDir, id+".json"), &item, maxGraphStateFileSize)
	if err == nil && !exists {
		err = fmt.Errorf("its record is missing")
	}
	if err != nil {
		return nil, true, fmt.Errorf("read archived work graph %s: %w", id, err)
	}
	return &item, true, nil
}

// findGraphLocked is graphLocked for internal readers that treat an unreadable record like a missing graph: the
// failure is logged, and their callers retry or refuse the action, so no evidence is silently accepted.
func (store *workGraphStore) findGraphLocked(id string) *workGraph {
	graph, _, err := store.graphLocked(id)
	if err != nil {
		log.Printf("%v", err)
	}
	return graph
}

// graphsLocked returns the live graphs and the archived graphs whose index entry matches, reading only those records.
// Every readable graph is returned; err joins the failures of archived records that could not be read.
func (store *workGraphStore) graphsLocked(match func(archivedGraph) bool) ([]*workGraph, error) {
	var failures []error
	var graphs []*workGraph
	for _, graph := range store.graphs {
		if match(graph.summary()) {
			graphs = append(graphs, graph)
		}
	}
	for id, entry := range store.archived {
		if _, live := store.graphs[id]; live || !match(entry) {
			continue
		}
		graph, _, err := store.graphLocked(id)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		graphs = append(graphs, graph)
	}
	return graphs, errors.Join(failures...)
}

// archivableLocked reports whether a graph can no longer change and nothing still reads it live: it completed or was
// cancelled (a failed graph can still be retried), it has been idle for archiveIdle, and every one of its runs is
// archived. A run is archived only once settled, which includes its merge being recorded as the objective's delivery,
// so a graph's delivery is recorded (or it had none) before the graph leaves live state.
func (store *workGraphStore) archivableLocked(graph *workGraph, now time.Time) bool {
	return (graph.Status == graphCompleted || graph.Status == graphCancelled) &&
		now.Sub(graph.UpdatedAt) >= archiveIdle && !store.runs.hasLiveRuns(graph.ID)
}

// archiveFinishedLocked moves finished graphs out of live state into the archive (#744). Each graph is written to its
// own file and the index before it leaves live state, so an interruption at any point loses nothing: a graph is always
// live, archived, or both, and both resolves to the live copy. Nothing is deleted; plans stay live, so every plan's
// graph ID keeps resolving through graphLocked. The caller holds store.mu.
func (store *workGraphStore) archiveFinishedLocked() (int, error) {
	now := time.Now().UTC()
	var ids []string
	for id, graph := range store.graphs {
		if store.archivableLocked(graph, now) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	slices.Sort(ids)
	index := graphArchiveIndex{Version: stateFileVersion, Graphs: make(map[string]archivedGraph, len(store.archived)+len(ids))}
	for id, entry := range store.archived {
		index.Graphs[id] = entry
	}
	for _, id := range ids {
		graph := store.graphs[id]
		if store.archiveDir == "" {
			if store.archive == nil {
				store.archive = map[string]*workGraph{}
			}
			store.archive[id] = graph
		} else {
			if err := ensurePrivateDirectory(store.archiveDir); err != nil {
				return 0, fmt.Errorf("create the work graph archive: %w", err)
			}
			if err := writeStateFileWithLimit(filepath.Join(store.archiveDir, id+".json"), graph, maxGraphStateFileSize); err != nil {
				return 0, fmt.Errorf("archive work graph %s: %w", id, err)
			}
		}
		index.Graphs[id] = graph.summary()
	}
	if store.archiveDir != "" {
		if err := writeStateFile(store.graphArchiveIndexPath(), index); err != nil {
			return 0, fmt.Errorf("save the work graph archive index: %w", err)
		}
	}
	store.archived = index.Graphs
	previous := make(map[string]*workGraph, len(ids))
	for _, id := range ids {
		previous[id] = store.graphs[id]
		delete(store.graphs, id)
	}
	if err := store.persistLocked(); err != nil {
		for id, graph := range previous {
			store.graphs[id] = graph
		}
		return 0, fmt.Errorf("save live work graphs after archiving: %w", err)
	}
	return len(ids), nil
}

// writeGraphReadError reports an archived graph that cannot be read as a server error, never as a missing graph.
func writeGraphReadError(w http.ResponseWriter, err error) {
	log.Printf("%v", err)
	http.Error(w, "the archived work graph could not be read", http.StatusInternalServerError)
}

// showGraph answers GET /api/v1/work-graphs/{id}: a live or an archived graph, marked as such, for callers who may
// read it. GET /api/v1/work-graphs keeps listing live graphs only.
func (store *workGraphStore) showGraph(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	store.mu.Lock()
	graph, archived, err := store.graphLocked(strings.ToLower(r.PathValue("id")))
	if err != nil {
		store.mu.Unlock()
		writeGraphReadError(w, err)
		return
	}
	if graph == nil || !store.mayRead(access, graph) {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	body := encodeResponse(struct {
		*workGraph
		Archived bool `json:"archived,omitempty"`
	}{graph, archived})
	store.mu.Unlock()
	writeEncoded(w, http.StatusOK, body)
}
