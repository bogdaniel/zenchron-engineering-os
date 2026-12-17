package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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

// inlineTitle is the title a routed GitHub inline review comment's finding carries.
func inlineTitle(commentID int) string {
	return fmt.Sprintf("GitHub change request 901 by maintainer inline comment #%d", commentID)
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
	graph := harness.graph()
	const privateDetails = "creator-only objective details"
	const privateGuidance = "creator-only workflow guidance"
	const privateTitle = "creator-only objective title"
	policy := &accessFile{Users: map[string][]string{"bob": {graph.Repository}}}
	graphs.objectives.mu.Lock()
	item := graphs.objectives.items[graph.ObjectiveID]
	item.Description = privateDetails
	item.Title = privateTitle
	item.AdmittedRun = "creator-only-admitted-run"
	graphs.objectives.items[graph.ObjectiveID] = item
	graphs.objectives.mu.Unlock()
	graphs.mu.Lock()
	graphs.graphs[current].ObjectiveTitle = privateTitle
	plan := &graphs.plans[graph.ObjectiveID][graph.PlanRevision-1]
	plan.RequirementContext = privateDetails
	plan.ProductContext = privateDetails
	plan.WorkflowGuidance = privateGuidance
	plan.RecommendedStrategy = "creator-only strategy"
	plan.RecommendedStrategyReason = privateGuidance
	graphs.mu.Unlock()
	reviewer := func(enforced bool) string {
		text, _, err := graphs.runContext(review, requestAccess{enforced: enforced, policy: policy})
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
	// The planner's objective details come from the objective record, so the anonymous plan needs its own.
	graphs.objectives.mu.Lock()
	anonymousObjective := graphs.objectives.items[graph.ObjectiveID]
	anonymousObjective.ID = strings.Repeat("c", 32)
	graphs.objectives.items[anonymousObjective.ID] = anonymousObjective
	graphs.objectives.mu.Unlock()
	graphs.mu.Lock()
	graphs.plans[strings.Repeat("c", 32)] = []objectivePlan{{PlannerRunID: "planner-run", Repository: repository,
		RequirementContext: privateDetails, ProductContext: privateDetails,
		WorkflowGuidance: privateGuidance, RecommendedStrategy: "creator-only strategy", RecommendedStrategyReason: privateGuidance}}
	graphs.mu.Unlock()
	planning := func(enforced bool) string {
		text, _, err := graphs.runContext(agentRun{ID: "planner-run", Repository: repository}, requestAccess{enforced: enforced, policy: policy})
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
	graphs.plans[graph.ObjectiveID][graph.PlanRevision-1].CreatedBy = "bob"
	graphs.plans[strings.Repeat("c", 32)][0].CreatedBy = "bob"
	graphs.mu.Unlock()
	if context := reviewer(true); !strings.Contains(context, "review_findings") {
		t.Fatalf("a proposer who may see the objective lost its lesson under the policy:\n%s", context)
	}
	if context := reviewer(true); !strings.Contains(context, privateDetails) || !strings.Contains(context, privateTitle) {
		t.Fatalf("an authorized creator lost objective details:\n%s", context)
	}
	if context := planning(true); !strings.Contains(context, privateGuidance) || !strings.Contains(context, privateTitle) {
		t.Fatalf("an authorized creator lost workflow guidance:\n%s", context)
	}
	policy.Users["bob"] = nil
	if context := reviewer(true); strings.Contains(context, privateDetails) || strings.Contains(context, privateTitle) ||
		strings.Contains(context, "review_findings") {
		t.Fatalf("revoked proposer retained private objective context or lessons:\n%s", context)
	}
	if context := planning(true); strings.Contains(context, privateDetails) || strings.Contains(context, privateGuidance) ||
		strings.Contains(context, privateTitle) || strings.Contains(context, "creator-only strategy") ||
		strings.Contains(context, "creator-only-admitted-run") {
		t.Fatalf("revoked proposer retained private objective/plan context:\n%s", context)
	}
}

func TestAnonymousReviewPlanDoesNotExposeProductContextUnderAccessPolicy(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	graphs := harness.store.graphs
	const hiddenProductContext = "private product acquisition plan"
	graphs.mu.Lock()
	graph := graphs.graphs[current]
	plan := &graphs.plans[graph.ObjectiveID][graph.PlanRevision-1]
	plan.CreatedBy = ""
	plan.ProductContext = hiddenProductContext
	graphs.mu.Unlock()
	run := agentRun{GraphID: current, UnitKey: "check"}
	context, _, err := graphs.runContext(run, requestAccess{enforced: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(context, hiddenProductContext) {
		t.Fatalf("an anonymous plan exposed product context under an access policy:\n%s", context)
	}
	context, _, err = graphs.runContext(run, requestAccess{})
	if err != nil || !strings.Contains(context, hiddenProductContext) {
		t.Fatalf("without an access policy the reviewer lost product context: %v\n%s", err, context)
	}
}

// archiveFinished archives every finished graph of the harness into a fresh archive directory.
func (harness *obligationHarness) archiveFinished(ids ...string) {
	graphs := harness.store.graphs
	if graphs.archiveDir == "" {
		graphs.archiveDir = harness.t.TempDir()
	}
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	for _, id := range ids {
		graphs.graphs[id].UpdatedAt = time.Now().Add(-2 * archiveIdle)
	}
	if count, err := graphs.archiveFinishedLocked(); err != nil || count != len(ids) {
		harness.t.Fatalf("archiving the finished graphs = %d, %v", count, err)
	}
}

// findingLessonLine is the planner's review-finding lesson line on cart.go, empty when there is none.
func (harness *obligationHarness) findingLessonLine() string {
	graphs, repository := harness.store.graphs, harness.graph().Repository
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	for _, lesson := range graphs.repositoryLessonsLocked(requestAccess{}, repository, time.Now().UTC()) {
		if lesson.ID == "findings:cart.go" {
			return lesson.Line
		}
	}
	return ""
}

// #1031: an archive index entry written before withdrawn review comments were left out may still carry one. Its
// GitHub inline findings teach neither reviewers nor planners until a producer's claim indexes it again from its
// record, which keeps the comments that were not withdrawn.
func TestLegacyArchiveEntryTeachesNoWithdrawnFinding(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	// Of another product first, so no claim's earlier findings index the entries again before the lessons are read.
	otherProduct := strings.Repeat("e", 32)
	harness.store.graphs.objectives.products.items[otherProduct] = product{ID: otherProduct, Name: "Other"}
	objectiveID := harness.objectiveOf(otherProduct)
	first, second := strings.Repeat("1", 32), strings.Repeat("2", 32)
	harness.finishedGraph(first, objectiveID, "cart.go", inlineTitle(910))
	harness.finishedGraph(second, objectiveID, "cart.go", inlineTitle(911))
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.graphs[first].Messages[0].ReviewCommentWithdrawn = true
	graphs.mu.Unlock()
	harness.archiveFinished(first, second)

	// Rewrite both entries the way the index recorded them before #1031: withdrawn comments included, unmarked.
	graphs.mu.Lock()
	for _, id := range []string{first, second} {
		graph, _, err := graphs.graphLocked(id)
		if err != nil {
			graphs.mu.Unlock()
			t.Fatal(err)
		}
		entry := graphs.archived[id]
		entry.WithdrawalsExcluded = false
		entry.Findings = nil
		for _, message := range graph.Messages {
			if message.Type == messageFinding {
				entry.Findings = append(entry.Findings, indexedFinding{File: message.File, Title: message.Title, CreatedAt: message.CreatedAt})
			}
		}
		graphs.archived[id] = entry
	}
	graphs.mu.Unlock()

	if line := harness.findingLessonLine(); !strings.Contains(line, "drew 2 review findings in 2 of") {
		t.Fatalf("a legacy entry taught its GitHub inline findings to planners: %q", line)
	}
	if context := harness.reviewerContext(current); !strings.Contains(context, `"cart.go" drew 2 review findings`) {
		t.Fatalf("a legacy entry taught its GitHub inline findings to the reviewer:\n%s", context)
	}

	// A producer's claim of the same product reads the legacy records and indexes them again, without the withdrawn
	// comment.
	objectives := graphs.objectives
	objectives.mu.Lock()
	item := objectives.items[objectiveID]
	item.ProductID = harness.productID
	objectives.items[objectiveID] = item
	objectives.mu.Unlock()
	graphs.runContextText(t, agentRun{GraphID: current, UnitKey: "api"})
	if context := harness.reviewerContext(current); !strings.Contains(context, `"cart.go" drew 3 review findings`) {
		t.Fatalf("the rebuilt entries do not teach the reviewer their remaining findings:\n%s", context)
	}
	graphs.mu.Lock()
	rebuilt := graphs.archived[first]
	graphs.mu.Unlock()
	if !rebuilt.WithdrawalsExcluded || rebuilt.WithdrawalsEpoch != graphs.withdrawalEpoch() || slices.ContainsFunc(rebuilt.Findings, func(finding indexedFinding) bool {
		return finding.Title == inlineTitle(910)
	}) {
		t.Fatalf("the legacy entry was not rebuilt without its withdrawn comment: %#v", rebuilt)
	}
	if line := harness.findingLessonLine(); !strings.Contains(line, "drew 3 review findings in 2 of") {
		t.Fatalf("the rebuilt entries do not teach their remaining findings: %q", line)
	}
}

// #1031: a review comment withdrawn after its WorkGraph was archived stops teaching, durably, and repeating the
// withdrawal changes nothing.
func TestCommentWithdrawnAfterArchiveStopsTeaching(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	deliveriesPath := filepath.Join(t.TempDir(), "agent-runs.json.deliveries")
	deliveries, err := openWebhookDeliveries(deliveriesPath)
	if err != nil {
		t.Fatal(err)
	}
	harness.store.deliveries = deliveries
	objectiveID := harness.objectiveOf(harness.productID)
	first, second := strings.Repeat("1", 32), strings.Repeat("2", 32)
	harness.finishedGraph(first, objectiveID, "cart.go", inlineTitle(910))
	harness.finishedGraph(second, objectiveID, "cart.go", inlineTitle(911))
	harness.archiveFinished(first, second)
	graphs := harness.store.graphs
	lesson := func(count int) string { return fmt.Sprintf(`"cart.go" drew %d review findings in 2 of`, count) }
	context := harness.reviewerContext(current)
	if !strings.Contains(context, lesson(4)) || !strings.Contains(context, inlineTitle(910)) {
		t.Fatalf("archived inline finding did not enter the reviewer's cached history:\n%s", context)
	}

	review := runReview{ID: 901, Author: "maintainer"}
	withdraw := func() string {
		outcome, err := graphs.externalReviewCommentRevision(agentRun{GraphID: first}, review, 910, time.Now().UTC(), "", 0, "", true)
		if err != nil {
			t.Fatal(err)
		}
		return outcome
	}
	if outcome := withdraw(); outcome != "recorded; the inline review comment was withdrawn" {
		t.Fatalf("withdrawal after archiving = %q", outcome)
	}
	if context := harness.reviewerContext(current); !strings.Contains(context, lesson(3)) {
		t.Fatalf("a comment withdrawn after archiving still teaches the reviewer:\n%s", context)
	}
	if context := harness.reviewerContext(current); strings.Contains(context, inlineTitle(910)) {
		t.Fatalf("a withdrawn archived comment remained in cached knowledge:\n%s", context)
	}
	if outcome := withdraw(); outcome != "recorded; the review comment revision is already current" {
		t.Fatalf("repeated withdrawal after archiving = %q", outcome)
	}

	// Both the index and the record keep the withdrawal across a restart.
	var olderBinaryState struct {
		Version int      `json:"version"`
		IDs     []string `json:"ids"`
	}
	if _, err := loadStateFile(deliveriesPath, &olderBinaryState); err == nil {
		t.Fatal("an older binary accepted the withdrawal epoch and could lose archived comment withdrawals")
	}
	deliveries, err = openWebhookDeliveries(deliveriesPath)
	if err != nil || deliveries.withdrawalEpoch() != harness.store.deliveries.withdrawalEpoch() {
		t.Fatalf("current binary changed the withdrawal epoch after the refused downgrade: %v", err)
	}
	harness.store.deliveries = deliveries
	graphs.mu.Lock()
	graphs.knowledgePacks = nil
	err = graphs.openGraphArchiveLocked()
	record, _, readErr := graphs.graphLocked(first)
	graphs.mu.Unlock()
	if err != nil || readErr != nil {
		t.Fatal(err, readErr)
	}
	if !record.Messages[0].ReviewCommentWithdrawn || record.Messages[0].ReviewCommentRevision != 1 ||
		record.WithdrawalsEpoch != graphs.withdrawalEpoch() {
		t.Fatalf("the archived record does not keep the withdrawal: %#v", record.Messages[0])
	}
	if context := harness.reviewerContext(current); !strings.Contains(context, lesson(3)) {
		t.Fatalf("a restart restored a withdrawn comment's lesson:\n%s", context)
	}
	if outcome, err := graphs.externalReviewCommentRevision(agentRun{GraphID: first}, review, 999, time.Now().UTC(), "", 0, "",
		true); err != nil || outcome != "recorded; no routed finding exists for this inline comment" {
		t.Fatalf("withdrawing an unrouted comment of an archived graph = %q, %v", outcome, err)
	}
}

// #1031: after a downgrade an archived record may have lost a withdrawal of one of its inline comments: an older binary
// only acknowledged withdrawals for archived graphs. Indexing such a record again, one without a WithdrawalsEpoch,
// leaves its withdrawals unproven, so its inline comments teach neither producers, planners nor reviewers.
func TestArchivedRecordOfOlderBinaryTeachesNoInlineFinding(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	first, second := strings.Repeat("1", 32), strings.Repeat("2", 32)
	harness.finishedGraph(first, objectiveID, "cart.go", inlineTitle(910))
	harness.finishedGraph(second, objectiveID, "cart.go", inlineTitle(911))
	harness.archiveFinished(first, second)

	// Comment 910 was withdrawn while an older binary ran: its record and its index entry, written the way that binary
	// wrote them, do not know it.
	graphs := harness.store.graphs
	graphs.mu.Lock()
	record, _, err := graphs.graphLocked(first)
	if err == nil {
		if record.WithdrawalsEpoch == "" || record.WithdrawalsEpoch != graphs.withdrawalEpoch() {
			err = fmt.Errorf("a record archived by this binary does not prove its withdrawals")
		}
		record.WithdrawalsEpoch = ""
		err = errors.Join(err, graphs.writeArchivedLocked(first+".json", record))
	}
	entry := graphs.archived[first]
	entry.WithdrawalsExcluded = false
	graphs.archived[first] = entry
	graphs.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	for claim := range 2 {
		if context := graphs.runContextText(t, agentRun{GraphID: current, UnitKey: "api"}); strings.Contains(context, inlineTitle(910)) ||
			!strings.Contains(context, "Unanswered "+first) {
			t.Fatalf("claim %d: an unproven archived record taught its inline finding to a producer:\n%s", claim, context)
		}
	}
	graphs.mu.Lock()
	rebuilt := graphs.archived[first]
	graphs.mu.Unlock()
	if !rebuilt.FindingsIndexed || !rebuilt.WithdrawalsExcluded || rebuilt.WithdrawalsEpoch != "" {
		t.Fatalf("an entry indexed from an unproven record is marked as excluding withdrawals: %#v", rebuilt)
	}
	if line := harness.findingLessonLine(); !strings.Contains(line, "drew 3 review findings in 2 of") {
		t.Fatalf("an unproven archived record taught its inline finding to planners: %q", line)
	}
	if context := harness.reviewerContext(current); !strings.Contains(context, `"cart.go" drew 3 review findings`) {
		t.Fatalf("an unproven archived record taught its inline finding to the reviewer:\n%s", context)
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

// #1139: enforced access without a compiled policy cannot resolve the plan creator's rights, and forUser would hand an
// administrator-shaped caller their own rights instead. The caller must not stand in for the creator to learn from the
// creator's hidden objective.
func TestLessonsFailClosedWithoutCompiledPolicy(t *testing.T) {
	harness, current := reviewLessonsHarness(t)
	graphs := harness.store.graphs
	hidden := strings.Repeat("b", 32)
	graphs.objectives.mu.Lock()
	graphs.objectives.items[hidden] = objective{ID: hidden, Title: "Someone else's work", CreatedBy: "bob"}
	graphs.objectives.mu.Unlock()
	harness.finishedGraph(strings.Repeat("1", 32), hidden, "cart.go", "Total drifts")
	harness.finishedGraph(strings.Repeat("2", 32), hidden, "cart.go", "Rounding lost")
	review := agentRun{GraphID: current, UnitKey: "check"}
	graph := harness.graph()
	graphs.mu.Lock()
	plan := &graphs.plans[graph.ObjectiveID][graph.PlanRevision-1]
	plan.CreatedBy = "bob"
	graphs.mu.Unlock()
	reviewer := func(access requestAccess) string {
		text, _, err := graphs.runContext(review, access)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if context := reviewer(requestAccess{enforced: false}); !strings.Contains(context, "review_findings") {
		t.Fatalf("without an access policy the reviewer lost the lesson:\n%s", context)
	}
	admin := requestAccess{enforced: true, admin: true, user: "carol"}
	if context := reviewer(admin); strings.Contains(context, "review_findings") || strings.Contains(context, "review lessons") {
		t.Fatalf("an administrator without a compiled policy learned from the creator's hidden objective:\n%s", context)
	}
}
