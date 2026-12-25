package main

import (
	"fmt"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	// maxStoredRunBytes bounds one run's stored JSON with every field at its validated maximum, measured by
	// TestMaximalRunFitsItsStorageBound at about 451 KB (#743).
	maxStoredRunBytes = 512 << 10
	// maxLiveRuns is how many runs live state may hold so that all of them can reach their maximum, plus the one being
	// admitted, within the run state file. Finished runs move to the archive to make room (#744).
	maxLiveRuns = maxAgentRunStateFileSize/maxStoredRunBytes - 1
	// archiveIdle is how long a settled run stays live after its last change, so delivery reconciliation and anything
	// else scanning recent live runs has seen it first; those scans run on every reconcile.
	archiveIdle = time.Hour
)

// runArchiveIndex names every archived run with what rollups need from it: its WorkGraph, creation time and provider
// usage. Costs and usage are summed from the index alone; a run's full record is read only when it is asked for.
// Archives written before the index became an append-only log (#744) keep their index.json, read once at startup and
// never rewritten; new entries go to index.jsonl.
type runArchiveIndex struct {
	Version int                    `json:"version"`
	Runs    map[string]archivedRun `json:"runs"`
	// Log names index.jsonl once the log exists; see markLegacyIndex.
	Log string `json:"log,omitempty"`
}

type archivedRun struct {
	GraphID   string           `json:"graph_id,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
	Usage     *workerapi.Usage `json:"usage,omitempty"`
	// Outcome is what agent evaluation reads (#815); absent for runs archived before it was recorded.
	Outcome *runOutcome `json:"outcome,omitempty"`
}

func (store *agentRunStore) archiveIndexPath() string {
	return filepath.Join(store.archiveDir, "index.jsonl")
}

// openArchiveLocked loads the archive index. A run present both live and in the index was being archived when the
// process stopped; the live copy wins and is archived again later, which rewrites the same file.
func (store *agentRunStore) openArchiveLocked() error {
	store.archived = map[string]archivedRun{}
	if store.archiveDir == "" {
		return nil
	}
	var legacy runArchiveIndex
	exists, err := loadStateFile(filepath.Join(store.archiveDir, "index.json"), &legacy)
	if err != nil {
		return fmt.Errorf("load agent run archive index: %w", err)
	}
	if exists && legacy.Runs != nil {
		store.archived = legacy.Runs
	}
	if err := loadIndexLog(store.archiveIndexPath(), store.archived); err != nil {
		return fmt.Errorf("load agent run archive index: %w", err)
	}
	return nil
}

// checkArchiveRecordsLocked refuses a lost index log. It runs once live state is loaded.
func (store *agentRunStore) checkArchiveRecordsLocked() error {
	err := refuseOrphanedRecords(store.archiveDir, func(id string) bool {
		_, live := store.items[id]
		_, archived := store.archived[id]
		return live || archived || !validHexID(id)
	})
	if err != nil {
		return fmt.Errorf("load agent run archive: %w", err)
	}
	return nil
}

// archivedLocked reads one archived run. found is false when the run was never archived; an archived run whose record
// cannot be read is an error, never reported as missing, so evidence is not silently skipped.
func (store *agentRunStore) archivedLocked(id string) (agentRun, bool, error) {
	if _, archived := store.archived[id]; !archived {
		return agentRun{}, false, nil
	}
	if store.archiveDir == "" {
		item, exists := store.archive[id]
		if !exists {
			return agentRun{}, true, fmt.Errorf("archived agent run %s is missing", id)
		}
		return item, true, nil
	}
	var item agentRun
	exists, err := loadStateFileWithLimit(filepath.Join(store.archiveDir, id+".json"), &item, maxStoredRunBytes)
	if err == nil && !exists {
		err = fmt.Errorf("its record is missing")
	}
	if err != nil {
		return agentRun{}, true, fmt.Errorf("read archived agent run %s: %w", id, err)
	}
	return item, true, nil
}

// settled reports whether a run can no longer change: it is not running or publishing; an unmerged pull request it
// opened is closed only by a merge recorded here, so such a run stays live; a merged graph run's delivery is already
// recorded on its work item; its WorkGraph is completed or cancelled (a failed graph can still be retried); and it has
// been idle long enough that every scan of recent live runs has seen it.
func settled(item agentRun, finishedGraphs, deliveredRuns map[string]bool, now time.Time) bool {
	switch {
	case activeRun(item) || item.PublishOnly:
		return false
	case item.PullRequestURL != "" && item.MergeAudit == nil && item.Status == "succeeded":
		return false
	case item.GraphID != "" && item.MergeAudit != nil && !deliveredRuns[item.ID]:
		return false
	case item.GraphID != "" && !finishedGraphs[item.GraphID]:
		return false
	}
	return now.Sub(item.UpdatedAt) >= archiveIdle
}

// archiveSettled moves settled runs, oldest first, out of live state into the archive (#744). Each run is written to
// its own file and the index before it leaves live state, so an interruption at any point loses nothing: a run is
// always live, archived, or both, and both resolves to the live copy. Nothing is deleted. finishedGraphs is computed
// by the caller from the graph store, which is locked before this store, as is evidence: what finished graphs recorded
// about each run's unit (#820), kept in the run's outcome.
func (store *agentRunStore) archiveSettled(finishedGraphs, deliveredRuns map[string]bool, evidence map[string]unitEvidence) (int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	now := time.Now().UTC()
	var ids []string
	for id, item := range store.items {
		if settled(item, finishedGraphs, deliveredRuns, now) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	slices.SortFunc(ids, func(a, b string) int { return store.items[a].UpdatedAt.Compare(store.items[b].UpdatedAt) })
	if store.archived == nil {
		store.archived = map[string]archivedRun{}
	}
	entries := make(map[string]archivedRun, len(ids))
	for _, id := range ids {
		item := store.items[id]
		if store.archiveDir == "" {
			if store.archive == nil {
				store.archive = map[string]agentRun{}
			}
			store.archive[id] = item
		} else {
			if err := ensureDurableDirectory(store.archiveDir); err != nil {
				return 0, fmt.Errorf("create the agent run archive: %w", err)
			}
			if err := writeStateFileWithLimit(filepath.Join(store.archiveDir, id+".json"), item, maxStoredRunBytes); err != nil {
				return 0, fmt.Errorf("archive agent run %s: %w", id, err)
			}
		}
		entry := archivedRun{GraphID: item.GraphID, CreatedAt: item.CreatedAt, Usage: item.totalUsage()}
		if outcome, settled := outcomeOf(item); settled {
			if unit, recorded := evidence[id]; recorded {
				outcome.Review = &unit
			}
			entry.Outcome = &outcome
		}
		entries[id] = entry
	}
	if store.archiveDir != "" {
		if err := appendIndexLog(store.archiveIndexPath(), entries); err != nil {
			return 0, fmt.Errorf("save the agent run archive index: %w", err)
		}
	}
	maps.Copy(store.archived, entries)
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
	archived, err := false, error(nil)
	if !live {
		item, archived, err = store.archivedLocked(id)
	}
	store.mu.Unlock()
	if err != nil {
		log.Printf("%v", err)
		http.Error(w, "the archived run could not be read", http.StatusInternalServerError)
		return
	}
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
			usage[id] = archivedRun{GraphID: graphID, CreatedAt: item.CreatedAt, Usage: item.totalUsage()}
		}
	}
	for id, entry := range store.archived {
		if _, live := usage[id]; !live && entry.GraphID == graphID {
			usage[id] = entry
		}
	}
	return usage
}

// hasLiveRuns reports whether any run of a WorkGraph is still in live state.
func (store *agentRunStore) hasLiveRuns(graphID string) bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, item := range store.items {
		if item.GraphID == graphID {
			return true
		}
	}
	return false
}
