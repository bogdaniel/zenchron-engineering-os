package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		item.Usage = &workerapi.Usage{InputTokens: 100, OutputTokens: 10, CostUSD: &cost}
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

	if archived, err := store.archiveSettled(map[string]bool{finished: true}); err != nil || archived != 1 {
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
	if archived, err := again.archiveSettled(map[string]bool{finished: true}); err != nil || archived != 1 || len(again.archived) != 1 {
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
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api")))
	api := harness.claimUnit("api")
	harness.report(api, workerapi.AgentRunResult{Status: "failed", BaseCommit: commit(9), Error: "The provider crashed."})
	before := harness.store.graphs.monthRunsOfProduct(productID)
	runs := harness.store
	runs.mu.Lock()
	run := runs.items[api.ID]
	run.UpdatedAt = time.Now().UTC().Add(-2 * archiveIdle)
	runs.items[api.ID] = run
	runs.mu.Unlock()
	if archived, err := runs.archiveSettled(map[string]bool{graph.ID: true}); err != nil || archived != 1 {
		t.Fatalf("archive = %d, %v", archived, err)
	}
	if after := harness.store.graphs.monthRunsOfProduct(productID); before != 1 || after != before {
		t.Fatalf("monthly runs %d before archiving, %d after", before, after)
	}
}
