package main

import (
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #60 / #815 capability 6: a failure recorded twice in a repository reaches that repository's planner as advice with
// its counts; an isolated failure and another repository's failures do not.
func TestRecurringRepositoryFailuresReachThePlanner(t *testing.T) {
	harness := newGraphHarness(t)
	settled := func(id, repository, reason string) {
		run := maximalAgentRun(id)
		run.Repository, run.Status, run.TerminationReason, run.VerifySource, run.GraphID = repository, "failed", reason, false, ""
		harness.store.mu.Lock()
		harness.store.items[id] = run
		harness.store.mu.Unlock()
	}
	settled("f0000000000000000000000000000001", "github.com/acme/platform", workerapi.TerminationMergeConflict)
	// The second conflict is archived: lessons read archived outcomes from the index, and a live copy is not counted twice.
	archivedOutcome := runOutcome{Repository: "github.com/acme/platform", Status: "failed", Role: roleProducer,
		TerminationReason: workerapi.TerminationMergeConflict}
	harness.store.mu.Lock()
	harness.store.archived["f0000000000000000000000000000002"] = archivedRun{Outcome: &archivedOutcome}
	harness.store.archived["f0000000000000000000000000000001"] = archivedRun{Outcome: &archivedOutcome}
	harness.store.mu.Unlock()
	settled("f0000000000000000000000000000003", "github.com/acme/platform", workerapi.TerminationWallClock)
	settled("f0000000000000000000000000000004", "github.com/other/repo", workerapi.TerminationVerification)
	settled("f0000000000000000000000000000005", "github.com/other/repo", workerapi.TerminationVerification)
	plan, response := harness.propose(`{"project_id":"` + testProjectID + `","planner_agent_id":"` + harness.reviewer.ID + `"}`)
	if response.StatusCode != 201 || plan.PlannerRunID == "" {
		t.Fatalf("planner proposal: HTTP %d", response.StatusCode)
	}
	command := harness.claim()
	if command.ID != plan.PlannerRunID || !strings.Contains(command.Prompt, "- integration_conflict: 2 of 3 recorded runs") ||
		!strings.Contains(command.Prompt, "disjoint owns") {
		t.Fatalf("planner prompt lacks the recurring integration conflict:\n%s", command.Prompt)
	}
	if strings.Contains(command.Prompt, "timeout:") || strings.Contains(command.Prompt, "verification_failure") {
		t.Fatalf("planner prompt carries an isolated failure or another repository's:\n%s", command.Prompt)
	}
}

func TestFailureLessonsNeedRecurrence(t *testing.T) {
	one := []runOutcome{{Status: "failed", TerminationReason: workerapi.TerminationProviderExit},
		{Status: "succeeded", TerminationReason: workerapi.TerminationCompleted}}
	if lessons := failureLessons(one); len(lessons) != 0 {
		t.Fatalf("an isolated failure became a lesson: %v", lessons)
	}
}
