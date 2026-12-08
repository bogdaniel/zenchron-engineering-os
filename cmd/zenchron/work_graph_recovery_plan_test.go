package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func (harness *graphHarness) recoveryPlan(graphID string) (recoveryProposal, *httptest.ResponseRecorder) {
	harness.t.Helper()
	response := harness.call(http.MethodGet, "/api/v1/work-graphs/"+graphID+"/recovery-plan", "")
	var proposal recoveryProposal
	if response.Code == http.StatusOK {
		if err := json.NewDecoder(strings.NewReader(response.Body.String())).Decode(&proposal); err != nil {
			harness.t.Fatal(err)
		}
	}
	return proposal, response
}

func recoveryDecision(t *testing.T, proposal recoveryProposal, key string) recoveryUnit {
	t.Helper()
	for _, unit := range proposal.Units {
		if unit.Key == key {
			return unit
		}
	}
	t.Fatalf("recovery proposal has no unit %q: %#v", key, proposal.Units)
	return recoveryUnit{}
}

// #279: a failed graph is recovered by admitting the accepted producer's candidate instead of rebuilding it; the
// failed producer, every review and the integration run again, and the proposal goes through the normal propose path.
func TestRecoveryPlanReusesAcceptedProducersAndRerunsTheRest(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.planBody(
		unitJSON("api", unitProduce, harness.profile.ID), unitJSON("ui", unitProduce, harness.second.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("review-ui", unitReview, harness.reviewer.ID, "ui"),
		unitJSON("integrate", unitIntegrate, "", "review-api", "review-ui"),
		unitJSON("review-all", unitReview, harness.reviewer.ID, "integrate")))
	api, ui := harness.claimUnit("api"), harness.claimUnit("ui")
	harness.handOff(api, commit(1), "api")
	harness.verdict(harness.claimUnit("review-api"), commit(1), `{"review":{"verdict":"accept"}}`)
	if _, response := harness.recoveryPlan(graph.ID); response.Code != http.StatusConflict {
		t.Fatalf("recovery of an active graph = %d, want 409", response.Code)
	}
	harness.report(ui, workerapi.AgentRunResult{Status: "failed", Error: "provider crashed"})
	if status := harness.graph().Status; status != graphFailed {
		t.Fatalf("graph status after the failed producer = %s", status)
	}

	proposal, response := harness.recoveryPlan(graph.ID)
	if response.Code != http.StatusOK {
		t.Fatalf("recovery plan = %d %s", response.Code, response.Body.String())
	}
	if reused := recoveryDecision(t, proposal, "api"); !reused.Reuse || reused.FromRun != api.ID {
		t.Fatalf("accepted producer = %#v, want reuse of run %s", reused, api.ID)
	}
	for _, key := range []string{"ui", "review-api", "review-ui", "integrate", "review-all"} {
		if decision := recoveryDecision(t, proposal, key); decision.Reuse || decision.FromRun != "" {
			t.Fatalf("unit %s is reused: %#v", key, decision)
		}
	}

	outsider := withRequestAccess(httptest.NewRequest(http.MethodGet, "/api/v1/work-graphs/"+graph.ID+"/recovery-plan", nil),
		requestAccess{enforced: true, user: "outsider"})
	outsider.SetPathValue("id", graph.ID)
	refused := httptest.NewRecorder()
	harness.store.graphs.recoveryPlan(refused, outsider)
	if refused.Code != http.StatusNotFound {
		t.Fatalf("recovery plan for a caller without access = %d, want 404", refused.Code)
	}

	body, _ := json.Marshal(map[string]any{"project_id": proposal.ProjectID, "plan": proposal.Plan})
	plan, proposed := harness.propose(string(body))
	if proposed.StatusCode != http.StatusCreated || plan.Status != planProposed {
		t.Fatalf("propose recovery plan = %d %#v", proposed.StatusCode, plan)
	}
	for _, unit := range plan.Units {
		if want := map[string]string{"api": api.ID}[unit.Key]; unit.FromRun != want {
			t.Fatalf("proposed unit %s from_run = %q, want %q", unit.Key, unit.FromRun, want)
		}
	}
}

// #786/#799: a candidate planned against a requirement revision that is no longer in force is never reused.
func TestRecoveryPlanDoesNotReuseCandidatesOfAStaleRequirement(t *testing.T) {
	harness, item, confirmed, _, _ := inheritingTask(t)
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	harness.verdict(harness.claimUnit("review-api"), commit(1), `{"review":{"verdict":"accept"}}`)
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/cancel", ""); response.Code != http.StatusOK {
		t.Fatalf("cancel = %d %s", response.Code, response.Body.String())
	}
	if proposal, _ := harness.recoveryPlan(graph.ID); !recoveryDecision(t, proposal, "api").Reuse {
		t.Fatalf("a current accepted candidate was not reused: %#v", proposal.Units)
	}

	stories := harness.store.stories
	stories.mu.Lock()
	stored := stories.items[item.ID]
	if problems := stored.admitDiscovery(discoveryResult{Requirements: []proposedRequirement{{Statement: "Ten payment methods only",
		Kind: "functional", Sources: stored.Requirements[0].Sources, Revises: confirmed}}}, agentRun{AgentName: "Analyst"},
		storyDiscovery{RequirementRevisions: stored.requirementRevisions()}, stored.Entries); len(problems) != 0 {
		t.Fatalf("revision refused: %v", problems)
	}
	stories.items[item.ID] = stored
	stories.mu.Unlock()
	harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed, `{"status":"confirmed","expected_revision":3}`)

	proposal, response := harness.recoveryPlan(graph.ID)
	stale := recoveryDecision(t, proposal, "api")
	if response.Code != http.StatusOK || stale.Reuse || stale.FromRun != "" || !strings.Contains(stale.Reason, "changed after") {
		t.Fatalf("stale candidate = %d %#v", response.Code, stale)
	}
	if proposal.Plan.Units[0].FromRun != "" {
		t.Fatalf("stale candidate was admitted: %#v", proposal.Plan.Units[0])
	}
}

// A unit is reused only when settled() would let its candidate be consumed; a producer that builds on a producer that
// runs again runs again too.
func TestRecoveryPlanRerunsUnitsWhoseCandidateIsNotSettled(t *testing.T) {
	accept := `{"review":{"verdict":"accept"}}`
	mutate := func(harness *graphHarness, graphID string, change func(graph *workGraph)) {
		harness.store.graphs.mu.Lock()
		defer harness.store.graphs.mu.Unlock()
		change(harness.store.graphs.graphs[graphID])
	}
	cases := []struct {
		name, reason string
		after        func(harness *graphHarness, graphID string)
	}{
		// A blocking review requeues the producer for remediation, so its run no longer holds a finished candidate.
		{"review blocked", "no finished candidate commit", func(harness *graphHarness, _ string) {
			harness.verdict(harness.claimUnit("review-api"), commit(1), blockAPI)
		}},
		{"review outdated", "has not accepted its latest candidate", func(harness *graphHarness, graphID string) {
			harness.verdict(harness.claimUnit("review-api"), commit(1), accept)
			mutate(harness, graphID, func(graph *workGraph) { graph.unit("review-api").Seen = 0 })
		}},
		{"open finding", "unanswered findings", func(harness *graphHarness, graphID string) {
			harness.verdict(harness.claimUnit("review-api"), commit(1), accept)
			mutate(harness, graphID, func(graph *workGraph) {
				graph.add(graphMessage{Type: messageFinding, From: "operator", To: []string{"api"}, Title: "Fix it"})
			})
		}},
		{"open decision", "waits for a decision", func(harness *graphHarness, graphID string) {
			harness.verdict(harness.claimUnit("review-api"), commit(1), accept)
			mutate(harness, graphID, func(graph *workGraph) {
				graph.add(graphMessage{Type: messageDecisionRequest, From: "api", Body: "Comma or semicolon?"})
			})
		}},
		{"failed or restarted", "run again", func(harness *graphHarness, graphID string) {
			harness.verdict(harness.claimUnit("review-api"), commit(1), accept)
			mutate(harness, graphID, func(graph *workGraph) { graph.unit("api").Restart = true })
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			harness := newGraphHarness(t)
			graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
				unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
				unitJSON("ui", unitProduce, harness.second.ID, "review-api"),
				unitJSON("integrate", unitIntegrate, "", "ui"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
			harness.handOff(harness.claimUnit("api"), commit(1), "api")
			test.after(harness, graph.ID)
			if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/cancel", ""); response.Code != http.StatusOK {
				t.Fatalf("cancel = %d %s", response.Code, response.Body.String())
			}
			proposal, response := harness.recoveryPlan(graph.ID)
			if response.Code != http.StatusOK {
				t.Fatalf("recovery plan = %d %s", response.Code, response.Body.String())
			}
			if api := recoveryDecision(t, proposal, "api"); api.Reuse || !strings.Contains(api.Reason, test.reason) {
				t.Fatalf("api = %#v, want re-run because %q", api, test.reason)
			}
			if ui := recoveryDecision(t, proposal, "ui"); ui.Reuse {
				t.Fatalf("ui builds on a re-run producer but is reused: %#v", ui)
			}
		})
	}
}

// The recovery walk resolves a producer's upstream through review units only: validation refuses a producer that
// depends on the integrate unit, so no recovery plan can contain one.
func TestPlanRefusesAProducerThatDependsOnIntegration(t *testing.T) {
	harness := newGraphHarness(t)
	_, response := harness.propose(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate"),
		unitJSON("late", unitProduce, harness.second.ID, "integrate")))
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("producer depending on integrate = HTTP %d, want 400", response.StatusCode)
	}
}
