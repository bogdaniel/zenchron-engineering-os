package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #744: once an objective is closed and its graph archived, its finished plan's content moves to the archive. Live
// state keeps only a stub, so it stays bounded; the plan list, delivery report, delegated-merge plan binding and
// product environment still resolve it, across a restart; a missing record is an error, never a missing plan; and an
// unreadable archived graph is a visible warning on the product environment, not a failed page.
func TestFinishedPlansAreArchivedAndStayResolvable(t *testing.T) {
	harness := newGraphHarness(t)
	graphs := harness.store.graphs
	graphs.archiveDir = graphs.path + ".archive"
	productID := strings.Repeat("d", 32)
	objectives := graphs.objectives
	objectives.products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	item := objectives.items[harness.objectiveID]
	item.ProductID = productID
	objectives.items[harness.objectiveID] = item
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "",
			"review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	api := harness.claimUnit("api")
	harness.report(api, workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Output: "Done.",
		Verification: workerapi.VerificationPassed, Result: `{"handoff":{"summary":"api"}}`})
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/cancel", ""); response.Code >= http.StatusBadRequest {
		t.Fatalf("cancel graph returned HTTP %d: %s", response.Code, response.Body.String())
	}
	run, _ := harness.store.get(api.ID)
	listPlans := func() ([]objectivePlan, int) {
		response := harness.call(http.MethodGet, "/api/v1/objectives/"+harness.objectiveID+"/plans", "")
		var plans []objectivePlan
		_ = json.NewDecoder(response.Body).Decode(&plans)
		return plans, response.Code
	}
	environment := func() (productEnvironment, int) {
		response := harness.call(http.MethodGet, "/api/v1/products/"+productID+"/environment", "")
		var body productEnvironment
		_ = json.NewDecoder(response.Body).Decode(&body)
		return body, response.Code
	}

	// The latest plan of an open objective stays live even after its graph is archived.
	harness.ageArchivable()
	for range 3 {
		graphs.reconcileAll()
		harness.ageArchivable()
	}
	if _, live := graphs.graphs[graph.ID]; live || graphs.plans[harness.objectiveID][0].Archived {
		t.Fatal("want the graph archived and the open objective's latest plan live")
	}
	plansBefore, _ := listPlans()
	_, reportBefore := harness.deliveryReport(graph.ID)
	fullPlan, _ := json.Marshal(graphs.plans[harness.objectiveID][0])

	// Once the objective is closed, its finished plan follows its graph.
	item = objectives.items[harness.objectiveID]
	item.Status, item.Progress = "cancelled", 0
	objectives.items[harness.objectiveID] = item
	graphs.reconcileAll()
	stub := graphs.plans[harness.objectiveID][0]
	if !stub.Archived || len(stub.Units) != 0 || stub.GraphID != graph.ID || stub.Hash != graph.PlanHash {
		t.Fatalf("finished plan not reduced to its stub in live state: %+v", stub)
	}
	stubBytes, _ := json.Marshal(stub)
	t.Logf("finished plan in live state: %d -> %d bytes; live state %d bytes", len(fullPlan), len(stubBytes), fileSize(t, graphs.path))
	if len(stubBytes) > 1<<10 {
		t.Fatalf("an archived plan still takes %d bytes of live state, want at most 1 KiB", len(stubBytes))
	}

	// Every reference resolves with its content.
	if plans, code := listPlans(); code != http.StatusOK || len(plans) != 1 || len(plans[0].Units) != len(plansBefore[0].Units) ||
		plans[0].Summary != plansBefore[0].Summary || plans[0].Hash != plansBefore[0].Hash {
		t.Fatalf("plan list of an archived plan = %d %+v, want %+v", code, plans, plansBefore)
	}
	if _, body := harness.deliveryReport(graph.ID); body != reportBefore {
		t.Fatalf("report changed by archiving its plan:\n%s\n%s", reportBefore, body)
	}
	if plan, _, bound := graphs.planOf(run); !bound || len(plan.Units) != 4 {
		t.Fatal("the archived plan no longer binds its graph's run")
	}
	if env, code := environment(); code != http.StatusOK || len(env.History) != 1 || env.History[0].ApprovedBy != localOperator ||
		env.Objectives[0].PlanRevisions != 1 || env.HistoryWarning != "" {
		t.Fatalf("environment after archiving the plan = %d %+v", code, env)
	}

	// Across a restart the archived plan is still read from its record; a missing record is an error.
	reopened, err := openWorkGraphStore(graphs.path, harness.store, graphs.objectives, graphs.agents, graphs.workflows)
	if err != nil {
		t.Fatal(err)
	}
	reopened.mu.Lock()
	restored, found, err := reopened.planLocked(harness.objectiveID, 1)
	reopened.mu.Unlock()
	if err != nil || !found || !restored.Archived || len(restored.Units) != 4 {
		t.Fatalf("archived plan after restart: %v %t %+v", err, found, restored)
	}
	if live := readLiveWorkGraphState(t, graphs.path); len(live.Plans[harness.objectiveID]) != 0 || live.ArchivedPlans != 1 {
		t.Fatalf("live state still holds the archived plan: %+v", live.Plans)
	}
	// Every reader resolves it from the restarted store, which holds no copy of the plan in live state.
	harness.store.graphs, graphs = reopened, reopened
	if plans, code := listPlans(); code != http.StatusOK || len(plans) != 1 || plans[0].Summary != plansBefore[0].Summary {
		t.Fatalf("plan list after restart = %d %+v", code, plans)
	}
	if _, body := harness.deliveryReport(graph.ID); body != reportBefore {
		t.Fatalf("report changed across a restart:\n%s\n%s", reportBefore, body)
	}
	if plan, _, bound := graphs.planOf(run); !bound || len(plan.Units) != 4 {
		t.Fatal("the archived plan no longer binds its graph's run after a restart")
	}
	if env, code := environment(); code != http.StatusOK || len(env.History) != 1 || env.History[0].ApprovedBy != localOperator {
		t.Fatalf("environment after restart = %d %+v", code, env)
	}
	if err := os.Remove(filepath.Join(graphs.archiveDir, archivedPlanName(harness.objectiveID, 1))); err != nil {
		t.Fatal(err)
	}
	if _, code := listPlans(); code != http.StatusInternalServerError {
		t.Fatalf("plan list with a missing archived plan = %d, want 500", code)
	}
	if _, _, bound := graphs.planOf(run); bound {
		t.Fatal("a missing archived plan still bound the run")
	}

	// An unreadable archived graph is named on the product environment instead of failing it.
	if err := os.WriteFile(filepath.Join(graphs.archiveDir, graph.ID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if env, code := environment(); code != http.StatusOK || env.HistoryWarning != historyUnreadableWarning || len(env.History) != 0 {
		t.Fatalf("environment with an unreadable archived graph = %d %+v", code, env)
	}
}

// writeIndexLines writes count index lines of entry to path, past maxStateFileSize.
func writeIndexLines(t *testing.T, path string, entry any, count int) {
	t.Helper()
	var lines bytes.Buffer
	for index := range count {
		line, err := json.Marshal(indexLine[any]{ID: fmt.Sprintf("%032x", index), Entry: entry})
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(append(line, '\n'))
	}
	if lines.Len() <= maxStateFileSize {
		t.Fatalf("index of %d bytes does not exceed the state file limit", lines.Len())
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, lines.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// #744: an archive index larger than any state file limit still opens, alongside an index.json from before the log; an
// append interrupted mid-line is cut off and later appends stay readable; a corrupt line fails loudly.
func TestArchiveIndexesNeverBlockStartup(t *testing.T) {
	cost := 0.25
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	runPath := filepath.Join(t.TempDir(), "agent-runs.json")
	runIndex := filepath.Join(runPath+".archive", "index.jsonl")
	runCount := maxStateFileSize/150 + 1
	writeIndexLines(t, runIndex, archivedRun{GraphID: strings.Repeat("a", 32), CreatedAt: created,
		Usage: &workerapi.Usage{InputTokens: 1000, OutputTokens: 100, CostUSD: &cost}}, runCount)
	if err := writeStateFile(filepath.Join(runPath+".archive", "index.json"), runArchiveIndex{Version: stateFileVersion,
		Runs: map[string]archivedRun{strings.Repeat("f", 32): {CreatedAt: created}}}); err != nil {
		t.Fatal(err)
	}
	runs, err := openAgentRunStore(runPath, nil, nil)
	if err != nil || len(runs.archived) != runCount+1 {
		t.Fatalf("opening a %d-byte run archive index: %v, %d entries", fileSize(t, runIndex), err, len(runs.archived))
	}

	graphPath := filepath.Join(t.TempDir(), "work-graphs.json")
	graphIndex := filepath.Join(graphPath+".archive", "index.jsonl")
	finding := indexedFinding{File: "src/app.go", Title: "Handle the empty input", CreatedAt: created}
	graphCount := maxStateFileSize/300 + 1
	writeIndexLines(t, graphIndex, archivedGraph{ObjectiveID: strings.Repeat("b", 32), Repository: "github.com/acme/shop",
		Status: graphCompleted, PlanRevision: 1, CreatedAt: created, FindingsIndexed: true, Findings: []indexedFinding{finding}}, graphCount)
	graphs, err := openWorkGraphStore(graphPath, nil, nil, nil, nil)
	if err != nil || len(graphs.archived) != graphCount || len(graphs.archivedByRepository["github.com/acme/shop"]) != graphCount {
		t.Fatalf("opening a %d-byte graph archive index: %v, %d entries", fileSize(t, graphIndex), err, len(graphs.archived))
	}

	// An append cut off mid-line is dropped at startup; its record was still live, so it is archived again.
	size := fileSize(t, graphIndex)
	torn, err := os.OpenFile(graphIndex, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := torn.WriteString(`{"id":"cut`); err != nil {
		t.Fatal(err)
	}
	torn.Close()
	if graphs, err = openWorkGraphStore(graphPath, nil, nil, nil, nil); err != nil || len(graphs.archived) != graphCount ||
		fileSize(t, graphIndex) != size {
		t.Fatalf("reopening after an interrupted append: %v, %d entries, %d bytes", err, len(graphs.archived), fileSize(t, graphIndex))
	}
	if err := appendIndexLog(graphIndex, map[string]archivedGraph{strings.Repeat("c", 32): {Repository: "github.com/acme/shop",
		Status: graphCancelled, CreatedAt: created}}); err != nil {
		t.Fatal(err)
	}
	if graphs, err = openWorkGraphStore(graphPath, nil, nil, nil, nil); err != nil || len(graphs.archived) != graphCount+1 {
		t.Fatalf("reopening after a later append: %v, %d entries", err, len(graphs.archived))
	}

	// A corrupt line that is not the last is reported, never skipped.
	if err := os.WriteFile(graphIndex, []byte("not json\n"+`{"id":"x","entry":{}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openWorkGraphStore(graphPath, nil, nil, nil, nil); err == nil {
		t.Fatal("a corrupt archive index line was skipped")
	}
}

// failingIndexFile writes half of what it is given to the real index file, then fails, like a full disk.
type failingIndexFile struct{ *os.File }

func (file failingIndexFile) Write(data []byte) (int, error) {
	written, _ := file.File.Write(data[:len(data)/2])
	return written, errors.New("no space left on device")
}

// uncuttableIndexFile also fails to cut the partial line back off.
type uncuttableIndexFile struct{ failingIndexFile }

func (uncuttableIndexFile) Truncate(int64) error { return errors.New("input/output error") }

// #744 review: a failed append is cut back to the size before it, so the next append starts on a line of its own and
// the log still opens; an index.json from before the log is marked so a binary that predates the log refuses it.
func TestArchiveIndexAppendSurvivesAFailedWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "index.jsonl")
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	legacyID, failedID, laterID := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	if err := writeStateFile(filepath.Join(dir, "index.json"), runArchiveIndex{Version: stateFileVersion,
		Runs: map[string]archivedRun{legacyID: {GraphID: "legacy", CreatedAt: created}}}); err != nil {
		t.Fatal(err)
	}
	if err := appendIndexLog(path, map[string]archivedRun{legacyID: {GraphID: "log", CreatedAt: created}}); err != nil {
		t.Fatal(err)
	}
	size := fileSize(t, path)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	line := []byte(`{"id":"` + failedID + `","entry":{"created_at":"2026-01-02T03:04:05Z"}}` + "\n")
	err = appendIndexBytes(failingIndexFile{file}, size, line)
	file.Close()
	if err == nil || fileSize(t, path) != size {
		t.Fatalf("failed append = %v, index %d bytes, want an error and %d bytes", err, fileSize(t, path), size)
	}
	if err := appendIndexLog(path, map[string]archivedRun{laterID: {CreatedAt: created}}); err != nil {
		t.Fatal(err)
	}
	entries := map[string]archivedRun{}
	if err := loadIndexLog(path, entries); err != nil || len(entries) != 2 {
		t.Fatalf("index after a failed then a successful append: %v, %d entries", err, len(entries))
	}
	if _, failed := entries[failedID]; failed {
		t.Fatal("the failed append left its entry in the index")
	}

	// #975: the cut fails too, so the partial line stays. A retry in the same process must remove it before
	// appending; a complete last line that only lacks its newline is kept.
	retriedID := strings.Repeat("d", 32)
	if file, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0); err != nil {
		t.Fatal(err)
	}
	line = []byte(`{"id":"` + retriedID + `","entry":{"created_at":"2026-01-02T03:04:05Z"}}` + "\n")
	size = fileSize(t, path)
	err = appendIndexBytes(uncuttableIndexFile{failingIndexFile{file}}, size, line)
	file.Close()
	if err == nil || fileSize(t, path) == size {
		t.Fatalf("failed append with a failed cut = %v, index %d bytes", err, fileSize(t, path))
	}
	if err := appendIndexLog(path, map[string]archivedRun{retriedID: {CreatedAt: created}}); err != nil {
		t.Fatal(err)
	}
	entries = map[string]archivedRun{}
	if err := loadIndexLog(path, entries); err != nil || len(entries) != 3 {
		t.Fatalf("index after a retry over a partial line: %v, %d entries", err, len(entries))
	}
	if err := os.Truncate(path, fileSize(t, path)-1); err != nil {
		t.Fatal(err)
	}
	if err := appendIndexLog(path, map[string]archivedRun{failedID: {CreatedAt: created}}); err != nil {
		t.Fatal(err)
	}
	entries = map[string]archivedRun{}
	if err := loadIndexLog(path, entries); err != nil || len(entries) != 4 {
		t.Fatalf("index after appending to a line without its newline: %v, %d entries", err, len(entries))
	}

	// The legacy index.json still loads in this binary and names the log, so a binary from before the log refuses it.
	var current runArchiveIndex
	if _, err := loadStateFile(filepath.Join(dir, "index.json"), &current); err != nil || current.Log != "index.jsonl" ||
		current.Runs[legacyID].GraphID != "legacy" {
		t.Fatalf("marked index.json = %v %+v", err, current)
	}
	var older struct {
		Version int                    `json:"version"`
		Runs    map[string]archivedRun `json:"runs"`
	}
	if _, err := loadStateFile(filepath.Join(dir, "index.json"), &older); err == nil {
		t.Fatal("a binary from before the log would read the marked index.json without noticing the log")
	}
}

// #744 review: an id in both the legacy index.json and the log resolves to the log's entry, for runs and graphs.
func TestArchiveIndexLogWinsOverLegacyIndex(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	id := strings.Repeat("e", 32)
	runPath := filepath.Join(t.TempDir(), "agent-runs.json")
	if err := ensurePrivateDirectory(runPath + ".archive"); err != nil {
		t.Fatal(err)
	}
	if err := writeStateFile(filepath.Join(runPath+".archive", "index.json"), runArchiveIndex{Version: stateFileVersion,
		Runs: map[string]archivedRun{id: {GraphID: "legacy", CreatedAt: created}}}); err != nil {
		t.Fatal(err)
	}
	if err := appendIndexLog(filepath.Join(runPath+".archive", "index.jsonl"), map[string]archivedRun{id: {GraphID: "log", CreatedAt: created}}); err != nil {
		t.Fatal(err)
	}
	runs, err := openAgentRunStore(runPath, nil, nil)
	if err != nil || len(runs.archived) != 1 || runs.archived[id].GraphID != "log" {
		t.Fatalf("run archive with the id in both indexes: %v %+v", err, runs.archived)
	}

	graphPath := filepath.Join(t.TempDir(), "work-graphs.json")
	if err := ensurePrivateDirectory(graphPath + ".archive"); err != nil {
		t.Fatal(err)
	}
	if err := writeStateFile(filepath.Join(graphPath+".archive", "index.json"), graphArchiveIndex{Version: stateFileVersion,
		Graphs: map[string]archivedGraph{id: {Repository: "github.com/acme/shop", Status: graphCancelled, CreatedAt: created}}}); err != nil {
		t.Fatal(err)
	}
	if err := appendIndexLog(filepath.Join(graphPath+".archive", "index.jsonl"), map[string]archivedGraph{id: {
		Repository: "github.com/acme/shop", Status: graphCompleted, CreatedAt: created}}); err != nil {
		t.Fatal(err)
	}
	graphs, err := openWorkGraphStore(graphPath, nil, nil, nil, nil)
	if err != nil || len(graphs.archived) != 1 || graphs.archived[id].Status != graphCompleted ||
		len(graphs.archivedByRepository["github.com/acme/shop"]) != 1 {
		t.Fatalf("graph archive with the id in both indexes: %v %+v", err, graphs.archived)
	}
}

// #744 review: a finished plan that never had a graph is archived too and still resolves with its content.
func TestPlanWithoutAGraphIsArchived(t *testing.T) {
	harness := newGraphHarness(t)
	graphs := harness.store.graphs
	graphs.archiveDir = graphs.path + ".archive"
	graphs.mu.Lock()
	graphs.plans[harness.objectiveID] = []objectivePlan{
		{ObjectiveID: harness.objectiveID, Revision: 1, Status: planInvalid, Problems: []string{"no units"},
			planProposal: planProposal{Summary: "First draft"}},
		{ObjectiveID: harness.objectiveID, Revision: 2, Status: planProposed, planProposal: planProposal{Summary: "Second"}},
	}
	_, err := graphs.archiveFinishedLocked()
	stub := graphs.plans[harness.objectiveID][0]
	restored, found, readErr := graphs.planLocked(harness.objectiveID, 1)
	latest := graphs.plans[harness.objectiveID][1]
	graphs.mu.Unlock()
	if err != nil || !stub.Archived || stub.Summary != "" || stub.GraphID != "" {
		t.Fatalf("plan without a graph after archiving: %v %+v", err, stub)
	}
	if readErr != nil || !found || restored.Summary != "First draft" || len(restored.Problems) != 1 {
		t.Fatalf("archived plan without a graph = %v %t %+v", readErr, found, restored)
	}
	if latest.Archived {
		t.Fatal("the proposed plan was archived")
	}
}
