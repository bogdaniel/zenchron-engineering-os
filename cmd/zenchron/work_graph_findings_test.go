package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #712: an operator returns a reviewed integrated candidate with a finding; the producer remediates through the
// ordinary finding path, the rejected candidate stays on record and cannot be published, and nothing is cancelled.
func TestOperatorFindingSendsAReviewedCandidateBackForRemediation(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: commit(4), BaseCommit: commit(9), Output: "Merged.", Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(4), `{"review":{"verdict":"accept"}}`)
	path := "/api/v1/work-graphs/" + graph.ID + "/findings"
	if code := harness.call(http.MethodPost, path, `{"candidate_sha":"`+commit(5)+`","title":"x","body":"y"}`).Code; code != http.StatusConflict {
		t.Fatalf("finding on a non-current candidate = %d, want 409", code)
	}
	if code := harness.call(http.MethodPost, path, `{"candidate_sha":"`+commit(4)+`","title":"Product images are broken",
		"body":"Browser check: every catalog image fails to load."}`).Code; code != http.StatusOK {
		t.Fatalf("operator finding = %d", code)
	}
	after := harness.graph()
	if after.Status != graphActive {
		t.Fatalf("graph status after a finding = %s, want active", after.Status)
	}
	if run, _ := harness.store.get(integration.ID); harness.store.graphs.publicationReady(run, commit(4)) {
		t.Fatal("the rejected candidate is still publishable")
	}
	remediation := harness.claimUnit("api")
	if !strings.Contains(remediation.Prompt, "Product images are broken") || !strings.Contains(remediation.Prompt, "every catalog image fails") {
		t.Fatalf("the producer's remediation pass lacks the finding:\n%s", remediation.Prompt)
	}
	found := false
	for _, message := range after.Messages {
		found = found || (message.Type == messageFinding && message.From == "operator" && message.Commit == commit(4) && message.By != "")
	}
	if !found {
		t.Fatalf("the rejected candidate is not on record: %#v", after.Messages)
	}
}

func TestWithdrawnInlineFindingDoesNotRequeueCompletedProducer(t *testing.T) {
	producer := workUnit{planUnit: planUnit{Key: "api", Kind: unitProduce}, Seen: 0, RunIDs: []string{"run"}}
	graph := workGraph{Units: []workUnit{producer}, Messages: []graphMessage{
		{Type: messageFinding, To: []string{"api"}, ReviewCommentWithdrawn: true},
	}}
	runs := map[string]agentRun{"run": {ID: "run", UnitKey: "api", Status: "running"}}
	if actions := graph.frontier(runs, false); len(actions) != 0 {
		t.Fatalf("active producer has a frontier action: %#v", actions)
	}
	runs["run"] = agentRun{ID: "run", UnitKey: "api", Status: "succeeded"}
	if actions := graph.frontier(runs, false); len(actions) != 0 {
		t.Fatalf("withdrawn finding scheduled another pass after completion: %#v", actions)
	}
	graph.Messages = append(graph.Messages, graphMessage{Type: messageFinding, To: []string{"api"}})
	if actions := graph.frontier(runs, false); len(actions) != 1 || actions[0] != (unitAction{"api", actionRequeue}) {
		t.Fatalf("unrelated open finding was not retained in the frontier: %#v", actions)
	}
}

// #704: a reviewed WorkGraph candidate whose combined verification was not configured is not publishable.
func TestUnverifiedCandidateIsNotPublishable(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: commit(4), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationNotConfigured, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(4), `{"review":{"verdict":"accept"}}`)
	response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+integration.ID+"/publish", `{"candidate_sha":"`+commit(4)+`"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "configure verify commands") {
		t.Fatalf("publishing an unverified candidate = %d %s", response.Code, response.Body.String())
	}
}

// #706: an integrated, reviewed, verified candidate waiting for publication authorization is reported as such,
// not as unfinished integration.
func TestReviewedCandidateAwaitsPublicationAsItsOwnState(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: commit(4), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(4), `{"review":{"verdict":"accept"}}`)
	if unit := harness.unit("integrate"); unit.State != unitAwaitingPublication || !strings.Contains(unit.Reason, "authorize pull request creation") {
		t.Fatalf("integrate unit = %s: %s", unit.State, unit.Reason)
	}
}

func TestFindingObligationProblemFailsClosedWhenGraphIsUnavailable(t *testing.T) {
	store := newWorkGraphStore(nil, nil, nil, nil)
	unknown := agentRun{GraphID: strings.Repeat("a", 32)}
	if problem := store.findingObligationProblem(unknown, commit(5)); problem == "" {
		t.Fatal("an unknown graph made finding obligations appear resolved")
	}
	if problem := store.findingObligationProblem(agentRun{}, commit(5)); problem != "" {
		t.Fatalf("a run outside WorkGraph has finding obligation problem %q", problem)
	}

	store.archived[unknown.GraphID] = archivedGraph{}
	store.archiveDir = t.TempDir()
	if problem := store.findingObligationProblem(unknown, commit(5)); problem == "" {
		t.Fatal("an unreadable archived graph made finding obligations appear resolved")
	}
}

func TestFindingObligationProblemReadsArchivedGraph(t *testing.T) {
	graph := &workGraph{ID: strings.Repeat("b", 32), Messages: []graphMessage{{
		Type: messageFinding, ID: "review-1", Lineage: "review-1", From: "operator", To: []string{"api"},
	}}}
	store := newWorkGraphStore(nil, nil, nil, nil)
	store.archived[graph.ID] = graph.archiveEntry()
	store.archive = map[string]any{}
	store.archive[graph.ID+".json"] = graph

	problem := store.findingObligationProblem(agentRun{GraphID: graph.ID}, commit(5))
	if !strings.Contains(problem, "review-1") {
		t.Fatalf("archived finding obligation problem = %q, want it to name review-1", problem)
	}
}
