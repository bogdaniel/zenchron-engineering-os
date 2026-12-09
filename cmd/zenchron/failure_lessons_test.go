package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #60 / #815 capability 6: a failure recorded twice in a repository reaches that repository's planner as advice with
// its counts; an isolated failure and another repository's failures do not.
func TestRecurringRepositoryFailuresReachThePlanner(t *testing.T) {
	harness := newGraphHarness(t)
	// Lessons come only from WorkGraph runs of objectives the planner's proposer may see (#815). The graph is cancelled
	// so its own queued runs do not stand before the planner run.
	graphID := harness.start(harness.reviewedPlan()).ID
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graphID+"/cancel", ""); response.Code >= 300 {
		t.Fatalf("cancel graph: HTTP %d", response.Code)
	}
	settled := func(id, repository, reason string) {
		run := maximalAgentRun(id)
		run.Repository, run.Status, run.TerminationReason, run.VerifySource, run.GraphID = repository, "failed", reason, false, graphID
		harness.store.mu.Lock()
		harness.store.items[id] = run
		harness.store.mu.Unlock()
	}
	settled("f0000000000000000000000000000001", "github.com/acme/platform", workerapi.TerminationMergeConflict)
	// The second conflict is archived: lessons read archived outcomes from the index, and a live copy is not counted twice.
	archivedOutcome := runOutcome{Repository: "github.com/acme/platform", Status: "failed", Role: roleProducer,
		TerminationReason: workerapi.TerminationMergeConflict}
	harness.store.mu.Lock()
	harness.store.archived["f0000000000000000000000000000002"] = archivedRun{GraphID: graphID, Outcome: &archivedOutcome}
	harness.store.archived["f0000000000000000000000000000001"] = archivedRun{GraphID: graphID, Outcome: &archivedOutcome}
	harness.store.mu.Unlock()
	settled("f0000000000000000000000000000003", "github.com/acme/platform", workerapi.TerminationWallClock)
	settled("f0000000000000000000000000000004", "github.com/other/repo", workerapi.TerminationVerification)
	settled("f0000000000000000000000000000005", "github.com/other/repo", workerapi.TerminationVerification)
	plan, response := harness.propose(`{"project_id":"` + testProjectID + `","planner_agent_id":"` + harness.reviewer.ID + `"}`)
	if response.StatusCode != 201 || plan.PlannerRunID == "" {
		t.Fatalf("planner proposal: HTTP %d", response.StatusCode)
	}
	command := harness.claim()
	if command.ID != plan.PlannerRunID || !strings.Contains(command.Prompt, "- integration_conflict: 2 of ") ||
		!strings.Contains(command.Prompt, "disjoint owns") {
		t.Fatalf("planner prompt (run %s, planner %s) lacks the recurring integration conflict:\n%s", command.ID, plan.PlannerRunID, command.Prompt)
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

// Lessons never carry work of objectives the reader may not see: an outsider with access to the repository but not to
// the objective gets none, while the objective's own reader does (#815).
func TestPlanningLessonsComeOnlyFromVisibleObjectives(t *testing.T) {
	harness := newGraphHarness(t)
	graphID := harness.start(harness.reviewedPlan()).ID
	for _, id := range []string{"f0000000000000000000000000000011", "f0000000000000000000000000000012"} {
		run := maximalAgentRun(id)
		run.Repository, run.Status, run.TerminationReason, run.VerifySource, run.GraphID =
			"github.com/acme/platform", "failed", workerapi.TerminationMergeConflict, false, graphID
		harness.store.mu.Lock()
		harness.store.items[id] = run
		harness.store.mu.Unlock()
	}
	lessons := func(access requestAccess) string {
		graphs := harness.store.graphs
		graphs.mu.Lock()
		defer graphs.mu.Unlock()
		var context strings.Builder
		writePlanningLessons(&context, graphs.repositoryLessonsLocked(access, "github.com/acme/platform", time.Now().UTC()))
		return context.String()
	}
	if !strings.Contains(lessons(requestAccess{}), "integration_conflict: 2 of 2") {
		t.Fatalf("visible work did not teach: %q", lessons(requestAccess{}))
	}
	outsider := requestAccess{enforced: true, user: "outsider", repositories: []string{"github.com/acme/platform"}}
	if text := lessons(outsider); strings.Contains(text, "integration_conflict") {
		t.Fatalf("an outsider's planner learned from a hidden objective: %q", text)
	}
}
