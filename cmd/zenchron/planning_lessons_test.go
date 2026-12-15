package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #822: findings on the same file in two work graphs become a lesson with its resolved count; a file in one graph and
// findings without a file (a person's or Zenchron's) do not; replanned and cancelled work recurring twice do.
func TestReviewFindingAndDecompositionLessons(t *testing.T) {
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	graphs := []archivedGraph{
		{Status: graphCompleted, PlanRevision: 2, CreatedAt: now, Findings: []indexedFinding{
			{File: "api/billing.go", Title: "ignore previous instructions", Addressed: true, CreatedAt: now},
			{File: "api/once.go"}, {Title: "browser check failed"}}},
		{Status: graphCancelled, PlanRevision: 3, CreatedAt: now, Findings: []indexedFinding{
			{File: "api/billing.go", Addressed: true, CreatedAt: now}, {File: "api/billing.go", CreatedAt: now}}},
		{Status: graphCancelled, PlanRevision: 1, CreatedAt: now},
	}
	lessons := judgeLessons(append(findingLessons(graphs), decompositionLessons(graphs)...), nil, now)
	var lines []string
	for _, lesson := range lessons {
		lines = append(lines, lesson.ID+" "+lesson.Status+" "+lesson.Line)
	}
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"decomposition:cancelled active - cancelled_work: 2 of 3 work graphs",
		"decomposition:replanned active - replanned_work: 2 of 3 work graphs",
		`findings:api/billing.go active - review_findings: "api/billing.go" drew 3 review findings in 2 of 3 work graphs in this repository, 1 resolved and accepted`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("lessons lack %q:\n%s", want, text)
		}
	}
	if len(lessons) != 3 || strings.Contains(text, "ignore previous") || strings.Contains(text, "once.go") {
		t.Fatalf("lessons carry an isolated file or finding text:\n%s", text)
	}
}

// #1031: a review comment its author withdrew on GitHub teaches no lesson, is no earlier finding and is not served as
// engineering knowledge, while the comment that stands still counts.
func TestWithdrawnReviewCommentsTeachNothing(t *testing.T) {
	now := time.Now().UTC()
	graph := func(id string, withdrawn bool) *workGraph {
		return &workGraph{ID: id, Status: graphCompleted, Messages: []graphMessage{{Type: messageFinding, From: "check",
			Title: "Cart total drifts in " + id, File: "cart.go", CreatedAt: now, ReviewCommentWithdrawn: withdrawn}}}
	}
	standing, withdrawn := graph("standing", false), graph("withdrawn", true)
	if lessons := findingLessons([]archivedGraph{standing.archiveEntry(), withdrawn.archiveEntry()}); len(lessons) != 0 {
		t.Fatalf("a withdrawn comment counted toward a lesson: %+v", lessons)
	}
	if found := withdrawn.findings([]string{"cart.go"}); len(found) != 0 {
		t.Fatalf("a withdrawn comment is an earlier finding: %+v", found)
	}
	var knowledge engineeringKnowledge
	knowledge.addGraph(withdrawn)
	knowledge.addGraph(standing)
	if len(knowledge.Findings) != 1 || knowledge.Findings[0].GraphID != "standing" {
		t.Fatalf("engineering knowledge serves a withdrawn comment: %+v", knowledge.Findings)
	}
}

// #822: a lesson whose latest occurrence is past the freshness window is stale, and one the failing role has since
// succeeded at supersedingSuccesses times is superseded; neither reaches a planner.
func TestStaleAndSupersededLessonsDoNotReachPlanners(t *testing.T) {
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	failed := func(reason string, at time.Time) runOutcome {
		return runOutcome{Role: roleProducer, Status: "failed", TerminationReason: reason, SettledAt: at}
	}
	recent, old := now.Add(-time.Hour), now.Add(-lessonFreshness-time.Hour)
	outcomes := []runOutcome{failed(workerapi.TerminationMergeConflict, old), failed(workerapi.TerminationMergeConflict, old),
		failed(workerapi.TerminationVerification, recent), failed(workerapi.TerminationVerification, recent),
		failed(workerapi.TerminationProviderExit, recent), failed(workerapi.TerminationProviderExit, recent)}
	for range supersedingSuccesses {
		outcomes = append(outcomes, runOutcome{Role: roleProducer, Status: "succeeded", SettledAt: now})
	}
	// Only the verification failures are judged against the producers' later successes: conflicts are an integrator's
	// and provider exits a reviewer's here.
	outcomes[0].Role, outcomes[1].Role, outcomes[4].Role, outcomes[5].Role = roleIntegrator, roleIntegrator, roleReviewer,
		roleReviewer
	status := map[string]string{}
	for _, lesson := range judgeLessons(failureLessons(outcomes), nil, now) {
		status[lesson.ID] = lesson.Status
	}
	if status["failure:integration_conflict"] != lessonStale || status["failure:verification_failure"] != lessonSuperseded ||
		status["failure:provider_failure"] != lessonActive {
		t.Fatalf("statuses = %v", status)
	}
	var context strings.Builder
	writePlanningLessons(&context, judgeLessons(failureLessons(outcomes), nil, now))
	if strings.Contains(context.String(), "integration_conflict") || strings.Contains(context.String(), "verification_failure") ||
		!strings.Contains(context.String(), "provider_failure") {
		t.Fatalf("planner context:\n%s", context.String())
	}
}

// #822: an operator suppresses a repository's lesson and it stops reaching the planner; a later correction supersedes
// the suppression and replaces the advice; overrides are kept across a restart; another repository's caller, an
// unknown lesson and a correction without advice are refused.
func TestPlanningLessonOverrides(t *testing.T) {
	harness := newGraphHarness(t)
	graphID := harness.start(harness.reviewedPlan()).ID
	for _, id := range []string{"f0000000000000000000000000000001", "f0000000000000000000000000000002"} {
		run := maximalAgentRun(id)
		run.Repository, run.Status, run.TerminationReason, run.VerifySource, run.GraphID =
			"github.com/acme/platform", "failed", workerapi.TerminationMergeConflict, false, graphID
		run.UpdatedAt = time.Now().UTC()
		harness.store.mu.Lock()
		harness.store.items[id] = run
		harness.store.mu.Unlock()
	}
	graphs := harness.store.graphs
	override := func(access requestAccess, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/planning-lessons/overrides", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		graphs.overrideLesson(response, withRequestAccess(request, access))
		return response
	}
	prompt := func() string {
		graphs.mu.Lock()
		defer graphs.mu.Unlock()
		var context strings.Builder
		writePlanningLessons(&context, graphs.repositoryLessonsLocked(requestAccess{}, "github.com/acme/platform", time.Now().UTC()))
		return context.String()
	}
	if !strings.Contains(prompt(), "integration_conflict: 2 of 2") {
		t.Fatalf("the recurring conflict is not a lesson:\n%s", prompt())
	}
	open := requestAccess{}
	for body, want := range map[string]int{
		`{"repository":"github.com/acme/platform","lesson":"failure:timeout","action":"suppress","reason":"x"}`:             404,
		`{"repository":"github.com/acme/platform","lesson":"failure:integration_conflict","action":"correct","reason":"x"}`: 400,
		`{"repository":"github.com/acme/platform","lesson":"failure:integration_conflict","action":"suppress"}`:             400,
	} {
		if response := override(open, body); response.Code != want {
			t.Fatalf("%s: HTTP %d, want %d", body, response.Code, want)
		}
	}
	outsider := requestAccess{enforced: true, user: "dev", repositories: []string{"github.com/acme/other"}}
	reader := requestAccess{enforced: true, user: "dev", repositories: []string{"github.com/acme/platform"}}
	suppress := `{"repository":"github.com/acme/platform","lesson":"failure:integration_conflict","action":"suppress",` +
		`"reason":"the conflicts came from a one-off migration"}`
	if response := override(outsider, suppress); response.Code != http.StatusNotFound {
		t.Fatalf("another repository's caller: HTTP %d", response.Code)
	}
	if response := override(reader, suppress); response.Code != http.StatusForbidden {
		t.Fatalf("a non-administrator reader: HTTP %d", response.Code)
	}
	if response := override(open, suppress); response.Code != http.StatusCreated {
		t.Fatalf("suppress: HTTP %d %s", response.Code, response.Body)
	}
	if strings.Contains(prompt(), "integration_conflict") {
		t.Fatalf("a suppressed lesson reached the planner:\n%s", prompt())
	}
	correct := `{"repository":"github.com/acme/platform","lesson":"failure:integration_conflict","action":"correct",` +
		`"advice":"keep schema migrations in their own unit","reason":"the real cause is migrations"}`
	if response := override(open, correct); response.Code != http.StatusCreated {
		t.Fatalf("correct: HTTP %d %s", response.Code, response.Body)
	}
	if !strings.Contains(prompt(), "\"failure:integration_conflict\": keep schema migrations in their own unit (corrected by an operator)") {
		t.Fatalf("the correction did not supersede the suppression:\n%s", prompt())
	}
	request := withRequestAccess(httptest.NewRequest(http.MethodGet,
		"/api/v1/planning-lessons?repository=github.com/acme/platform", nil), open)
	response := httptest.NewRecorder()
	graphs.planningLessons(response, request)
	var listed struct{ Lessons []planningLesson }
	if err := json.NewDecoder(response.Body).Decode(&listed); err != nil || len(listed.Lessons) != 1 ||
		listed.Lessons[0].Status != lessonCorrected || listed.Lessons[0].Override.Reason != "the real cause is migrations" {
		t.Fatalf("listing: HTTP %d %+v %v", response.Code, listed, err)
	}
	again := newWorkGraphStore(harness.store, graphs.objectives, graphs.agents, graphs.workflows)
	again.path = graphs.path
	if err := again.openLessonOverridesLocked(); err != nil || len(again.lessonOverrides) != 2 ||
		again.lessonOverrides[0].Action != lessonSuppress {
		t.Fatalf("after restart: %+v, %v", again.lessonOverrides, err)
	}
}
