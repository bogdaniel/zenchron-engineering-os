package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #744: settled runs of finished WorkGraphs move to the archive; every reference keeps resolving, across a restart,
// usage totals are unchanged, archived runs refuse changes, and an interrupted archive pass loses nothing.
func TestSettledRunsAreArchivedAndStayResolvable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json")
	store := newAgentRunStore(newWorkerRegistry(), newAgentProfileStore())
	store.path, store.archiveDir = path, path+".archive"
	old := time.Now().UTC().Add(-2 * archiveIdle)
	cost := 0.25
	run := func(id, graph, status string, updated time.Time) agentRun {
		item := maximalAgentRun(id)
		item.GraphID, item.Status, item.UpdatedAt = graph, status, updated
		item.Usage = &workerapi.Usage{InputTokens: new(int64(100)), OutputTokens: new(int64(10)), CostUSD: &cost}
		return item
	}
	finished, active := "1111111111111111111111111111111a", "2222222222222222222222222222222b"
	settledID, recentID, activeID := "a0000000000000000000000000000001", "a0000000000000000000000000000002", "a0000000000000000000000000000003"
	store.items[settledID] = run(settledID, finished, "succeeded", old)
	store.items[recentID] = run(recentID, finished, "succeeded", time.Now().UTC())
	store.items[activeID] = run(activeID, active, "succeeded", old)
	if err := store.persistLocked(); err != nil {
		t.Fatal(err)
	}
	usageBefore := summarizeStoredRunUsage(store)

	// A merged run whose delivery is not recorded yet stays live; once recorded, it settles.
	if archived, err := store.archiveSettled(map[string]bool{finished: true}, nil, nil); err != nil || archived != 0 {
		t.Fatalf("archive before the delivery was recorded = %d, %v", archived, err)
	}
	if archived, err := store.archiveSettled(map[string]bool{finished: true}, map[string]bool{settledID: true}, nil); err != nil || archived != 1 {
		t.Fatalf("archive = %d, %v; want only the idle run of the finished graph", archived, err)
	}
	if _, live := store.items[settledID]; live || len(store.items) != 2 {
		t.Fatalf("live runs after archiving: %d", len(store.items))
	}
	if after := summarizeStoredRunUsage(store); *after.CostUSD != *usageBefore.CostUSD || after.Runs != usageBefore.Runs {
		t.Fatalf("usage changed by archiving: %#v -> %#v", usageBefore, after)
	}
	if _, status, _ := store.update(settledID, func(*agentRun) (int, string) { return 0, "" }); status != http.StatusConflict {
		t.Fatalf("changing an archived run = %d, want 409", status)
	}

	reopened, err := openAgentRunStore(path, store.registry, store.agents)
	if err != nil {
		t.Fatal(err)
	}
	if item, exists := reopened.get(settledID); !exists || item.Evidence[0].Summary == "" || item.MergeAudit == nil {
		t.Fatalf("archived run after restart: exists %t", exists)
	}
	if runs := reopened.unitRuns(finished); len(runs) != 2 {
		t.Fatalf("graph history after restart has %d runs, want the live and the archived one", len(runs))
	}
	if usage := reopened.graphUsage(finished); usage[settledID].Usage == nil || *usage[settledID].Usage.CostUSD != cost {
		t.Fatalf("archived usage not in the rollup: %#v", usage[settledID])
	}
	// Agent evaluation reads archived runs from the index alone (#815).
	if outcome := reopened.archived[settledID].Outcome; outcome == nil || outcome.Status != "succeeded" || outcome.Usage == nil {
		t.Fatalf("archived outcome after restart = %#v", outcome)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/agent-runs/"+settledID, nil)
	request.SetPathValue("id", settledID)
	reopened.showRun(response, request)
	var shown struct {
		ID       string `json:"id"`
		Archived bool   `json:"archived"`
	}
	if err := json.NewDecoder(response.Body).Decode(&shown); err != nil || shown.ID != settledID || !shown.Archived {
		t.Fatalf("GET archived run = %d %#v %v", response.Code, shown, err)
	}

	// Interrupted pass: the index and record were written but live state was not; the live copy wins and the next
	// pass archives it again without duplicating anything.
	reopened.items[settledID] = run(settledID, finished, "succeeded", old)
	if err := reopened.persistLocked(); err != nil {
		t.Fatal(err)
	}
	again, err := openAgentRunStore(path, store.registry, store.agents)
	if err != nil {
		t.Fatal(err)
	}
	if _, live := again.items[settledID]; !live {
		t.Fatal("the live copy of a run caught mid-archive was lost")
	}
	if archived, err := again.archiveSettled(map[string]bool{finished: true}, map[string]bool{settledID: true}, nil); err != nil || archived != 1 || len(again.archived) != 1 {
		t.Fatalf("re-archiving = %d, %v; index holds %d", archived, err, len(again.archived))
	}
}

// #744: archiving a run does not return it to a delegation's monthly run budget.
func TestArchivedRunsStillCountAgainstTheMonthlyBudget(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	objectives := harness.store.graphs.objectives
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
	harness.report(api, workerapi.AgentRunResult{Status: "failed", BaseCommit: commit(9), Error: "The provider crashed."})
	before := harness.store.graphs.monthRunsOfProduct(productID)
	runs := harness.store
	runs.mu.Lock()
	run := runs.items[api.ID]
	run.UpdatedAt = time.Now().UTC().Add(-2 * archiveIdle)
	runs.items[api.ID] = run
	runs.mu.Unlock()
	if archived, err := runs.archiveSettled(map[string]bool{graph.ID: true}, nil, nil); err != nil || archived != 1 {
		t.Fatalf("archive = %d, %v", archived, err)
	}
	if after := harness.store.graphs.monthRunsOfProduct(productID); before != 1 || after != before {
		t.Fatalf("monthly runs %d before archiving, %d after", before, after)
	}
}

// #744: what stays live and what settles, and an unreadable archive is an error, not a missing run.
func TestSettledPredicateAndUnreadableArchive(t *testing.T) {
	old := time.Now().UTC().Add(-2 * archiveIdle)
	base := agentRun{Status: "succeeded", UpdatedAt: old}
	openPR := base
	openPR.GraphID, openPR.PullRequestURL = "g", "https://github.com/acme/shop/pull/1"
	standalone := base
	failedGraph := base
	failedGraph.GraphID = "failed-graph"
	running := base
	running.Status = "running"
	finished := map[string]bool{"g": true}
	for name, test := range map[string]struct {
		run  agentRun
		want bool
	}{"open pull request": {openPR, false}, "standalone, idle": {standalone, true}, "graph not finished": {failedGraph, false},
		"running": {running, false}} {
		if got := settled(test.run, finished, nil, time.Now().UTC()); got != test.want {
			t.Errorf("%s: settled = %t, want %t", name, got, test.want)
		}
	}

	path := filepath.Join(t.TempDir(), "agent-runs.json")
	store := newAgentRunStore(newWorkerRegistry(), newAgentProfileStore())
	store.path, store.archiveDir = path, path+".archive"
	id := "a0000000000000000000000000000009"
	item := maximalAgentRun(id)
	item.MergeAudit, item.UpdatedAt = nil, old
	store.items[id] = item
	if archived, err := store.archiveSettled(nil, nil, nil); err != nil || archived != 1 {
		t.Fatalf("archive standalone = %d, %v", archived, err)
	}
	if err := os.Remove(filepath.Join(store.archiveDir, id+".json")); err != nil {
		t.Fatal(err)
	}
	if _, exists := store.get(id); exists {
		t.Fatal("an unreadable archived run was returned")
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/agent-runs/"+id, nil)
	request.SetPathValue("id", id)
	store.showRun(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("GET an unreadable archived run = %d, want 500", response.Code)
	}
}
