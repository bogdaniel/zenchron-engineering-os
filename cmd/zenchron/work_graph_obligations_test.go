package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// acceptCandidate is a review verdict that accepts the candidate and repeats no earlier finding.
const acceptCandidate = `{"review":{"verdict":"accept"}}`

// obligationGraph drives a graph whose final review blocked the integrated head commit(4) with one finding. The
// producer remediated, the new head was integrated as commit(5), and the re-review accepted it without repeating the
// finding (#1025). It returns the integration run of commit(5) and the finding's id.
func obligationGraph(t *testing.T) (*graphHarness, string, string) {
	t.Helper()
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	harness.integrate(commit(4))
	harness.verdict(harness.claimUnit("check"), commit(4), blockAPI)
	findings := messagesOf(harness.graph(), messageFinding)
	if len(findings) != 1 || len(findings[0].To) != 1 || findings[0].To[0] != "api" {
		t.Fatalf("blocking review findings = %#v", findings)
	}
	harness.handOff(harness.claimUnit("api"), commit(2), "api")
	integration := harness.integrate(commit(5))
	harness.verdict(harness.claimUnit("check"), commit(5), acceptCandidate)
	return harness, integration.ID, findings[0].ID
}

// integrate finishes the next integration run with candidate.
func (harness *graphHarness) integrate(candidate string) workerapi.AgentRunCommand {
	harness.t.Helper()
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: candidate, BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	return integration
}

// findingEvidence records finding evidence on a run, as a person or, when delegate is named, as that delegate.
func (harness *graphHarness) findingEvidence(runID, candidate, result, delegate string, lineages ...string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"kind": "finding", "commit_sha": candidate, "result": result,
		"summary": "Ran the reported case on this head and observed it handled.", "findings": lineages, "as_delegate": delegate})
	return harness.call(http.MethodPost, "/api/v1/agent-runs/"+runID+"/evidence", string(body))
}

// clearFindings records a Chronwarden decision that clears lineages on candidate (#1087): the test decider answers with a
// cleared-obligation record for each carried lineage cleared there. Finding evidence clears nothing. The verdict the graph
// holds is dropped, so the next pass asks the decider again.
func (harness *graphHarness) clearFindings(candidate string, lineages ...string) {
	harness.t.Helper()
	if harness.cleared == nil {
		harness.cleared = map[string]map[string]bool{}
	}
	if harness.cleared[candidate] == nil {
		harness.cleared[candidate] = map[string]bool{}
	}
	for _, lineage := range lineages {
		harness.cleared[candidate][lineage] = true
	}
	store := harness.store.graphs
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, graph := range store.graphs {
		graph.Obligation = nil
	}
	if err := store.persistLocked(); err != nil {
		harness.t.Fatalf("persist the dropped decision: %v", err)
	}
}

// decideAsChronwarden is the test decider (#1087). A finding raised on the candidate always blocks: Chronwarden admits a
// clearance only for a carried lineage. A carried lineage is cleared only on a candidate clearFindings cleared it for.
func (harness *graphHarness) decideAsChronwarden(_ context.Context, review chronwarden.Review) (chronwarden.Decision, error) {
	decision := chronwarden.Decision{Status: "accepted", Verdict: "approve"}
	for _, finding := range review.Findings {
		decision.Blocking = append(decision.Blocking, finding.ID)
	}
	for _, finding := range review.Carried {
		if harness.cleared[review.Head][finding.ID] {
			decision.Records = append(decision.Records, clearedRecord(finding.ID))
			continue
		}
		decision.Blocking = append(decision.Blocking, finding.ID)
	}
	if len(decision.Blocking) > 0 {
		decision.Verdict = "request-changes"
	}
	return decision, nil
}

// clearedRecord is the cleared-obligation record a Chronwarden decision gives for lineage (#1087).
func clearedRecord(lineage string) chronwarden.Record {
	return chronwarden.Record{Key: "cleared-obligation", Fields: []string{lineage, lineage, "independent-test", "test-check", "h"}}
}

// resolveFindings clears, by a Chronwarden decision on candidate, every finding obligation of runID's graph. It requires one.
func (harness *graphHarness) resolveFindings(runID, candidate string) {
	harness.t.Helper()
	run, _ := harness.store.get(runID)
	harness.store.graphs.mu.Lock()
	open := harness.store.graphs.graphs[run.GraphID].obligationLineages()
	harness.store.graphs.mu.Unlock()
	if len(open) == 0 {
		harness.t.Fatalf("no finding obligation is open on %s", candidate)
	}
	harness.clearFindings(candidate, open...)
}

// grantDelegation gives delegate a delivery delegation, with merge, over the harness repository.
func (harness *graphHarness) grantDelegation() {
	harness.t.Helper()
	productID := strings.Repeat("d", 32)
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if response := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delivery-delegation", `{"delegate":"`+delegate+
		`","repository_ids":["`+testProjectID+`"],"publish":true,"merge":true,"approve_plans":true,"expires_at":"`+expires+`"}`); response.Code != http.StatusOK {
		harness.t.Fatalf("grant delegation = HTTP %d: %s", response.Code, response.Body.String())
	}
}

// productObjective makes the harness objective one of the delegation's product, so a delegate may approve its plans.
func (harness *graphHarness) productObjective() {
	harness.t.Helper()
	var created objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Ship usage export","product_id":"`+strings.Repeat("d", 32)+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
		harness.t.Fatalf("create objective: HTTP %d, %v", response.Code, err)
	}
	harness.objectiveID = created.ID
}

// publishCode asks to authorize publication of candidate and returns the status.
func (harness *graphHarness) publishCode(runID, candidate string) int {
	return harness.call(http.MethodPost, "/api/v1/agent-runs/"+runID+"/publish", fmt.Sprintf(`{"candidate_sha":%q}`, candidate)).Code
}

// #1025: a review round on a new head that merely omits a blocking finding does not resolve it.
func TestOmittedFindingStillBlocksPublicationOfTheNewHead(t *testing.T) {
	harness, runID, lineage := obligationGraph(t)
	graph := harness.graph()
	integrate := graph.unit("integrate")
	if graph.Status != graphBlocked || integrate.State != unitBlocked || !strings.Contains(integrate.Reason, lineage) ||
		integrate.PublicationAuthorizationRequired {
		t.Fatalf("graph %s, integrate %s %q (authorization required %v), want blocked naming %s", graph.Status,
			integrate.State, integrate.Reason, integrate.PublicationAuthorizationRequired, lineage)
	}
	if code := harness.publishCode(runID, commit(5)); code != http.StatusConflict {
		t.Fatalf("authorize publication with an open finding obligation = HTTP %d, want 409", code)
	}
	// It stays open across a restart.
	harness.restart()
	if integrate := harness.unit("integrate"); integrate.State != unitBlocked || !strings.Contains(integrate.Reason, lineage) {
		t.Fatalf("after a restart integrate is %s %q", integrate.State, integrate.Reason)
	}
}

// #1025, #1087: finding evidence on the exact candidate is recorded and cites only real obligations, but it clears nothing;
// only a Chronwarden decision clears an obligation, and that resolution survives a restart.
func TestFindingEvidenceDoesNotClearAnObligationButTheDecisionDoes(t *testing.T) {
	harness, runID, lineage := obligationGraph(t)
	harness.grantDelegation()
	refusals := []struct {
		name     string
		response *httptest.ResponseRecorder
		want     int
	}{
		{"an earlier candidate", harness.findingEvidence(runID, commit(4), "passed", "", lineage), http.StatusConflict},
		{"an unknown finding", harness.findingEvidence(runID, commit(5), "passed", "", "deadbeef-9"), http.StatusConflict},
		{"no finding cited", harness.findingEvidence(runID, commit(5), "passed", ""), http.StatusBadRequest},
		{"a delegate", harness.findingEvidence(runID, commit(5), "passed", delegate, lineage), http.StatusForbidden},
		{"browser evidence citing findings", harness.call(http.MethodPost, "/api/v1/agent-runs/"+runID+"/evidence",
			`{"kind":"browser","commit_sha":"`+commit(5)+`","result":"passed","summary":"ok","findings":["`+lineage+`"]}`), http.StatusBadRequest},
	}
	for _, refusal := range refusals {
		if refusal.response.Code != refusal.want {
			t.Errorf("finding evidence from %s = HTTP %d (%s), want %d", refusal.name, refusal.response.Code,
				strings.TrimSpace(refusal.response.Body.String()), refusal.want)
		}
	}
	if response := harness.findingEvidence(runID, commit(5), "passed", "", lineage); response.Code != http.StatusCreated {
		t.Fatalf("passed finding evidence = HTTP %d: %s", response.Code, response.Body.String())
	}
	if integrate := harness.unit("integrate"); integrate.State != unitBlocked || !strings.Contains(integrate.Reason, lineage) {
		t.Fatalf("a person's passed finding evidence cleared the obligation: %s %q", integrate.State, integrate.Reason)
	}
	harness.clearFindings(commit(5), lineage)
	harness.restart()
	if integrate := harness.unit("integrate"); integrate.State != unitAwaitingPublication {
		t.Fatalf("after the decision integrate is %s %q, want awaiting publication", integrate.State, integrate.Reason)
	}
	harness.authorizePublication(runID, commit(5))
}

// #1025 review of #1087: finding evidence must name the candidate the graph admitted, not only the run's own commit, so
// evidence recorded before admission or on a commit the graph never admitted is refused instead of silently not counting.
func TestFindingCitationNeedsTheAdmittedIntegrationCandidate(t *testing.T) {
	run := agentRun{ID: "integration", GraphID: "graph", CommitSHA: commit(7)}
	graphs := &workGraphStore{graphs: map[string]*workGraph{"graph": {ID: "graph", Units: []workUnit{{
		planUnit: planUnit{Key: "integrate", Kind: unitIntegrate}, Candidate: commit(5), RunIDs: []string{run.ID}}}}}}
	if problem := graphs.findingCitationProblem(run, commit(5), nil); problem != "" {
		t.Fatalf("the admitted candidate was refused: %s", problem)
	}
	for name, commitSHA := range map[string]string{"an unadmitted commit": commit(7), "another commit": commit(4)} {
		if problem := graphs.findingCitationProblem(run, commitSHA, nil); problem == "" {
			t.Errorf("finding evidence on %s was accepted", name)
		}
	}
	graphs.graphs["graph"].Units[0].Candidate = ""
	if problem := graphs.findingCitationProblem(run, commit(7), nil); problem == "" {
		t.Error("finding evidence before any candidate was admitted was accepted")
	}
}

// #1025, #1148: the early citation check reads a snapshot. A graph that replaces its integration run after that check but
// before the evidence is written must not admit evidence for the replaced run. The hook below runs in exactly that
// window, so the interleaving is deterministic.
func TestFindingEvidenceRefusedWhenIntegrationRunIsReplacedAfterTheEarlyCheck(t *testing.T) {
	harness, runID, lineage := obligationGraph(t)
	graph := harness.graph()
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/findings", `{"candidate_sha":"`+commit(5)+
		`","title":"Totals are wrong","body":"The footer sums the wrong column."}`); response.Code != http.StatusOK {
		t.Fatalf("operator finding = HTTP %d: %s", response.Code, response.Body.String())
	}
	replaced := false
	harness.store.beforeEvidenceCommit = func() {
		harness.store.beforeEvidenceCommit = nil
		harness.handOff(harness.claimUnit("api"), commit(3), "api")
		harness.integrate(commit(6))
		replaced = true
	}
	response := harness.findingEvidence(runID, commit(5), "passed", "", lineage)
	if !replaced {
		t.Fatal("the window hook never ran, so the interleaving was not exercised")
	}
	if response.Code != http.StatusConflict {
		t.Fatalf("evidence on the replaced integration run = HTTP %d: %s, want 409", response.Code, response.Body.String())
	}
	if run, _ := harness.store.get(runID); len(run.Evidence) != 0 {
		t.Fatalf("replaced run kept evidence: %#v", run.Evidence)
	}
}

// #1025, #1087: a decision holds for the candidate it was taken on; the next head needs its own decision for every
// obligation so far, including one raised on the head before it.
func TestNextHeadNeedsItsOwnDecision(t *testing.T) {
	harness, runID, lineage := obligationGraph(t)
	harness.clearFindings(commit(5), lineage)
	graph := harness.graph()
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/findings", `{"candidate_sha":"`+commit(5)+
		`","title":"Totals are wrong","body":"The footer sums the wrong column."}`); response.Code != http.StatusOK {
		t.Fatalf("operator finding = HTTP %d: %s", response.Code, response.Body.String())
	}
	operator := messagesOf(harness.graph(), messageFinding)[1].ID
	harness.handOff(harness.claimUnit("api"), commit(3), "api")
	harness.integrate(commit(6))
	harness.verdict(harness.claimUnit("check"), commit(6), acceptCandidate)
	integrate := harness.unit("integrate")
	if integrate.State != unitBlocked || !strings.Contains(integrate.Reason, lineage) || !strings.Contains(integrate.Reason, operator) {
		t.Fatalf("next head integrate is %s %q, want both %s and %s open", integrate.State, integrate.Reason, lineage, operator)
	}
	if response := harness.findingEvidence(runID, commit(5), "passed", "", operator); response.Code != http.StatusConflict {
		t.Fatalf("evidence on the replaced integration run = HTTP %d, want 409", response.Code)
	}
	harness.clearFindings(commit(6), lineage, operator)
	if integrate := harness.unit("integrate"); integrate.State != unitAwaitingPublication {
		t.Fatalf("after evidence for both integrate is %s %q", integrate.State, integrate.Reason)
	}
}

// #1025: a delegated merge of a published candidate with an open finding obligation is refused and names it.
func TestDelegatedMergeNamesOpenFindingObligations(t *testing.T) {
	harness, opener := publishedGraphWithRoutedChangeRequest(t)
	harness.grantDelegation()
	findings := messagesOf(harness.graph(), messageFinding)
	if len(findings) != 1 {
		t.Fatalf("findings = %#v", findings)
	}
	_, _, problem := harness.store.delegatedMergeCheck(requestAccess{}, delegate, opener.Repository, opener.PullRequestNumber, commit(4))
	if !strings.Contains(problem, findings[0].ID) {
		t.Fatalf("delegated merge problem = %q, want it to name %s", problem, findings[0].ID)
	}
}

// #1025: Zenchron's own verification and merge-conflict findings are settled by the gates that re-run on every
// candidate, so they never wait for finding evidence.
func TestZenchronFindingsAreNotObligations(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), unitJSON("ui", unitProduce, harness.second.ID),
		unitJSON("integrate", unitIntegrate, "", "api", "ui"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	api, ui := harness.claimUnit("api"), harness.claimUnit("ui")
	harness.store.appendEvents(api.ID, api.Attempts, workerapi.AgentRunEvent{Kind: "verification", Message: "failed: go test ./..."})
	harness.report(api, workerapi.AgentRunResult{Status: "failed", CommitSHA: commit(1), BaseCommit: commit(9),
		Verification: workerapi.VerificationFailed, TerminationReason: workerapi.TerminationVerification, Error: "Verification failed."})
	harness.handOff(harness.claimUnit("api"), commit(3), "api")
	harness.handOff(ui, commit(2), "ui")
	integration := harness.claimUnit("integrate")
	conflict, _ := json.Marshal(map[string]any{"integration": workerapi.MergeResult{
		Merged: integration.Merge[:1], ConflictBranch: ui.Branch, ConflictFiles: []string{"export.go"}}})
	harness.report(integration, workerapi.AgentRunResult{Status: "failed", Error: "Candidates conflict.",
		TerminationReason: workerapi.TerminationMergeConflict, Result: string(conflict)})
	harness.handOff(harness.claimUnit("ui"), commit(6), "ui")
	harness.integrate(commit(5))
	harness.verdict(harness.claimUnit("check"), commit(5), acceptCandidate)
	if findings := messagesOf(harness.graph(), messageFinding); len(findings) != 2 {
		t.Fatalf("want a verification and a merge-conflict finding, got %#v", findings)
	}
	if integrate := harness.unit("integrate"); integrate.State != unitAwaitingPublication {
		t.Fatalf("integrate is %s %q, want awaiting publication", integrate.State, integrate.Reason)
	}
}

// carriedObligation returns the message of graph that carries lineage, if any.
func carriedObligation(graph workGraph, lineage string) (graphMessage, bool) {
	for _, message := range graph.Messages {
		if message.Type == messageFinding && message.Lineage == lineage {
			return message, true
		}
	}
	return graphMessage{}, false
}

// #1025: a finding the producer answered but nobody evidenced survives a recovery as an obligation. It is carried
// without recipients, so the reused candidate is not sent back, and the successor's candidate still needs evidence
// citing the original lineage. Spending a recovery's fresh attempts on it is a person's decision.
func TestRecoveryCarriesAnsweredButUnevidencedObligations(t *testing.T) {
	harness := newGraphHarness(t)
	harness.grantDelegation()
	harness.productObjective()
	first := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	api := harness.claimUnit("api")
	harness.handOff(api, commit(1), "api")
	harness.verdict(harness.claimUnit("review-api"), commit(1), blockAPI)
	lineage := messagesOf(harness.graph(), messageFinding)[0].ID
	harness.handOff(harness.claimUnit("api"), commit(2), "api")
	harness.verdict(harness.claimUnit("review-api"), commit(2), acceptCandidate)
	harness.cancelGraph(first.ID)
	proposal, _ := harness.recoveryPlan(first.ID)
	if decision := recoveryDecision(t, proposal, "api"); !decision.Reuse {
		t.Fatalf("an answered finding kept the accepted candidate from reuse: %#v", decision)
	}
	plan, response := harness.proposeRecovery(proposal)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose recovery = %d", response.StatusCode)
	}
	approve := fmt.Sprintf("/api/v1/objectives/%s/plans/%d/approve?as_delegate=%s", harness.objectiveID, plan.Revision,
		url.QueryEscape(delegate))
	if refused := harness.call(http.MethodPost, approve, ""); refused.Code != http.StatusForbidden ||
		!strings.Contains(refused.Body.String(), "person") {
		t.Fatalf("delegate approval of a recovery carrying obligations = %d %s, want 403", refused.Code, refused.Body.String())
	}
	second, status := harness.approve(plan.Revision)
	if status != http.StatusCreated || second.unit("api").FromRun != api.ID {
		t.Fatalf("approve recovery = %d, api %#v", status, second.unit("api"))
	}
	carried, found := carriedObligation(second, lineage)
	if !found || len(carried.To) != 0 || len(carried.Notes) == 0 || !strings.Contains(carried.Notes[0], "Carried from work graph "+first.ID) {
		t.Fatalf("recovery carried %#v (found %v), want lineage %s without recipients", carried, found, lineage)
	}
	harness.heartbeatWithFeatures(workerapi.FeatureAdmitCommit)
	harness.handOff(harness.claimUnit("api"), commit(3), "api")
	harness.verdict(harness.claimUnit("review-api"), commit(3), acceptCandidate)
	harness.integrate(commit(6))
	harness.verdict(harness.claimUnit("check"), commit(6), acceptCandidate)
	if integrate := harness.unit("integrate"); integrate.State != unitBlocked || !strings.Contains(integrate.Reason, lineage) {
		t.Fatalf("successor integrate is %s %q, want blocked on %s", integrate.State, integrate.Reason, lineage)
	}
	harness.clearFindings(commit(6), lineage)
	if integrate := harness.unit("integrate"); integrate.State != unitAwaitingPublication {
		t.Fatalf("after evidence the successor integrate is %s %q", integrate.State, integrate.Reason)
	}
}

// #1025: remediation stays within the producer's attempts. A review that keeps blocking each new head ends when the
// run has no attempt left: the unit fails, the graph fails, and its recovery carries the unanswered obligation, with its
// lineage, back to the producer.
func TestExhaustedRemediationFailsAndKeepsTheObligation(t *testing.T) {
	harness := newGraphHarness(t)
	first := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	for attempt := 1; attempt <= maxAgentRunAttempts; attempt++ {
		harness.handOff(harness.claimUnit("api"), commit(attempt), "api")
		harness.integrate(commit(attempt + 3))
		harness.verdict(harness.claimUnit("check"), commit(attempt+3), blockAPI)
	}
	findings := messagesOf(harness.graph(), messageFinding)
	lineage := findings[len(findings)-1].ID
	if graph := harness.graph(); graph.Status != graphFailed || !strings.Contains(graph.unit("api").Failure, "No further pass is possible") {
		t.Fatalf("exhausted remediation left graph %s, api %q", graph.Status, graph.unit("api").Failure)
	}
	harness.cancelGraph(first.ID)
	proposal, _ := harness.recoveryPlan(first.ID)
	plan, response := harness.proposeRecovery(proposal)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose recovery = %d", response.StatusCode)
	}
	second, status := harness.approve(plan.Revision)
	carried, found := carriedObligation(second, lineage)
	if status != http.StatusCreated || !found || len(carried.To) != 1 || carried.To[0] != "api" {
		t.Fatalf("recovery = %d carried %#v (found %v), want lineage %s sent to api", status, carried, found, lineage)
	}
}

// #1025: a finding held by #731 (sent to nobody) still binds the candidate, while Zenchron's own findings, a producer's
// upstream-conflict finding and a withdrawn GitHub comment do not (withdrawal is honored as the other consumers do);
// evidence resolves only the candidate it names.
func TestHeldFindingBindsButWithdrawnGitHubCommentDoesNot(t *testing.T) {
	graph := workGraph{ID: strings.Repeat("a", 32), Units: []workUnit{{planUnit: planUnit{Key: "api", Kind: unitProduce}},
		{planUnit: planUnit{Key: "check", Kind: unitReview, DependsOn: []string{"api"}}}}}
	graph.add(graphMessage{Type: messageFinding, From: "check"})
	graph.add(graphMessage{Type: messageFinding, From: "github:owner", To: []string{"api"}, ReviewCommentWithdrawn: true})
	graph.add(graphMessage{Type: messageFinding, From: zenchronSender, To: []string{"api"}})
	graph.add(graphMessage{Type: messageFinding, From: "api", To: []string{"api"}})
	want := []string{graph.Messages[0].ID}
	if lineages := graph.obligationLineages(); !slices.Equal(lineages, want) {
		t.Fatalf("obligation lineages = %v, want %v", lineages, want)
	}
	for _, message := range graph.Messages[1:] {
		if graph.obligationOrigin(message) != "" {
			t.Fatalf("%s from %s is an obligation; Zenchron's own and upstream findings are not", message.ID, message.From)
		}
	}
	clearing := verdictOf(commit(5), want, chronwarden.Decision{Status: "accepted", Verdict: "approve",
		Records: []chronwarden.Record{clearedRecord(want[0])}})
	graph.Obligation = clearing
	if problem := graph.findingObligationProblem(commit(5)); problem != "" {
		t.Fatalf("a decision on the candidate left obligations open: %s", problem)
	}
	if problem := graph.findingObligationProblem(commit(6)); !strings.Contains(problem, want[0]) {
		t.Fatalf("a decision on another candidate cleared obligations: %q", problem)
	}
}

// Review of #1087: a lineage a carried finding repeats is one obligation, and a run whose graph cannot be loaded is never
// reported as free of obligations; only a run outside every graph is.
func TestObligationsAreDeduplicatedAndAnUnloadableGraphIsRefused(t *testing.T) {
	graph := workGraph{ID: strings.Repeat("a", 32), Units: []workUnit{{planUnit: planUnit{Key: "api", Kind: unitProduce}},
		{planUnit: planUnit{Key: "check", Kind: unitReview, DependsOn: []string{"api"}}}}}
	graph.add(graphMessage{Type: messageFinding, From: "check", Lineage: "carried-1"})
	graph.add(graphMessage{Type: messageFinding, From: "check", Lineage: "carried-1"})
	if lineages := graph.obligationLineages(); !slices.Equal(lineages, []string{"carried-1"}) {
		t.Fatalf("obligation lineages = %v, want carried-1 once", lineages)
	}

	store := newWorkGraphStore(&agentRunStore{items: map[string]agentRun{}}, nil, nil, nil)
	if problem := store.findingObligationProblem(agentRun{ID: "r", GraphID: strings.Repeat("b", 32)}, commit(5)); problem == "" {
		t.Fatal("a run whose graph cannot be loaded was reported free of finding obligations")
	}
	if problem := store.findingObligationProblem(agentRun{ID: "r"}, commit(5)); problem != "" {
		t.Fatalf("a run outside every graph has obligations: %q", problem)
	}
}

// #1025: a person who observes a finding still unresolved on the new head records failed evidence and returns that
// candidate for remediation, although the open obligation has blocked the graph. The producer's next pass is bounded
// as before, and the next head needs its own evidence.
func TestFailedFindingEvidenceStillLetsAPersonReturnTheCandidate(t *testing.T) {
	harness, runID, lineage := obligationGraph(t)
	if response := harness.findingEvidence(runID, commit(5), "failed", "", lineage); response.Code != http.StatusCreated {
		t.Fatalf("failed finding evidence = HTTP %d: %s", response.Code, response.Body.String())
	}
	graph := harness.graph()
	if graph.Status != graphBlocked {
		t.Fatalf("graph with an open obligation is %s, want blocked", graph.Status)
	}
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/findings", `{"candidate_sha":"`+commit(5)+
		`","title":"Export still drops rows","body":"Reproduced the reported case on this head."}`); response.Code != http.StatusOK {
		t.Fatalf("returning the blocked candidate = HTTP %d: %s", response.Code, response.Body.String())
	}
	harness.handOff(harness.claimUnit("api"), commit(3), "api")
	harness.integrate(commit(6))
	harness.verdict(harness.claimUnit("check"), commit(6), acceptCandidate)
	operator := messagesOf(harness.graph(), messageFinding)[1].ID
	if integrate := harness.unit("integrate"); integrate.State != unitBlocked || !strings.Contains(integrate.Reason, lineage) {
		t.Fatalf("remediated head integrate is %s %q, want blocked on %s", integrate.State, integrate.Reason, lineage)
	}
	harness.clearFindings(commit(6), lineage, operator)
	if integrate := harness.unit("integrate"); integrate.State != unitAwaitingPublication {
		t.Fatalf("after remediation and evidence integrate is %s %q", integrate.State, integrate.Reason)
	}
}

// #1025: a delegate may approve the recovery of a graph whose obligations a person resolved on its last candidate;
// only obligations still open there need a person to spend a fresh attempt budget on them.
func TestDelegateMayApproveARecoveryWhoseObligationsWereResolved(t *testing.T) {
	harness := newGraphHarness(t)
	harness.grantDelegation()
	harness.productObjective()
	first := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	harness.integrate(commit(4))
	harness.verdict(harness.claimUnit("check"), commit(4), blockAPI)
	lineage := messagesOf(harness.graph(), messageFinding)[0].ID
	harness.handOff(harness.claimUnit("api"), commit(2), "api")
	harness.integrate(commit(5))
	harness.verdict(harness.claimUnit("check"), commit(5), acceptCandidate)
	harness.clearFindings(commit(5), lineage)
	harness.cancelGraph(first.ID)
	proposal, _ := harness.recoveryPlan(first.ID)
	plan, response := harness.proposeRecovery(proposal)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose recovery = %d", response.StatusCode)
	}
	approve := fmt.Sprintf("/api/v1/objectives/%s/plans/%d/approve?as_delegate=%s", harness.objectiveID, plan.Revision,
		url.QueryEscape(delegate))
	approved := harness.call(http.MethodPost, approve, "")
	if approved.Code == http.StatusAccepted {
		harness.answerSourceCheck(commit(9))
		approved = harness.call(http.MethodPost, approve, "")
	}
	if approved.Code != http.StatusCreated {
		t.Fatalf("delegate approval of a recovery with resolved obligations = %d %s, want 201", approved.Code, approved.Body.String())
	}
}

// #1025: only a graph held by its open finding obligations is returned while blocked; one that also waits for a
// person's decision on the integration is not.
func TestABlockedGraphAwaitingADecisionRefusesAnOperatorFinding(t *testing.T) {
	harness, _, _ := obligationGraph(t)
	graph := harness.graph()
	harness.store.graphs.mu.Lock()
	harness.store.graphs.graphs[graph.ID].add(graphMessage{Type: messageDecisionRequest, From: "integrate", To: []string{"operator"},
		Title: "Which export format?", Body: "CSV or JSON?"})
	harness.store.graphs.mu.Unlock()
	response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/findings", `{"candidate_sha":"`+commit(5)+
		`","title":"Export still drops rows","body":"Reproduced the reported case on this head."}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("finding on a graph awaiting a decision = HTTP %d: %s, want 409", response.Code, response.Body.String())
	}
}
