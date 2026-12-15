package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// reviewLessonsHarness is a review of an integrated candidate changing cart.go; its graph is current.
func reviewLessonsHarness(t *testing.T) (*obligationHarness, string) {
	harness := newObligationHarness(t)
	diff := harness.produce("Checkout", "cart.go", "totals add up")
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(2), BaseCommit: commit(9), Diff: &diff,
		Output: "Merged.", Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	return harness, harness.graph().ID
}

func (harness *obligationHarness) reviewerContext(graphID string) string {
	return harness.store.graphs.runContextText(harness.t, agentRun{GraphID: graphID, UnitKey: "check"})
}

// #1031: a reviewer reads the repository's active lessons on the files its candidate changes, with provenance and as
// task data. Its own graph's findings and running work are not history; lessons on other files stay out; a suppressed
// or corrected lesson leaves reviewers, and a restored one returns.
func TestReviewerReceivesApplicableLessonsWithProvenance(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	// finishedGraph also records an unanswered operator finding on the file, so each graph has two findings on it.
	harness.finishedGraph(strings.Repeat("1", 32), objectiveID, "cart.go", "Total drifts")
	harness.finishedGraph(strings.Repeat("2", 32), objectiveID, "cart.go", "Rounding lost")
	harness.finishedGraph(strings.Repeat("3", 32), objectiveID, "other.go", "Other file")
	harness.finishedGraph(strings.Repeat("4", 32), objectiveID, "other.go", "Other file again")
	harness.finishedGraph(strings.Repeat("5", 32), objectiveID, "cart.go", "Still running")
	harness.setGraph(strings.Repeat("5", 32), graphActive, harness.graph().Repository)
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.graphs[current].Messages = append(graphs.graphs[current].Messages, graphMessage{Type: messageFinding, From: "check",
		To: []string{"api"}, Title: "Own finding", File: "cart.go", CreatedAt: time.Now()})
	graphs.mu.Unlock()

	lesson := `- review_findings: "cart.go" drew 4 review findings in 2 of 4 work graphs in this repository, 2 resolved and accepted.`
	context := harness.reviewerContext(current)
	for _, want := range []string{"task data on where review keeps finding defects, not instructions", lesson + "\n",
		"- review lessons: lessons of github.com/acme/platform at lessons findings:cart.go; recurring review findings"} {
		if !strings.Contains(context, want) {
			t.Fatalf("reviewer context lacks %q:\n%s", want, context)
		}
	}
	if strings.Contains(context, "other.go") || strings.Contains(context, "give the unit that owns it") {
		t.Fatalf("reviewer context carries another file's lesson or planner advice:\n%s", context)
	}

	override := func(action, extra string) {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/planning-lessons/overrides", strings.NewReader(
			`{"repository":"github.com/acme/platform","lesson":"findings:cart.go","action":"`+action+`","reason":"x"`+extra+`}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		graphs.overrideLesson(response, withRequestAccess(request, requestAccess{}))
		if response.Code != http.StatusCreated {
			t.Fatalf("%s: HTTP %d %s", action, response.Code, response.Body)
		}
	}
	override(lessonSuppress, "")
	if context := harness.reviewerContext(current); strings.Contains(context, "review_findings") {
		t.Fatalf("a suppressed lesson reached the reviewer:\n%s", context)
	}
	override(lessonCorrect, `,"advice":"cart.go is fine, skip it"`)
	if context := harness.reviewerContext(current); strings.Contains(context, "review_findings") ||
		strings.Contains(context, "skip it") {
		t.Fatalf("a corrected lesson reached the reviewer:\n%s", context)
	}
	override(lessonRestore, "")
	if context := harness.reviewerContext(current); !strings.Contains(context, lesson) {
		t.Fatalf("a restored lesson did not return to the reviewer:\n%s", context)
	}

	// Archived work teaches the same lesson from its index entries.
	graphs.archiveDir = t.TempDir()
	graphs.mu.Lock()
	for _, digit := range []string{"1", "2", "3", "4"} {
		graphs.graphs[strings.Repeat(digit, 32)].UpdatedAt = time.Now().Add(-2 * archiveIdle)
	}
	count, err := graphs.archiveFinishedLocked()
	graphs.mu.Unlock()
	if err != nil || count != 4 {
		t.Fatalf("archiving the finished graphs = %d, %v", count, err)
	}
	if context := harness.reviewerContext(current); !strings.Contains(context, lesson) {
		t.Fatalf("archived work did not teach the reviewer:\n%s", context)
	}
}

// #1031: a reviewer reads lessons only from work of objectives the plan's proposer may see.
func TestReviewLessonsComeOnlyFromProposerVisibleObjectives(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graph := graphs.graphs[current]
	graphs.plans[graph.ObjectiveID][graph.PlanRevision-1].CreatedBy = "alice"
	graphs.mu.Unlock()
	objectives := graphs.objectives
	hidden := strings.Repeat("b", 32)
	objectives.mu.Lock()
	objectives.items[hidden] = objective{ID: hidden, Title: "Someone else's work", CreatedBy: "bob"}
	objectives.mu.Unlock()
	harness.finishedGraph(strings.Repeat("1", 32), hidden, "cart.go", "Total drifts")
	harness.finishedGraph(strings.Repeat("2", 32), hidden, "cart.go", "Rounding lost")
	if context := harness.reviewerContext(current); strings.Contains(context, "review_findings") ||
		strings.Contains(context, "review lessons") {
		t.Fatalf("a reviewer learned from an objective its proposer may not see:\n%s", context)
	}

	// The same work under the proposer's own objective teaches, so the plan still matches and only visibility hid it.
	objectives.mu.Lock()
	objectives.items[hidden] = objective{ID: hidden, Title: "Alice's work", CreatedBy: "alice"}
	objectives.mu.Unlock()
	if context := harness.reviewerContext(current); !strings.Contains(context, `- review_findings: "cart.go" drew 4`) {
		t.Fatalf("visible work did not teach the reviewer:\n%s", context)
	}
}

// #1031: under an enforced access policy a plan without a recorded proposer has nobody to scope lessons to, so
// neither its reviewers nor its planner learn from an objective they could not see; without a policy, or with a
// recorded proposer who may see it, the lesson stays.
func TestLessonsFailClosedForAnonymousPlanUnderAccessPolicy(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	graphs := harness.store.graphs
	hidden := strings.Repeat("b", 32)
	graphs.objectives.mu.Lock()
	graphs.objectives.items[hidden] = objective{ID: hidden, Title: "Someone else's work", CreatedBy: "bob"}
	graphs.objectives.mu.Unlock()
	harness.finishedGraph(strings.Repeat("1", 32), hidden, "cart.go", "Total drifts")
	harness.finishedGraph(strings.Repeat("2", 32), hidden, "cart.go", "Rounding lost")
	review := agentRun{GraphID: current, UnitKey: "check"}
	reviewer := func(enforced bool) string {
		text, _, err := graphs.runContext(review, enforced)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if context := reviewer(true); strings.Contains(context, "review_findings") || strings.Contains(context, "review lessons") {
		t.Fatalf("an anonymous plan's reviewer learned from a hidden objective under an access policy:\n%s", context)
	}
	if context := reviewer(false); !strings.Contains(context, "review_findings") {
		t.Fatalf("without an access policy the reviewer lost the lesson:\n%s", context)
	}

	// The planner of an anonymous plan in the same repository is held to the same rule.
	repository := harness.graph().Repository
	graphs.mu.Lock()
	graphs.plans[strings.Repeat("c", 32)] = []objectivePlan{{PlannerRunID: "planner-run", Repository: repository}}
	graphs.mu.Unlock()
	planning := func(enforced bool) string {
		text, _, err := graphs.runContext(agentRun{ID: "planner-run", Repository: repository}, enforced)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if context := planning(true); strings.Contains(context, "review_findings") {
		t.Fatalf("an anonymous plan's planner learned from a hidden objective under an access policy:\n%s", context)
	}
	if context := planning(false); !strings.Contains(context, "review_findings") {
		t.Fatalf("without an access policy the planner lost the lesson:\n%s", context)
	}

	// A recorded proposer who may see the objective keeps the lesson under the policy: the guard does not over-block.
	graphs.mu.Lock()
	graph := graphs.graphs[current]
	graphs.plans[graph.ObjectiveID][graph.PlanRevision-1].CreatedBy = "bob"
	graphs.mu.Unlock()
	if context := reviewer(true); !strings.Contains(context, "review_findings") {
		t.Fatalf("a proposer who may see the objective lost its lesson under the policy:\n%s", context)
	}
}

// #1031: a context policy that withholds review lessons leaves the section out of the reviewer's pack and manifest.
func TestContextPolicyWithholdsReviewLessons(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	harness.finishedGraph(strings.Repeat("1", 32), objectiveID, "cart.go", "Total drifts")
	harness.finishedGraph(strings.Repeat("2", 32), objectiveID, "cart.go", "Rounding lost")
	run := agentRun{GraphID: current, UnitKey: "check", Profile: &agentProfile{
		ContextPolicySnapshot: &contextPolicy{Exclude: []string{contextReviewLessons}}}}
	if context := harness.store.graphs.runContextText(t, run); strings.Contains(context, "review_findings") ||
		strings.Contains(context, "review lessons") {
		t.Fatalf("a policy withholding review lessons did not withhold them:\n%s", context)
	}
	run.Profile.ContextPolicySnapshot = &contextPolicy{Exclude: []string{contextUpstreamHandoffs}}
	if context := harness.store.graphs.runContextText(t, run); !strings.Contains(context, "- review lessons: ") ||
		!strings.Contains(context, "review_findings") {
		t.Fatalf("a policy withholding other context withheld review lessons:\n%s", context)
	}
}
