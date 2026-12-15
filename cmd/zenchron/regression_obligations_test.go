package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// obligationHarness is a product with a delivery delegation whose objectives deliver through governed WorkGraphs.
type obligationHarness struct {
	*graphHarness
	productID string
}

func newObligationHarness(t *testing.T) *obligationHarness {
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delivery-delegation", `{"delegate":"`+delegate+`",
		"repository_ids":["`+testProjectID+`"],"publish":true,"merge":true,"expires_at":"`+expires+`"}`)
	return &obligationHarness{graphHarness: harness, productID: productID}
}

// deliverCandidate runs one objective of the product through produce, integrate, review and publication, the integrated
// candidate changing file, and returns the published integrate run. browser names a browser acceptance criterion.
func (harness *obligationHarness) deliverCandidate(title, file, candidate, browser string) agentRun {
	t := harness.t
	t.Helper()
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"`+title+`","product_id":"`+harness.productID+`"}`)
	var item objective
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: %d %v", response.Code, err)
	}
	harness.objectiveID = item.ID
	integrate := strings.Replace(unitJSON("integrate", unitIntegrate, "", "api"), `"acceptance":["integrate works"]`,
		`"acceptance":["PR check: `+browser+` in a browser"]`, 1)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), integrate,
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	diff := "diff --git a/" + file + " b/" + file + "\n+++ b/" + file + "\n+change\n"
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Diff: &diff,
		Output: "Done.", Verification: workerapi.VerificationPassed, Result: `{"handoff":{"summary":"api"}}`})
	return harness.integrateAndPublish(candidate, diff)
}

// produce starts an objective of the product and hands off a change to file, leaving integration to the caller.
func (harness *obligationHarness) produce(title, file, browser string) string {
	t := harness.t
	t.Helper()
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"`+title+`","product_id":"`+harness.productID+`"}`)
	var item objective
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: %d %v", response.Code, err)
	}
	harness.objectiveID = item.ID
	integrate := strings.Replace(unitJSON("integrate", unitIntegrate, "", "api"), `"acceptance":["integrate works"]`,
		`"acceptance":["PR check: `+browser+` in a browser"]`, 1)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), integrate,
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	diff := "diff --git a/" + file + " b/" + file + "\n+++ b/" + file + "\n+change\n"
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Diff: &diff,
		Output: "Done.", Verification: workerapi.VerificationPassed, Result: `{"handoff":{"summary":"api"}}`})
	return diff
}

func (harness *obligationHarness) integrateAndPublish(candidate, diff string) agentRun {
	harness.t.Helper()
	return harness.publish(harness.integrate(candidate, diff), candidate, diff)
}

// integrate combines and reviews the candidate, leaving it awaiting publication, where operator checks run.
func (harness *obligationHarness) integrate(candidate, diff string) agentRun {
	harness.t.Helper()
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: candidate, BaseCommit: commit(9), Diff: &diff, Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), candidate, `{"review":{"verdict":"accept"}}`)
	run, _ := harness.store.get(integration.ID)
	return run
}

func (harness *obligationHarness) publish(integration agentRun, candidate, diff string) agentRun {
	harness.t.Helper()
	harness.pullHead = candidate
	harness.pullNumber++
	harness.authorizePublication(integration.ID, candidate)
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: candidate, BaseCommit: commit(9), Diff: &diff,
		Output: "Merged.", Verification: workerapi.VerificationPassed, BranchPushed: true, Result: `{"integration":{}}`})
	run, _ := harness.store.get(integration.ID)
	return run
}

func (harness *obligationHarness) evidence(run agentRun, candidate, result, obligation string) {
	harness.t.Helper()
	body := `{"kind":"browser","commit_sha":"` + candidate + `","result":"` + result + `","summary":"Checked in a browser.","as_delegate":"` +
		delegate + `","obligation":"` + obligation + `"}`
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/evidence", body); response.Code != http.StatusCreated {
		harness.t.Fatalf("record %s evidence: %d %s", result, response.Code, response.Body.String())
	}
}

func (harness *obligationHarness) gate(run agentRun, head string) string {
	current, _ := harness.store.get(run.ID)
	_, _, problem := harness.store.delegatedMergeCheck(requestAccess{user: localOperator}, delegate, "github.com/acme/platform",
		current.PullRequestNumber, head)
	return problem
}

// #734, the description-clamp regression: a browser-verified criterion delivered on style.css becomes an obligation.
// Later work on style.css cannot merge until fresh evidence on its exact candidate shows the delivered behaviour still
// holds; a detected regression is refused and remediated through the WorkGraph; work on other files is not bound by it.
func TestRegressionObligationBlocksALaterChangeUntilFreshEvidence(t *testing.T) {
	harness := newObligationHarness(t)
	first := harness.deliverCandidate("Clamp descriptions", "style.css", commit(4), "descriptions are clamped to two lines")
	harness.evidence(first, commit(4), "passed", "")
	if problem := harness.gate(first, commit(4)); problem != "" {
		t.Fatalf("the first delivery is refused: %s", problem)
	}
	if err := harness.store.recordMerge(first.ID, mergeRecord{By: "delegate:" + delegate, MergeCommit: commit(6), At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	objectives := harness.store.graphs.objectives
	objectives.reconcileDeliveries()
	obligations := objectives.obligations.active(harness.productID, "github.com/acme/platform")
	if len(obligations) != 1 || obligations[0].OriginCandidate != commit(4) || strings.Join(obligations[0].Files, ",") != "style.css" ||
		!strings.Contains(obligations[0].Criterion, "clamped") {
		t.Fatalf("obligations after delivery = %#v", obligations)
	}
	obligation := obligations[0].ID

	// Later work on the same stylesheet: producers and reviewers are told about the obligation.
	diff := harness.produce("Consolidate stylesheets", "style.css", "every page links one stylesheet")
	producer := agentRun{GraphID: harness.graph().ID, UnitKey: "api"}
	if context := harness.store.graphs.runContextText(t, producer); !strings.Contains(context, "Regression obligations") ||
		!strings.Contains(context, "clamped to two lines") {
		t.Fatalf("the later run's context lacks the obligation:\n%s", context)
	}
	// Awaiting publication, the operator checks the candidate: its own criterion passes, the delivered one regressed.
	second := harness.integrate(commit(7), diff)
	harness.evidence(second, commit(7), "passed", "")
	harness.evidence(second, commit(7), "failed", obligation)
	report, _ := harness.deliveryReport(harness.graph().ID)
	if len(report.Regressions) != 1 || report.Regressions[0].Status != criterionFailed || report.Regressions[0].Obligation != obligation {
		t.Fatalf("regression report = %#v", report.Regressions)
	}
	// Governed remediation: an operator finding sends the candidate back; the new candidate needs evidence for both.
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+harness.graph().ID+"/findings",
		`{"candidate_sha":"`+commit(7)+`","title":"Descriptions lost their clamp","body":"Restore the two-line clamp."}`); response.Code != http.StatusOK {
		t.Fatalf("operator finding = %d %s", response.Code, response.Body.String())
	}
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{CommitSHA: commit(2), BaseCommit: commit(9), Diff: &diff,
		Output: "Restored.", Verification: workerapi.VerificationPassed, Result: `{"handoff":{"summary":"api"}}`})
	remediated := harness.integrate(commit(8), diff)
	harness.resolveFindings(remediated.ID, commit(8))
	fixed := harness.publish(remediated, commit(8), diff)
	harness.evidence(fixed, commit(8), "passed", "")
	// The obligation's earlier evidence (the first delivery's, and the failure on 7777) is no proof for 8888.
	if problem := harness.gate(fixed, commit(8)); !strings.Contains(problem, "regression obligation "+obligation[:8]) {
		t.Fatalf("the remediated candidate merged without re-verifying the obligation: %q", problem)
	}
	harness.evidence(fixed, commit(8), "passed", obligation)
	if problem := harness.gate(fixed, commit(8)); problem != "" {
		t.Fatalf("the verified remediation is refused: %s", problem)
	}

	// Work on an unrelated file is not bound by the obligation.
	other := harness.deliverCandidate("Fix the README", "README.md", commit(5), "the README renders")
	harness.evidence(other, commit(5), "passed", "")
	if problem := harness.gate(other, commit(5)); problem != "" {
		t.Fatalf("an unrelated change is bound by the obligation: %s", problem)
	}

	// Only a person retires an obligation, with a reason; its history is kept.
	path := "/api/v1/regression-obligations/" + obligation + "/retire"
	if code := harness.call(http.MethodPost, path, `{"reason":""}`).Code; code != http.StatusBadRequest {
		t.Fatalf("retire without reason = %d", code)
	}
	if code := harness.call(http.MethodPost, path, `{"reason":"Descriptions are shown in full from now on."}`).Code; code != http.StatusOK {
		t.Fatalf("retire = %d", code)
	}
	retired, _ := objectives.obligations.get(obligation)
	if retired.Status != obligationRetired || len(retired.History) != 2 || len(objectives.obligations.active(harness.productID, "github.com/acme/platform")) != 0 {
		t.Fatalf("retired obligation = %#v", retired)
	}
}

// #734 edge cases: a correction on an empty run, a correction naming another obligation, evidence for an obligation
// that does not apply, an unavailable diff (applies), a failed obligation save (nothing lost), and re-retiring.
func TestRegressionObligationEdges(t *testing.T) {
	harness := newObligationHarness(t)
	first := harness.deliverCandidate("Clamp descriptions", "style.css", commit(4), "descriptions are clamped to two lines")
	body := func(extra string) string {
		return `{"kind":"browser","commit_sha":"` + commit(4) + `","result":"passed","summary":"Checked.","as_delegate":"` + delegate + `"` + extra + `}`
	}
	if code := harness.call(http.MethodPost, "/api/v1/agent-runs/"+first.ID+"/evidence", body(`,"supersedes":0,"reason":"x"`)).Code; code != http.StatusConflict {
		t.Fatalf("correction on a run without evidence = %d, want 409", code)
	}
	harness.evidence(first, commit(4), "passed", "")
	if err := harness.store.recordMerge(first.ID, mergeRecord{By: "delegate:" + delegate, MergeCommit: commit(6), At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	objectives := harness.store.graphs.objectives
	// A failed save keeps nothing half-made, and the next pass creates the obligation.
	objectives.obligations.path = t.TempDir() + "/missing/dir/obligations.json"
	objectives.reconcileDeliveries()
	if count := len(objectives.obligations.active(harness.productID, "github.com/acme/platform")); count != 0 {
		t.Fatalf("an unsaved obligation is enforced: %d", count)
	}
	objectives.obligations.path = ""
	objectives.reconcileDeliveries()
	obligations := objectives.obligations.active(harness.productID, "github.com/acme/platform")
	if len(obligations) != 1 {
		t.Fatalf("the obligation was not created on the next pass: %d", len(obligations))
	}
	// A later failed save of nothing new does not remove what exists.
	objectives.obligations.add(obligations)
	if len(objectives.obligations.active(harness.productID, "github.com/acme/platform")) != 1 {
		t.Fatal("a known obligation was removed")
	}
	obligation := obligations[0].ID
	other := harness.deliverCandidate("Fix the README", "README.md", commit(5), "the README renders")
	if code := harness.call(http.MethodPost, "/api/v1/agent-runs/"+other.ID+"/evidence",
		strings.Replace(body(`,"obligation":"`+obligation+`"`), commit(4), commit(5), 1)).Code; code != http.StatusConflict {
		t.Fatalf("evidence for an obligation that does not apply = %d, want 409", code)
	}
	// Without a diff the impact is unknown, so the obligation applies.
	unknown := other
	unknown.DiffAvailable = false
	if applicable := harness.store.graphs.applicableObligations(unknown); len(applicable) != 1 {
		t.Fatalf("an unknown impact skipped the obligation: %d", len(applicable))
	}
	path := "/api/v1/regression-obligations/" + obligation + "/retire"
	harness.call(http.MethodPost, path, `{"reason":"No longer required."}`)
	if code := harness.call(http.MethodPost, path, `{"reason":"Again."}`).Code; code != http.StatusConflict {
		t.Fatalf("retiring twice = %d, want 409", code)
	}
}

// #743: a product with more obligations than a run may hold evidence records still merges: one record re-verifies
// many obligations at once. It cites only applicable obligations, uses one of the two fields, and a correction
// covers exactly the same set.
func TestOneRecordReverifiesManyObligations(t *testing.T) {
	harness := newObligationHarness(t)
	objectives := harness.store.graphs.objectives
	for index := range maxRunEvidence + 1 {
		run := harness.deliverCandidate(fmt.Sprintf("Behaviour %d", index), "style.css", commit(4), fmt.Sprintf("criterion %d holds", index))
		harness.evidence(run, commit(4), "passed", "")
		if err := harness.store.recordMerge(run.ID, mergeRecord{By: "delegate:" + delegate, MergeCommit: commit(6), At: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		objectives.reconcileDeliveries()
	}
	active := objectives.obligations.active(harness.productID, "github.com/acme/platform")
	if len(active) <= maxRunEvidence {
		t.Fatalf("%d obligations; the test needs more than %d", len(active), maxRunEvidence)
	}
	ids := make([]string, 0, len(active))
	for _, obligation := range active {
		ids = append(ids, `"`+obligation.ID+`"`)
	}
	diff := harness.produce("Restyle", "style.css", "the new style applies")
	later := harness.publish(harness.integrate(commit(7), diff), commit(7), diff)
	harness.evidence(later, commit(7), "passed", "")
	record := func(obligations string, extra string) *httptest.ResponseRecorder {
		return harness.call(http.MethodPost, "/api/v1/agent-runs/"+later.ID+"/evidence", `{"kind":"browser","commit_sha":"`+commit(7)+
			`","result":"passed","summary":"Re-checked every delivered criterion.","as_delegate":"`+delegate+`","obligations":[`+obligations+`]`+extra+`}`)
	}
	if code := record(`"`+strings.Repeat("e", 32)+`"`, "").Code; code != http.StatusConflict {
		t.Fatalf("citing a non-applicable obligation = %d, want 409", code)
	}
	if code := record(ids[0], `,"obligation":`+ids[1]).Code; code != http.StatusBadRequest {
		t.Fatalf("citing with both fields = %d, want 400", code)
	}
	if problem := harness.gate(later, commit(7)); !strings.Contains(problem, "regression obligation") {
		t.Fatalf("merge allowed before the obligations were re-verified: %q", problem)
	}
	tooMany := strings.TrimSuffix(strings.Repeat(`"`+strings.Repeat("a", 32)+`",`, maxEvidenceObligations+1), ",")
	if code := record(tooMany, "").Code; code != http.StatusBadRequest {
		t.Fatalf("more than %d obligations = %d, want 400", maxEvidenceObligations, code)
	}
	if code := record(`"not-hex"`, "").Code; code != http.StatusBadRequest {
		t.Fatalf("a malformed obligation id = %d, want 400", code)
	}
	if response := record(strings.Join(ids, ","), ""); response.Code != http.StatusCreated {
		t.Fatalf("one record for %d obligations = %d %s", len(ids), response.Code, response.Body)
	}
	if problem := harness.gate(later, commit(7)); problem != "" {
		t.Fatalf("all obligations verified, merge refused: %s", problem)
	}
	// A correction of that record must cover the same set.
	current, _ := harness.store.get(later.ID)
	last := len(current.Evidence) - 1
	if code := record(ids[0], fmt.Sprintf(`,"supersedes":%d,"reason":"Narrower re-check."`, last)).Code; code != http.StatusConflict {
		t.Fatalf("correction with a different obligation set = %d, want 409", code)
	}
}
