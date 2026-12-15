package main

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// graphArchiveIndex is the index.json of archives written before the index became an append-only log (#744): read
// once at startup and never rewritten. archivedGraph entries name every archived WorkGraph with what listings, rollups
// and engineering context need from it, so they read no archived record. Costs and usage are not repeated here: they
// come from the agent run archive index.
type graphArchiveIndex struct {
	Version int                      `json:"version"`
	Graphs  map[string]archivedGraph `json:"graphs"`
	// Log names index.jsonl once the log exists; see markLegacyIndex.
	Log string `json:"log,omitempty"`
}

type archivedGraph struct {
	ObjectiveID     string    `json:"objective_id"`
	Repository      string    `json:"repository"`
	Status          string    `json:"status"`
	PlanRevision    int       `json:"plan_revision"`
	CreatedAt       time.Time `json:"created_at"`
	PullRequestURLs []string  `json:"pull_request_urls,omitempty"`
	// RecoversGraphID is the graph this archived one recovered (#992), so a recovery is never taken twice.
	RecoversGraphID string `json:"recovers_graph_id,omitempty"`
	// FindingsIndexed marks an entry recorded with its findings; an entry from before this field is read from its
	// record when a producer's context needs its findings.
	FindingsIndexed bool `json:"findings_indexed,omitempty"`
	// WithdrawalsExcluded marks an entry indexed without withdrawn review comments (#1031).
	WithdrawalsExcluded bool `json:"withdrawals_excluded,omitempty"`
	// WithdrawalsUnproven marks an entry indexed from an archived record that does not prove its withdrawals were
	// recorded (no WithdrawalsRecorded): its inline comment findings teach nothing, and it is not read again.
	WithdrawalsUnproven bool             `json:"withdrawals_unproven,omitempty"`
	Findings            []indexedFinding `json:"findings,omitempty"`
}

// teachableFindings are the entry's findings that may teach. An entry indexed before withdrawn review comments were
// left out may still carry one (#1031), so until it is indexed again from a record that proves its withdrawals its
// GitHub inline comment findings, the only ones their author can withdraw, teach nothing.
func (entry archivedGraph) teachableFindings() []indexedFinding {
	if !entry.withdrawalsUnknown() {
		return entry.Findings
	}
	return slices.DeleteFunc(slices.Clone(entry.Findings), func(finding indexedFinding) bool {
		return inlineCommentFinding(finding.Title)
	})
}

// withdrawalsUnknown reports whether the entry was indexed before withdrawn review comments were left out, or from a
// record that does not prove its withdrawals, and carries an inline comment finding that may have been withdrawn.
func (entry archivedGraph) withdrawalsUnknown() bool {
	return !entry.WithdrawalsExcluded && slices.ContainsFunc(entry.Findings, func(finding indexedFinding) bool {
		return inlineCommentFinding(finding.Title)
	})
}

// indexedFinding is what a producer's engineering context shows of a finding, recorded at archive time so a claim
// reads no archived graph record.
type indexedFinding struct {
	File      string    `json:"file"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	Addressed bool      `json:"addressed,omitempty"`
}

// maxIndexedFindings is how many of its newest findings an archived graph's index entry keeps.
// ponytail: an archived graph's older findings beyond 50 leave engineering context; raise it or index by file if
// reviews routinely report more.
const maxIndexedFindings = 50

// findings lists the graph's findings, newest first; on files only, when files is given. A review comment its author
// withdrew is no finding: it teaches no lesson and is no earlier finding (#1031).
func (graph *workGraph) findings(files []string) []indexedFinding {
	var found []indexedFinding
	for index, message := range graph.Messages {
		if message.Type != messageFinding || message.ReviewCommentWithdrawn || (files != nil && !slices.Contains(files, message.File)) {
			continue
		}
		found = append(found, indexedFinding{File: message.File, Title: promptLine(message.Title, maxContextTitleSize),
			CreatedAt: message.CreatedAt, Addressed: graph.answered(index, message)})
	}
	slices.SortStableFunc(found, func(a, b indexedFinding) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return found
}

// archiveEntry is the index entry a live graph is archived with. Every binary records withdrawals on live graphs.
func (graph *workGraph) archiveEntry() archivedGraph {
	entry := graph.summary()
	entry.FindingsIndexed, entry.WithdrawalsExcluded = true, true
	entry.Findings = graph.findings(nil)
	entry.Findings = entry.Findings[:min(len(entry.Findings), maxIndexedFindings)]
	return entry
}

// archivedRecordEntry is the index entry of a graph read from its archived record. Only a record that proves its
// withdrawals were recorded (#1031) is marked as excluding them; one last written by an older binary, which dropped
// withdrawals of archived comments, stays unknown so its inline comment findings teach nothing.
func (graph *workGraph) archivedRecordEntry() archivedGraph {
	entry := graph.archiveEntry()
	entry.WithdrawalsExcluded, entry.WithdrawalsUnproven = graph.WithdrawalsRecorded, !graph.WithdrawalsRecorded
	return entry
}

func (graph *workGraph) summary() archivedGraph {
	entry := archivedGraph{ObjectiveID: graph.ObjectiveID, Repository: graph.Repository, Status: graph.Status,
		RecoversGraphID: graph.RecoversGraphID,
		PlanRevision:    graph.PlanRevision, CreatedAt: graph.CreatedAt}
	for _, unit := range graph.Units {
		if unit.PullRequestURL != "" && !slices.Contains(entry.PullRequestURLs, unit.PullRequestURL) {
			entry.PullRequestURLs = append(entry.PullRequestURLs, unit.PullRequestURL)
		}
	}
	return entry
}

func (store *workGraphStore) graphArchiveIndexPath() string {
	return filepath.Join(store.archiveDir, "index.jsonl")
}

// indexArchivedLocked records an archived graph's entry in memory, including the per-repository lookup.
func (store *workGraphStore) indexArchivedLocked(id string, entry archivedGraph) {
	if _, known := store.archived[id]; !known {
		store.archivedByRepository[entry.Repository] = append(store.archivedByRepository[entry.Repository], id)
	}
	store.archived[id] = entry
}

// openGraphArchiveLocked loads the archive index. A graph present both live and in the index was being archived when
// the process stopped; the live copy wins and is archived again later, which rewrites the same file.
func (store *workGraphStore) openGraphArchiveLocked() error {
	store.archived, store.archivedByRepository = map[string]archivedGraph{}, map[string][]string{}
	if store.archiveDir == "" {
		return nil
	}
	var legacy graphArchiveIndex
	if _, err := loadStateFile(filepath.Join(store.archiveDir, "index.json"), &legacy); err != nil {
		return fmt.Errorf("load work graph archive index: %w", err)
	}
	entries := map[string]archivedGraph{}
	maps.Copy(entries, legacy.Graphs)
	if err := loadIndexLog(store.graphArchiveIndexPath(), entries); err != nil {
		return fmt.Errorf("load work graph archive index: %w", err)
	}
	for _, id := range slices.Sorted(maps.Keys(entries)) {
		store.indexArchivedLocked(id, entries[id])
	}
	return nil
}

// reindexArchivedLocked records entries again with their findings, so a graph archived before findings were indexed
// is read from its record once (#744). A failed append is logged and changes nothing in memory: a later claim reads
// the record and tries again. The caller holds store.mu.
func (store *workGraphStore) reindexArchivedLocked(entries map[string]archivedGraph) {
	if len(entries) == 0 {
		return
	}
	if store.archiveDir != "" {
		if err := appendIndexLog(store.graphArchiveIndexPath(), entries); err != nil {
			log.Printf("re-index archived work graphs with their findings: %v", err)
			return
		}
	}
	for id, entry := range entries {
		store.indexArchivedLocked(id, entry)
	}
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
		item, exists := store.archive[id+".json"].(*workGraph)
		if !exists {
			return nil, true, fmt.Errorf("archived work graph %s is missing", id)
		}
		return item, true, nil
	}
	item, exists, err := readArchivedGraphRecord(store.archiveDir, id)
	if err == nil && !exists {
		err = fmt.Errorf("its record is missing")
	}
	if err != nil {
		return nil, true, fmt.Errorf("read archived work graph %s: %w", id, err)
	}
	return item, true, nil
}

// readArchivedGraphRecord reads one archived graph's record from archiveDir; exists is false when it has none. It
// touches no store state, so a reader can call it after releasing store.mu.
func readArchivedGraphRecord(archiveDir, id string) (*workGraph, bool, error) {
	var item workGraph
	exists, err := loadStateFileWithLimit(filepath.Join(archiveDir, id+".json"), &item, maxGraphStateFileSize)
	if err != nil || !exists {
		return nil, exists, err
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

// archiveFinishedLocked moves finished graphs, then finished plans, out of live state into the archive (#744). Each
// record is written to its own file, and each graph to the index, before it leaves live state, so an interruption at
// any point loses nothing: a record is always live, archived, or both, and both resolves to the live copy. Nothing is
// deleted. The caller holds store.mu.
func (store *workGraphStore) archiveFinishedLocked() (int, error) {
	now := time.Now().UTC()
	var ids []string
	for id, graph := range store.graphs {
		if store.archivableLocked(graph, now) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	entries := make(map[string]archivedGraph, len(ids))
	for _, id := range ids {
		record := *store.graphs[id]
		record.WithdrawalsRecorded = true
		graph := &record
		if err := store.writeArchivedLocked(id+".json", graph); err != nil {
			return 0, fmt.Errorf("archive work graph %s: %w", id, err)
		}
		entries[id] = graph.archiveEntry()
	}
	if store.archiveDir != "" && len(entries) > 0 {
		if err := appendIndexLog(store.graphArchiveIndexPath(), entries); err != nil {
			return 0, fmt.Errorf("save the work graph archive index: %w", err)
		}
	}
	previousGraphs := make(map[string]*workGraph, len(ids))
	for _, id := range ids {
		store.indexArchivedLocked(id, entries[id])
		previousGraphs[id] = store.graphs[id]
		delete(store.graphs, id)
	}
	previousPlans, err := store.archiveFinishedPlansLocked()
	if err != nil {
		maps.Copy(store.graphs, previousGraphs)
		return 0, err
	}
	indexed, err := store.indexArchivedPlansLocked()
	if err != nil {
		maps.Copy(store.graphs, previousGraphs)
		maps.Copy(store.plans, previousPlans)
		return 0, err
	}
	if len(previousGraphs) == 0 && len(previousPlans) == 0 && indexed == 0 {
		return 0, nil
	}
	if err := store.persistLocked(); err != nil {
		maps.Copy(store.graphs, previousGraphs)
		for objectiveID, plans := range previousPlans {
			store.plans[objectiveID] = plans
		}
		return 0, fmt.Errorf("save live work graphs after archiving: %w", err)
	}
	return len(ids), nil
}

// writeArchivedLocked stores one archived record under name, in memory when the store has no path.
func (store *workGraphStore) writeArchivedLocked(name string, record any) error {
	if store.archiveDir == "" {
		if store.archive == nil {
			store.archive = map[string]any{}
		}
		store.archive[name] = record
		return nil
	}
	path := filepath.Join(store.archiveDir, name)
	if err := ensureDurableDirectory(filepath.Dir(path)); err != nil {
		return fmt.Errorf("create the work graph archive: %w", err)
	}
	return writeStateFileWithLimit(path, record, maxGraphStateFileSize)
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
