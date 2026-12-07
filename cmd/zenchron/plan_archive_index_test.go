package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func readLiveWorkGraphState(t *testing.T, path string) workGraphState {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state workGraphState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

// planArchiveHarness stores three plans of an open objective: two finished drafts and the latest proposal.
func planArchiveHarness(t *testing.T) (*graphHarness, *workGraphStore) {
	t.Helper()
	harness := newGraphHarness(t)
	graphs := harness.store.graphs
	graphs.archiveDir = graphs.path + ".archive"
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	graphs.plans[harness.objectiveID] = []objectivePlan{
		{ObjectiveID: harness.objectiveID, Revision: 1, Status: planInvalid, planProposal: planProposal{Summary: "First"}},
		{ObjectiveID: harness.objectiveID, Revision: 2, Status: planInvalid, planProposal: planProposal{Summary: "Second"}},
		{ObjectiveID: harness.objectiveID, Revision: 3, Status: planProposed, planProposal: planProposal{Summary: "Third"}},
	}
	if err := graphs.persistLocked(); err != nil {
		t.Fatal(err)
	}
	return harness, graphs
}

func (harness *graphHarness) reopenGraphs(t *testing.T) *workGraphStore {
	t.Helper()
	graphs := harness.store.graphs
	reopened, err := openWorkGraphStore(graphs.path, harness.store, graphs.objectives, graphs.agents, graphs.workflows)
	if err != nil {
		t.Fatal(err)
	}
	harness.store.graphs = reopened
	return reopened
}

func archivePass(t *testing.T, graphs *workGraphStore) {
	t.Helper()
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	if _, err := graphs.archiveFinishedLocked(); err != nil {
		t.Fatal(err)
	}
}

// wantPlans checks every revision resolves, in order, with its content and archived mark.
func wantPlans(t *testing.T, graphs *workGraphStore, objectiveID string, archived ...bool) {
	t.Helper()
	graphs.mu.Lock()
	plans, err := graphs.plansLocked(objectiveID)
	graphs.mu.Unlock()
	summaries := []string{"First", "Second", "Third"}
	if err != nil || len(plans) != len(archived) {
		t.Fatalf("plans = %v %+v", err, plans)
	}
	for index, plan := range plans {
		if plan.Revision != index+1 || plan.Summary != summaries[index] || plan.Archived != archived[index] {
			t.Fatalf("plan %d = %+v, want %s archived %t", index+1, plan, summaries[index], archived[index])
		}
	}
}

// #744: archived plans leave live state entirely, indexed by objective and revision in plans/index.jsonl, and resolve
// by revision across a restart; live state keeps only the plans unfinished work needs.
func TestArchivedPlansLeaveLiveState(t *testing.T) {
	harness, graphs := planArchiveHarness(t)
	archivePass(t, graphs)
	live := readLiveWorkGraphState(t, graphs.path)
	if plans := live.Plans[harness.objectiveID]; len(plans) != 1 || plans[0].Revision != 3 || live.ArchivedPlans != 2 {
		t.Fatalf("live plans after archiving = %+v (archived %d), want only the proposal", plans, live.ArchivedPlans)
	}
	graphs = harness.reopenGraphs(t)
	wantPlans(t, graphs, harness.objectiveID, true, true, false)
	archivePass(t, graphs)
	lines, _ := os.ReadFile(graphs.planIndexPath())
	if count := strings.Count(string(lines), "\n"); count != 2 {
		t.Fatalf("a second pass appended again: %d index lines", count)
	}

	// A stub whose status changes after it was indexed stays live until the next pass indexes it again.
	graphs.mu.Lock()
	graphs.plans[harness.objectiveID][0].Status = planSuperseded
	err := graphs.persistLocked()
	graphs.mu.Unlock()
	if err != nil || len(readLiveWorkGraphState(t, graphs.path).Plans[harness.objectiveID]) != 2 {
		t.Fatalf("changed stub not kept live: %v", err)
	}
	if reopened := harness.reopenGraphs(t); reopened.plans[harness.objectiveID][0].Status != planSuperseded {
		t.Fatal("the changed stub lost its status across a restart")
	}
	archivePass(t, harness.store.graphs)
	graphs = harness.reopenGraphs(t)
	if len(readLiveWorkGraphState(t, graphs.path).Plans[harness.objectiveID]) != 1 ||
		graphs.plans[harness.objectiveID][0].Status != planSuperseded {
		t.Fatal("the changed stub was not indexed again")
	}

	// A lost index entry is a gap in the revisions and fails startup loudly, never a renumbered plan.
	if err := os.WriteFile(graphs.planIndexPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openWorkGraphStore(graphs.path, harness.store, graphs.objectives, graphs.agents, graphs.workflows); err == nil ||
		!strings.Contains(err.Error(), "gap") {
		t.Fatalf("open with a lost plan index entry: %v, want a gap error", err)
	}
}

// #744: a crash after the index append but before live state is saved keeps the live copy, and the next pass archives
// it again; a failed index write leaves the plans live and unchanged; stubs kept live by an earlier version move out.
func TestPlanArchiveRecoversFromInterruptionsAndMigratesStubs(t *testing.T) {
	harness, graphs := planArchiveHarness(t)
	before, err := os.ReadFile(graphs.path)
	if err != nil {
		t.Fatal(err)
	}

	// A failed index write: nothing leaves live state, in memory or on disk.
	if err := os.MkdirAll(graphs.planIndexPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	graphs.mu.Lock()
	_, err = graphs.archiveFinishedLocked()
	graphs.mu.Unlock()
	if err == nil {
		t.Fatal("archiving with an unwritable plan index succeeded")
	}
	wantPlans(t, graphs, harness.objectiveID, false, false, false)
	if after, _ := os.ReadFile(graphs.path); string(after) != string(before) {
		t.Fatal("a failed archive pass changed live state")
	}
	if err := os.Remove(graphs.planIndexPath()); err != nil {
		t.Fatal(err)
	}

	// Interrupted between the index append and saving live state: the old live file still holds full plans.
	archivePass(t, graphs)
	if err := os.WriteFile(graphs.path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	graphs = harness.reopenGraphs(t)
	wantPlans(t, graphs, harness.objectiveID, false, false, false)
	archivePass(t, graphs)
	graphs = harness.reopenGraphs(t)
	wantPlans(t, graphs, harness.objectiveID, true, true, false)
	if plans := readLiveWorkGraphState(t, graphs.path).Plans[harness.objectiveID]; len(plans) != 1 {
		t.Fatalf("live plans after recovery = %+v", plans)
	}

	// Migration: stubs an earlier version kept in live state, with records but no index, still resolve, then move out.
	graphs.mu.Lock()
	stubbed := map[string][]objectivePlan{harness.objectiveID: slices.Clone(graphs.plans[harness.objectiveID])}
	graphs.mu.Unlock()
	if err := os.RemoveAll(filepath.Dir(graphs.planIndexPath())); err != nil {
		t.Fatal(err)
	}
	for _, plan := range stubbed[harness.objectiveID][:2] {
		full := plan
		full.planProposal.Summary = map[int]string{1: "First", 2: "Second"}[plan.Revision]
		if err := ensureDurableDirectory(filepath.Join(graphs.archiveDir, "plans")); err != nil {
			t.Fatal(err)
		}
		if err := writeStateFileWithLimit(filepath.Join(graphs.archiveDir, archivedPlanName(plan.ObjectiveID, plan.Revision)),
			full, maxGraphStateFileSize); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeStateFile(graphs.path, workGraphState{Version: stateFileVersion, Plans: stubbed,
		Graphs: map[string]*workGraph{}}); err != nil {
		t.Fatal(err)
	}
	graphs = harness.reopenGraphs(t)
	wantPlans(t, graphs, harness.objectiveID, true, true, false)
	archivePass(t, graphs)
	if plans := readLiveWorkGraphState(t, graphs.path).Plans[harness.objectiveID]; len(plans) != 1 {
		t.Fatalf("migrated stubs still live: %+v", plans)
	}
	wantPlans(t, harness.reopenGraphs(t), harness.objectiveID, true, true, false)
}

func TestPlanArchiveRejectsInvalidIndexEntries(t *testing.T) {
	for _, line := range []string{
		`{"id":"abc-0","entry":{"objective_id":"abc","revision":0,"archived":true}}`,
		`{"id":"not-hex-1","entry":{"objective_id":"not-hex","revision":1,"archived":true}}`,
	} {
		store := &workGraphStore{archiveDir: t.TempDir()}
		if err := ensureDurableDirectory(filepath.Dir(store.planIndexPath())); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(store.planIndexPath(), []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := store.openPlanArchiveLocked(nil); err == nil || !strings.Contains(err.Error(), "invalid entry") {
			t.Fatalf("index line %s: err = %v", line, err)
		}
	}
}
