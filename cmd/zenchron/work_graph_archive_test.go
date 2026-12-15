package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// ageArchivable makes every run and graph idle long enough to archive, standing in for an hour passing.
func (harness *graphHarness) ageArchivable() {
	old := time.Now().UTC().Add(-2 * archiveIdle)
	harness.store.mu.Lock()
	for id, item := range harness.store.items {
		item.UpdatedAt = old
		harness.store.items[id] = item
	}
	harness.store.mu.Unlock()
	harness.store.graphs.mu.Lock()
	for _, graph := range harness.store.graphs.graphs {
		graph.UpdatedAt = old
	}
	harness.store.graphs.mu.Unlock()
}

func (harness *graphHarness) deliveryRow() childDelivery {
	row := childDelivery{ID: harness.objectiveID}
	harness.store.graphs.mu.Lock()
	harness.store.graphs.addEvidenceLocked(&row)
	harness.store.graphs.mu.Unlock()
	return row
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// #744: a finished WorkGraph whose runs are archived moves out of live state; its report, delivery evidence, costs,
// plan binding and direct lookup resolve unchanged across a restart, it refuses changes, an interrupted pass recovers,
// and a second pass archives nothing twice.
func TestFinishedWorkGraphsAreArchivedAndStayResolvable(t *testing.T) {
	harness := newGraphHarness(t)
	graphs := harness.store.graphs
	graphs.archiveDir = graphs.path + ".archive"
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "",
			"review-api"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate")))
	cost := 0.5
	api := harness.claimUnit("api")
	harness.report(api, workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Output: "Done.",
		Verification: workerapi.VerificationPassed, Result: `{"handoff":{"summary":"api"}}`,
		Usage: &workerapi.Usage{InputTokens: new(int64(1000)), OutputTokens: new(int64(100)), CostUSD: &cost}})
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/cancel", ""); response.Code >= http.StatusBadRequest {
		t.Fatalf("cancel graph returned HTTP %d: %s", response.Code, response.Body.String())
	}
	run, _ := harness.store.get(api.ID)

	// A recent graph stays live; once idle, its runs are archived first and the graph follows.
	graphs.reconcileAll()
	if _, live := graphs.graphs[graph.ID]; !live {
		t.Fatal("a graph changed within the last hour was archived")
	}
	harness.ageArchivable()
	_, bodyBefore := harness.deliveryReport(graph.ID)
	rowBefore := harness.deliveryRow()
	liveBefore := fileSize(t, graphs.path)
	for range 3 {
		graphs.reconcileAll()
		harness.ageArchivable()
	}
	if _, live := graphs.graphs[graph.ID]; live || len(graphs.archived) != 1 {
		t.Fatalf("finished graph still live; %d archived", len(graphs.archived))
	}
	liveAfter := fileSize(t, graphs.path)
	if liveAfter >= liveBefore {
		t.Fatalf("live work graph state did not shrink: %d -> %d bytes", liveBefore, liveAfter)
	}
	t.Logf("live work graph state %d -> %d bytes", liveBefore, liveAfter)
	if listed := decodeList[workGraph](t, harness.call(http.MethodGet, "/api/v1/work-graphs", "")); len(listed) != 0 {
		t.Fatalf("archived graph is still listed as live: %d", len(listed))
	}

	// Every reference resolves, and nothing a reader sees changed.
	if _, body := harness.deliveryReport(graph.ID); body != bodyBefore {
		t.Fatalf("report of the archived graph changed:\n%s\n%s", bodyBefore, body)
	}
	if row := harness.deliveryRow(); row.CostUSD != rowBefore.CostUSD || row.InputTokens != rowBefore.InputTokens ||
		row.CostKnownRuns != rowBefore.CostKnownRuns || row.UsageUnknownRuns != rowBefore.UsageUnknownRuns ||
		len(row.GraphIDs) != 1 || row.GraphIDs[0] != graph.ID {
		t.Fatalf("delivery evidence changed by archiving: %+v -> %+v", rowBefore, row)
	}
	if plan, _, bound := graphs.planOf(run); !bound || plan.GraphID != graph.ID {
		t.Fatal("the archived graph's run no longer resolves its approved plan")
	}
	shown := harness.call(http.MethodGet, "/api/v1/work-graphs/"+graph.ID, "")
	var archived struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Archived bool   `json:"archived"`
	}
	if err := json.NewDecoder(shown.Body).Decode(&archived); err != nil || archived.ID != graph.ID ||
		archived.Status != graphCancelled || !archived.Archived {
		t.Fatalf("GET archived graph = %d %+v %v", shown.Code, archived, err)
	}
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/cancel", ""); response.Code != http.StatusConflict {
		t.Fatalf("changing an archived graph = %d, want 409", response.Code)
	}

	// Across a restart the archive is reloaded; a pass interrupted before live state was saved leaves the graph in
	// both places, the live copy wins, and the next pass archives it again without a duplicate.
	reopened, err := openWorkGraphStore(graphs.path, harness.store, graphs.objectives, graphs.agents, graphs.workflows)
	if err != nil {
		t.Fatal(err)
	}
	reopened.mu.Lock()
	restored, wasArchived, err := reopened.graphLocked(graph.ID)
	if err != nil || !wasArchived || restored.ID != graph.ID {
		t.Fatalf("archived graph after restart: %v %t", err, wasArchived)
	}
	reopened.graphs[graph.ID] = restored
	if err := reopened.persistLocked(); err != nil {
		t.Fatal(err)
	}
	if again, wasArchived, _ := reopened.graphLocked(graph.ID); wasArchived || again != restored {
		t.Fatal("the live copy did not win over the archived one")
	}
	if count, err := reopened.archiveFinishedLocked(); err != nil || count != 1 || len(reopened.archived) != 1 {
		t.Fatalf("recovering the interrupted pass = %d, %v; %d archived", count, err, len(reopened.archived))
	}
	if count, err := reopened.archiveFinishedLocked(); err != nil || count != 0 {
		t.Fatalf("second pass = %d, %v; want nothing archived twice", count, err)
	}

	// When live state cannot be saved, the graph stays live and the archive files written for it are harmless.
	reopened.graphs[graph.ID] = restored
	livePath := reopened.path
	reopened.path = t.TempDir()
	if count, err := reopened.archiveFinishedLocked(); err == nil || count != 0 {
		t.Fatalf("archiving with unsavable live state = %d, %v; want an error", count, err)
	}
	if again, wasArchived, err := reopened.graphLocked(graph.ID); err != nil || wasArchived || again != restored {
		t.Fatalf("after a failed save the graph is not live: archived=%t %v", wasArchived, err)
	}
	reopened.path = livePath
	if count, err := reopened.archiveFinishedLocked(); err != nil || count != 1 {
		t.Fatalf("archiving again after the failed save = %d, %v", count, err)
	}
	reopened.mu.Unlock()

	// An unreadable archived record is an error, never a missing graph.
	if err := os.Remove(filepath.Join(graphs.archiveDir, graph.ID+".json")); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/work-graphs/"+graph.ID, nil)
	request.SetPathValue("id", graph.ID)
	reopened.showGraph(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("GET graph with a missing archive record = %d, want 500", response.Code)
	}
}
