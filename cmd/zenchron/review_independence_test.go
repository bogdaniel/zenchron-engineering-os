package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const codexAndClaudeReady = `[{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true},` +
	`{"id":"claude-code","version":"2.0.0","ready":true,"sandboxed_commands":true}]`

// independenceHarness is a graph harness whose objective belongs to a product, so an engineering policy can bind it,
// with Claude Code profiles beside the harness's Codex ones and a worker on which both providers are ready.
type independenceHarness struct {
	*graphHarness
	policyPath     string
	claudeWriter   agentProfile
	claudeReviewer agentProfile
}

func newIndependenceHarness(t *testing.T) independenceHarness {
	t.Helper()
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: harness.profile.UpdatedAt, UpdatedAt: harness.profile.UpdatedAt}
	var created objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Payments","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: HTTP %d, %v", response.Code, err)
	}
	harness.objectiveID = created.ID
	claudeWriter := agentProfile{ID: strings.Repeat("e", 32), Name: "Claude engineer", Provider: workerapi.ProviderClaude,
		Model: "default", Status: "active", Tools: []string{"code.write"}, Version: 1, UpdatedAt: harness.profile.UpdatedAt}
	claudeReviewer := agentProfile{ID: strings.Repeat("f", 32), Name: "Claude reviewer", Provider: workerapi.ProviderClaude,
		Model: "default", Status: "active", Tools: []string{"git.diff"}, Version: 1, UpdatedAt: harness.profile.UpdatedAt}
	harness.store.agents.items[claudeWriter.ID] = claudeWriter
	harness.store.agents.items[claudeReviewer.ID] = claudeReviewer
	independence := independenceHarness{graphHarness: harness, policyPath: "/api/v1/products/" + productID + "/engineering-policy",
		claudeWriter: claudeWriter, claudeReviewer: claudeReviewer}
	independence.ready(codexAndClaudeReady)
	return independence
}

// ready reports the harness worker with providers, able to admit candidates.
func (harness independenceHarness) ready(providers string) {
	harness.t.Helper()
	body := `{"name":"worker","features":["` + workerapi.FeatureAdmitCommit + `"],"providers":` + providers +
		`,"projects":[{"id":"` + testProjectID + `","name":"platform","branch":"main","git_remote":"github.com/acme/platform","head":"` +
		commit(9) + `"}]}`
	if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
		harness.t.Fatalf("heartbeat returned HTTP %d: %s", response.Code, response.Body.String())
	}
}

func (harness independenceHarness) savePolicy(body string) {
	harness.t.Helper()
	if response := harness.call(http.MethodPut, harness.policyPath, body); response.Code != http.StatusOK {
		harness.t.Fatalf("save policy = %d %s", response.Code, response.Body.String())
	}
}

// acceptedThenCancelled runs a graph whose api unit the harness's Codex engineer hands off and a review accepts, then
// cancels it, and returns the api run: a candidate a later plan can admit with from_run.
func (harness independenceHarness) acceptedThenCancelled(reviewerID string) workerapi.AgentRunCommand {
	harness.t.Helper()
	first := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, reviewerID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("check", unitReview, reviewerID, "integrate")))
	api := harness.claimUnit("api")
	harness.handOff(api, commit(1), "api")
	harness.verdict(harness.claimUnit("review-api"), commit(1), `{"review":{"verdict":"accept"}}`)
	harness.cancelGraph(first.ID)
	return api
}

func withFromRun(unit, runID string) string {
	return strings.Replace(unit, `"capabilities"`, `"from_run":"`+runID+`","capabilities"`, 1)
}

// #1021: plan validation sees only a producer's newly assigned profile. A plan that admits a candidate written by a
// Codex run, reassigns its producer to Claude and has a Codex reviewer judge it would pass a vendor-family policy on
// the assignments alone; approval sees who actually wrote the admitted work and refuses it, naming that run.
func TestPlanApprovalRefusesAReviewerNotIndependentOfTheAdmittedCandidatesAuthor(t *testing.T) {
	harness := newIndependenceHarness(t)
	api := harness.acceptedThenCancelled(harness.reviewer.ID)
	plan, response := harness.propose(harness.planBody(withFromRun(unitJSON("api", unitProduce, harness.claudeWriter.ID), api.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose = HTTP %d", response.StatusCode)
	}
	// The policy is saved after the proposal; the assignments alone satisfy it (Claude producer, Codex reviewers).
	harness.savePolicy(`{"min_reviews":1,"independence":["vendor_family"]}`)
	path := harness.approvePath(plan.Revision)
	refused := harness.call(http.MethodPost, path, "")
	if refused.Code == http.StatusAccepted {
		harness.answerSourceCheck(commit(9))
		refused = harness.call(http.MethodPost, path, "")
	}
	if refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "not independent of the admitted work") ||
		!strings.Contains(refused.Body.String(), shortCommit(api.ID)) {
		t.Fatalf("approval = %d %s, want 409 naming the admitted run", refused.Code, refused.Body.String())
	}
	// Proposing it again under the policy is refused at once, with the same reason.
	body := harness.call(http.MethodPost, "/api/v1/objectives/"+harness.objectiveID+"/plans", harness.planBody(
		withFromRun(unitJSON("api", unitProduce, harness.claudeWriter.ID), api.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	if body.Code != http.StatusBadRequest || !strings.Contains(body.Body.String(), "whose admitted work run "+shortCommit(api.ID)) {
		t.Fatalf("proposal = %d %s, want 400 naming the admitted run", body.Code, body.Body.String())
	}
}

// #1021: a policy's independence binds every review, including the review of the integrated candidate that gates
// publication: a same-vendor final review is refused, not merely left uncounted.
func TestEngineeringPolicyIndependenceBindsTheIntegrationReview(t *testing.T) {
	harness := newIndependenceHarness(t)
	harness.savePolicy(`{"min_reviews":1,"independence":["vendor_family"]}`)
	response := harness.call(http.MethodPost, "/api/v1/objectives/"+harness.objectiveID+"/plans", harness.planBody(
		unitJSON("api", unitProduce, harness.profile.ID), unitJSON("review-api", unitReview, harness.claudeReviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `refuses \"check\" as a review of \"api\"`) {
		t.Fatalf("same-vendor integration review = %d %s, want 400", response.Code, response.Body.String())
	}
	if _, result := harness.propose(harness.planBody(
		unitJSON("api", unitProduce, harness.profile.ID), unitJSON("review-api", unitReview, harness.claudeReviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("check", unitReview, harness.claudeReviewer.ID, "integrate"))); result.StatusCode != http.StatusCreated {
		t.Fatalf("vendor-independent plan = HTTP %d", result.StatusCode)
	}
}

// #1021: a profile that wrote the admitted candidate (and has since become read-only) never reviews it, even without
// an engineering policy.
func TestPlanRefusesAReviewerWhoWroteTheAdmittedCandidate(t *testing.T) {
	harness := newIndependenceHarness(t)
	api := harness.acceptedThenCancelled(harness.reviewer.ID)
	former := harness.store.agents.items[harness.profile.ID]
	former.Tools, former.Version = []string{"git.diff"}, former.Version+1
	harness.store.agents.items[former.ID] = former
	response := harness.call(http.MethodPost, "/api/v1/objectives/"+harness.objectiveID+"/plans", harness.planBody(
		withFromRun(unitJSON("api", unitProduce, harness.second.ID), api.ID),
		unitJSON("review-api", unitReview, former.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `unit \"review-api\" reviews \"api\"`) ||
		strings.Contains(response.Body.String(), `unit \"check\" reviews`) {
		t.Fatalf("self-review of an admitted candidate = %d %s, want 400 for review-api only", response.Code, response.Body.String())
	}
}

// #1021: a recovered graph's reviews resolve the admitted candidate's authors through the earlier graph, are not
// refused for it, and record that run among the authors they were judged against.
func TestRecoveredReviewRecordsTheAdmittedCandidatesAuthor(t *testing.T) {
	harness := newIndependenceHarness(t)
	api := harness.acceptedThenCancelled(harness.reviewer.ID)
	plan, response := harness.propose(harness.planBody(withFromRun(unitJSON("api", unitProduce, harness.profile.ID), api.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose = HTTP %d", response.StatusCode)
	}
	if _, status := harness.approve(plan.Revision); status != http.StatusCreated {
		t.Fatalf("approve = HTTP %d", status)
	}
	admitted := harness.claimUnit("api")
	harness.handOff(admitted, commit(2), "api")
	review := harness.claimUnit("review-api")
	record := harness.run(review.ID).ReviewIndependence
	if record == nil || !slices.Equal(record.AuthorRunIDs, []string{admitted.ID, api.ID}) {
		t.Fatalf("review independence = %#v, want authors %s and the admitted %s", record, admitted.ID, api.ID)
	}
}

func TestReviewAuthorsRejectsReviewWithoutDependencies(t *testing.T) {
	harness := newIndependenceHarness(t)
	graph := harness.start(harness.reviewedPlan())
	unit := &workUnit{Kind: unitReview}
	if authors, problem := harness.store.graphs.reviewAuthorsLocked(&graph, unit, map[string]agentRun{}); problem == "" || authors != nil {
		t.Fatalf("review authors = %#v, problem %q; want fail-closed missing dependency", authors, problem)
	}
}

func TestAdmissionLineageKeepsEveryRunFromRecoveredUnit(t *testing.T) {
	base := agentRun{ID: "base", AgentID: "author-base"}
	first := agentRun{ID: "first", AgentID: "author-first", GraphID: "recovered", UnitKey: "api"}
	second := agentRun{ID: "second", AgentID: "author-second", GraphID: "recovered", UnitKey: "api"}
	graph := &workGraph{ID: "recovered", Units: []workUnit{{planUnit: planUnit{Key: "api", FromRun: base.ID}, RunIDs: []string{first.ID, second.ID}}}}
	store := &workGraphStore{
		runs:   &agentRunStore{items: map[string]agentRun{base.ID: base, first.ID: first, second.ID: second}},
		graphs: map[string]*workGraph{graph.ID: graph},
	}

	lineage, problem := store.admissionLineageLocked(second.ID)
	if problem != "" {
		t.Fatalf("admission lineage problem: %s", problem)
	}
	got := make(map[string]bool, len(lineage))
	for _, run := range lineage {
		got[run.ID] = true
	}
	for _, id := range []string{first.ID, second.ID, base.ID} {
		if !got[id] {
			t.Errorf("admission lineage omitted run %q: %#v", id, lineage)
		}
	}
}

// A lineage that leads back to a run already walked is a problem, never an endless walk or a silently short list.
func TestAdmissionLineageRefusesACycle(t *testing.T) {
	loop := agentRun{ID: "loop", AgentID: "author-loop", GraphID: "recovered", UnitKey: "api"}
	graph := &workGraph{ID: "recovered", Units: []workUnit{{planUnit: planUnit{Key: "api", FromRun: loop.ID}, RunIDs: []string{loop.ID}}}}
	store := &workGraphStore{
		runs:   &agentRunStore{items: map[string]agentRun{loop.ID: loop}},
		graphs: map[string]*workGraph{graph.ID: graph},
	}
	if lineage, problem := store.admissionLineageLocked(loop.ID); !strings.Contains(problem, "cycle") {
		t.Fatalf("lineage = %#v, problem %q; want a cycle problem", lineage, problem)
	}
}

// #1021: a review run records its independence provenance, and the delivery report shows it. Without an engineering
// policy only a different profile is required; two Codex profiles satisfy nothing more, and the record says so.
func TestReviewRunRecordsIndependenceProvenance(t *testing.T) {
	harness := newIndependenceHarness(t)
	graph := harness.start(harness.reviewedPlan())
	if graph.ReviewPolicy != nil {
		t.Fatalf("a product without a policy pinned %#v", graph.ReviewPolicy)
	}
	api, ui := harness.claimUnit("api"), harness.claimUnit("ui")
	harness.handOff(api, commit(1), "api")
	review := harness.claimUnit("review-api")
	record := harness.run(review.ID).ReviewIndependence
	if record == nil || record.PolicyVersion != 0 || !slices.Equal(record.Required, []string{independenceProfile}) ||
		!slices.Equal(record.Satisfied, []string{independenceProfile}) || !slices.Equal(record.AuthorRunIDs, []string{api.ID}) {
		t.Fatalf("review independence = %#v", record)
	}
	harness.verdict(review, commit(1), `{"review":{"verdict":"accept"}}`)
	harness.handOff(ui, commit(2), "ui")
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(3), BaseCommit: commit(9),
		Output: "Integrated.", Verification: workerapi.VerificationPassed})
	final := harness.claimUnit("review-all")
	if record := harness.run(final.ID).ReviewIndependence; record == nil || !slices.Equal(record.AuthorRunIDs, []string{api.ID, ui.ID}) {
		t.Fatalf("integration review independence = %#v, want every producer's run", record)
	}
	report, _ := harness.deliveryReport(graph.ID)
	for _, unit := range report.Units {
		if unit.Key != "review-api" {
			continue
		}
		if len(unit.Executions) != 1 || unit.Executions[0].Independence == nil ||
			!slices.Equal(unit.Executions[0].Independence.AuthorRunIDs, []string{api.ID}) {
			t.Fatalf("report execution = %#v", unit.Executions)
		}
		return
	}
	t.Fatal("the report has no review-api unit")
}

// #1021: reviews are judged at dispatch against the policy pinned when the graph was approved, with the profile the
// review would actually run as. A plan whose snapshots are gone falls back to the live profile; when that profile no
// longer satisfies the pinned vendor-family independence the review fails closed with a visible reason, even after
// the product's policy was loosened.
func TestReviewDispatchFailsClosedUnderThePinnedPolicy(t *testing.T) {
	harness := newIndependenceHarness(t)
	harness.savePolicy(`{"min_reviews":1,"independence":["vendor_family"]}`)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.claudeReviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("check", unitReview, harness.claudeReviewer.ID, "integrate")))
	if pin := graph.ReviewPolicy; pin == nil || pin.Version != 1 || !slices.Equal(pin.Independence, []string{independenceVendorFamily}) {
		t.Fatalf("pinned policy = %#v", graph.ReviewPolicy)
	}
	harness.savePolicy(`{"min_reviews":0}`)
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.plans[harness.objectiveID][graph.PlanRevision-1].ProfileSnapshots = nil
	graphs.mu.Unlock()
	changed := harness.store.agents.items[harness.claudeReviewer.ID]
	changed.Provider = workerapi.ProviderCodex
	harness.store.agents.items[changed.ID] = changed

	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	harness.nothingToClaim()
	unit := harness.unit("review-api")
	if !strings.HasPrefix(unit.Failure, "Refused: ") || !strings.Contains(unit.Failure, "not independent in vendor_family") ||
		len(unit.RunIDs) != 0 {
		t.Fatalf("review unit = failure %q, runs %v; want a refusal before any run", unit.Failure, unit.RunIDs)
	}
}

// #1021: a reviewer whose provider is not ready after approval is never replaced by one that is: its review waits
// queued for that provider, keeping its assignment.
func TestReviewWaitsForItsUnavailableProviderWithoutFallback(t *testing.T) {
	harness := newIndependenceHarness(t)
	harness.savePolicy(`{"min_reviews":1,"independence":["vendor_family"]}`)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.claudeReviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("check", unitReview, harness.claudeReviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	harness.ready(`[{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true},` +
		`{"id":"claude-code","version":"2.0.0","ready":false,"sandboxed_commands":true}]`)
	harness.nothingToClaim()
	unit := harness.unit("review-api")
	if unit.AgentID != harness.claudeReviewer.ID || unit.Failure != "" || len(unit.RunIDs) != 1 ||
		harness.run(unit.RunIDs[0]).Provider != workerapi.ProviderClaude || harness.run(unit.RunIDs[0]).Status != "queued" {
		t.Fatalf("review unit = %#v; want its Claude review queued and waiting", unit)
	}
}

// #1021: the reviewer sees the producer's admitted handoff but never the producer's private run output.
func TestReviewerContextExcludesProducerPrivateOutput(t *testing.T) {
	harness := newIndependenceHarness(t)
	harness.start(harness.reviewedPlan())
	api := harness.claimUnit("api")
	harness.claimUnit("ui")
	diff := "diff --git a/api.go b/api.go\n+++ b/api.go\n+change\n"
	harness.report(api, workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Diff: &diff,
		Output: "PRIVATE-REASONING-MARKER", Verification: workerapi.VerificationPassed,
		Result: `{"handoff":{"summary":"ADMITTED-HANDOFF-MARKER","notes":["note"]}}`})
	review := harness.claimUnit("review-api")
	if !strings.Contains(review.Prompt, "ADMITTED-HANDOFF-MARKER") || strings.Contains(review.Prompt, "PRIVATE-REASONING-MARKER") {
		t.Fatalf("reviewer context leaks producer output or misses the handoff:\n%s", review.Prompt)
	}
}

// #1021: an unrecognized provider, such as a native endpoint that may serve any vendor's model, never satisfies
// vendor-family independence.
func TestUnknownProviderFamilyNeverSatisfiesVendorIndependence(t *testing.T) {
	codex := agentProfile{ID: "a", Provider: workerapi.ProviderCodex}
	native := agentProfile{ID: "b", Provider: "local:gateway"}
	claude := agentProfile{ID: "c", Provider: workerapi.ProviderClaude}
	if differs(independenceVendorFamily, codex, native) || differs(independenceVendorFamily, native, claude) {
		t.Fatal("an unknown provider family satisfied vendor_family independence")
	}
	if !differs(independenceVendorFamily, codex, claude) || !differs(independenceProvider, codex, native) {
		t.Fatal("known distinct families or providers are not independent")
	}
}
