package main

import (
	"fmt"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// maxStoredRunBytes bounds one run's stored JSON with every field at its validated maximum, measured by
	// TestMaximalRunFitsItsStorageBound at about 451 KB (#743).
	maxStoredRunBytes = 512 << 10
	// maxLiveRuns is how many runs live state may hold so that all of them can reach their maximum, plus the one being
	// admitted, within the run state file. Finished runs move to the archive to make room (#744).
	maxLiveRuns = maxAgentRunStateFileSize/maxStoredRunBytes - 1
	// archiveIdleGraphRun and archiveIdleStandaloneRun are how long a settled run stays live after its last change, so
	// delivery reconciliation and anything reading recent runs has seen it first.
	archiveIdleGraphRun      = time.Hour
	archiveIdleStandaloneRun = 30 * 24 * time.Hour
)

// runArchiveIndex names every archived run with what rollups need from it: its WorkGraph, creation time and provider
// usage. Costs and usage are summed from the index alone; a run's full record is read only when it is asked for.
type runArchiveIndex struct {
	Version int                    `json:"version"`
	Runs    map[string]archivedRun `json:"runs"`
}

type archivedRun struct {
	GraphID   string           `json:"graph_id,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
	Usage     *workerapi.Usage `json:"usage,omitempty"`
}

func (store *agentRunStore) archiveIndexPath() string {
	return filepath.Join(store.archiveDir, "index.json")
}

// openArchiveLocked loads the archive index. A run present both live and in the index was being archived when the
// process stopped; the live copy wins and is archived again later, which rewrites the same file.
func (store *agentRunStore) openArchiveLocked() error {
	store.archived = map[string]archivedRun{}
	if store.archiveDir == "" {
		return nil
	}
	var index runArchiveIndex
	exists, err := loadStateFile(store.archiveIndexPath(), &index)
	if err != nil {
		return fmt.Errorf("load agent run archive index: %w", err)
	}
	if exists && index.Runs != nil {
		store.archived = index.Runs
	}
	return nil
}

// archivedLocked reads one archived run, or reports that there is none.
func (store *agentRunStore) archivedLocked(id string) (agentRun, bool) {
	if _, archived := store.archived[id]; !archived {
		return agentRun{}, false
	}
	if store.archiveDir == "" {
		item, exists := store.archive[id]
		return item, exists
	}
	var item agentRun
	exists, err := loadStateFileWithLimit(filepath.Join(store.archiveDir, id+".json"), &item, maxStoredRunBytes)
	if err != nil || !exists {
		log.Printf("could not read archived agent run %s: %v", id, err)
		return agentRun{}, false
	}
	return item, true
}

// settled reports whether a run can no longer change: it is not running, and either its WorkGraph has finished or,
// for a run outside any graph, it has been idle long enough that nothing will act on it again.
func settled(item agentRun, finishedGraphs map[string]bool, now time.Time) bool {
	if activeRun(item) || item.PublishOnly {
		return false
	}
	if item.GraphID != "" {
		return finishedGraphs[item.GraphID] && now.Sub(item.UpdatedAt) >= archiveIdleGraphRun
	}
	// An open pull request may still be merged through Zenchron, which records on the run.
	if item.PullRequestURL != "" && item.MergeAudit == nil && item.Status == "succeeded" {
		return false
	}
	return now.Sub(item.UpdatedAt) >= archiveIdleStandaloneRun
}

// archiveSettled moves settled runs, oldest first, out of live state into the archive (#744). Each run is written to
// its own file and the index before it leaves live state, so an interruption at any point loses nothing: a run is
// always live, archived, or both, and both resolves to the live copy. Nothing is deleted. finishedGraphs is computed
// by the caller from the graph store, which is locked before this store.
func (store *agentRunStore) archiveSettled(finishedGraphs map[string]bool) (int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	now := time.Now().UTC()
	var ids []string
	for id, item := range store.items {
		if settled(item, finishedGraphs, now) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	slices.SortFunc(ids, func(a, b string) int { return store.items[a].UpdatedAt.Compare(store.items[b].UpdatedAt) })
	index := runArchiveIndex{Version: stateFileVersion, Runs: make(map[string]archivedRun, len(store.archived)+len(ids))}
	for id, entry := range store.archived {
		index.Runs[id] = entry
	}
	for _, id := range ids {
		item := store.items[id]
		if store.archiveDir == "" {
			if store.archive == nil {
				store.archive = map[string]agentRun{}
			}
			store.archive[id] = item
		} else {
			if err := ensurePrivateDirectory(store.archiveDir); err != nil {
				return 0, fmt.Errorf("create the agent run archive: %w", err)
			}
			if err := writeStateFileWithLimit(filepath.Join(store.archiveDir, id+".json"), item, maxStoredRunBytes); err != nil {
				return 0, fmt.Errorf("archive agent run %s: %w", id, err)
			}
		}
		index.Runs[id] = archivedRun{GraphID: item.GraphID, CreatedAt: item.CreatedAt, Usage: item.Usage}
	}
	if store.archiveDir != "" {
		if err := writeStateFile(store.archiveIndexPath(), index); err != nil {
			return 0, fmt.Errorf("save the agent run archive index: %w", err)
		}
	}
	store.archived = index.Runs
	previous := make(map[string]agentRun, len(ids))
	for _, id := range ids {
		previous[id] = store.items[id]
		delete(store.items, id)
	}
	if err := store.persistLocked(); err != nil {
		for id, item := range previous {
			store.items[id] = item
		}
		return 0, fmt.Errorf("save live agent runs after archiving: %w", err)
	}
	return len(ids), nil
}

// showRun answers GET /api/v1/agent-runs/{id}: a live or an archived run, marked as such, for callers who may see
// its repository.
func (store *agentRunStore) showRun(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	store.mu.Lock()
	item, live := store.items[id]
	archived := false
	if !live {
		item, archived = store.archivedLocked(id)
	}
	store.mu.Unlock()
	if (!live && !archived) || !accessFor(r).allows(item.Repository) {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		agentRun
		Archived bool `json:"archived,omitempty"`
	}{publicAgentRun(item), archived})
}

// graphUsage returns the creation time and usage of every run of a WorkGraph, live or archived, without reading
// archived records: what cost rollups need.
func (store *agentRunStore) graphUsage(graphID string) map[string]archivedRun {
	store.mu.Lock()
	defer store.mu.Unlock()
	usage := map[string]archivedRun{}
	for id, item := range store.items {
		if item.GraphID == graphID {
			usage[id] = archivedRun{GraphID: graphID, CreatedAt: item.CreatedAt, Usage: item.Usage}
		}
	}
	for id, entry := range store.archived {
		if _, live := usage[id]; !live && entry.GraphID == graphID {
			usage[id] = entry
		}
	}
	return usage
}
