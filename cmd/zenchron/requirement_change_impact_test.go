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

// deliverChildCandidate drives the harness objective's reviewed plan to a published pull request at candidate,
// authorizing publication as asDelegate (a person when empty). It returns the integrate run and its graph.
func deliverChildCandidate(t *testing.T, harness *graphHarness, candidate, asDelegate string) (agentRun, workGraph) {
	t.Helper()
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: candidate, BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), candidate, `{"review":{"verdict":"accept"}}`)
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+integration.ID+"/publish",
		fmt.Sprintf(`{"candidate_sha":%q,"as_delegate":%q}`, candidate, asDelegate)); response.Code != http.StatusAccepted {
		t.Fatalf("authorize publication as %q = %d %s", asDelegate, response.Code, response.Body.String())
	}
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: candidate, BaseCommit: commit(9),
		Output: "Merged.", Verification: workerapi.VerificationPassed, BranchPushed: true, Result: `{"integration":{}}`})
	run, _ := harness.store.get(integration.ID)
	if run.Publication != publicationPublished {
		t.Fatalf("candidate was not published: %#v", run)
	}
	return run, graph
}

// #632: a Task decomposed from an Objective delivers the Objective's requirements. A confirmed change makes it, its
// plan and its candidate stale, so a delegate may neither publish nor merge until the owner approves the change and
// the Task is re-planned; a pending revision changes nothing. The impact report shows all of it.
func TestRequirementChangeMakesDecomposedWorkAndItsCandidateStale(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	objectives := harness.store.graphs.objectives
	// Production links the objective store's products to the story store (workers.go); the harness keeps them apart.
	objectives.products.stories = harness.store.stories
	if objectives.obligations == nil {
		objectives.obligations, _ = openRegressionStore("")
	}
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	parentID := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`)).Proposals[0].ID
	decodeStory(t, harness.call(http.MethodPost, proposals+"/"+parentID+"/approve", `{"expected_revision":1}`))
	var child objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Card form","kind":"task","product_id":"`+
		item.ProductID+`","parent_id":"`+parentID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&child); err != nil || response.Code != http.StatusCreated || len(child.RequirementRefs) != 0 {
		t.Fatalf("create decomposed task = %d %#v: %v", response.Code, child, err)
	}
	harness.objectiveID = child.ID
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	harness.call(http.MethodPut, "/api/v1/products/"+item.ProductID+"/delivery-delegation", `{"delegate":"`+delegate+`",
		"repository_ids":["`+testProjectID+`"],"publish":true,"merge":true,"expires_at":"`+expires+`"}`)
	old, oldGraph := deliverChildCandidate(t, harness, commit(4), delegate)
	mergeProblem := func(run agentRun) string {
		_, _, problem := harness.store.delegatedMergeCheck(requestAccess{}, delegate, run.Repository, run.PullRequestNumber, run.CommitSHA)
		return problem
	}
	if problem := mergeProblem(old); problem != "" {
		t.Fatalf("a current candidate was refused: %s", problem)
	}
	evidence := harness.call(http.MethodPost, "/api/v1/agent-runs/"+old.ID+"/evidence", `{"kind":"browser","commit_sha":"`+commit(4)+
		`","result":"passed","summary":"Card form loads.","as_delegate":"`+delegate+`"}`)
	if evidence.Code != http.StatusCreated {
		t.Fatalf("record evidence = %d %s", evidence.Code, evidence.Body.String())
	}
	obligationID := strings.Repeat("f", 32)
	objectives.obligations.add([]regressionObligation{{ID: obligationID, ProductID: item.ProductID, Repository: old.Repository,
		ObjectiveID: child.ID, Criterion: "Card form loads", Method: "browser", OriginGraph: oldGraph.ID, Status: obligationActive,
		History: []obligationEvent{{At: time.Now().UTC(), By: "test", Action: "created"}}}})
	impact := func(access requestAccess) (int, requirementImpact) {
		t.Helper()
		request := withRequestAccess(httptest.NewRequest(http.MethodGet, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed+"/impact", nil), access)
		request.SetPathValue("id", item.ID)
		request.SetPathValue("requirement", confirmed)
		recorder := httptest.NewRecorder()
		harness.store.stories.requirementImpact(recorder, request)
		var report requirementImpact
		_ = json.NewDecoder(recorder.Body).Decode(&report)
		return recorder.Code, report
	}
	childOf := func(report requirementImpact) impactedItem {
		t.Helper()
		for _, impacted := range report.Items {
			if impacted.ID == child.ID {
				return impacted
			}
		}
		t.Fatalf("impact does not list the decomposed task: %#v", report.Items)
		return impactedItem{}
	}

	// An agent's pending rewording is not in force: nothing is stale.
	stories := harness.store.stories
	stories.mu.Lock()
	stored := stories.items[item.ID]
	if problems := stored.admitDiscovery(discoveryResult{Requirements: []proposedRequirement{{Statement: "Ten payment methods; unpaid orders expire after 30 minutes",
		Kind: "functional", Sources: stored.Requirements[0].Sources, Revises: confirmed}}}, agentRun{AgentName: "Analyst"},
		storyDiscovery{RequirementRevisions: stored.requirementRevisions()}, stored.Entries); len(problems) != 0 {
		t.Fatalf("revision refused: %v", problems)
	}
	stories.items[item.ID] = stored
	stories.mu.Unlock()
	code, report := impact(requestAccess{})
	if code != http.StatusOK || report.EffectiveRevision != 2 || len(report.PendingRevisions) != 1 || childOf(report).Stale {
		t.Fatalf("impact with a pending revision = %d %#v", code, report)
	}
	if problem := mergeProblem(old); problem != "" {
		t.Fatalf("a pending revision blocked the merge: %s", problem)
	}

	// The owner confirms the change: the inherited requirement makes the task, its plan and its candidate stale.
	harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed, `{"status":"confirmed","expected_revision":3}`)
	code, report = impact(requestAccess{})
	impacted := childOf(report)
	if code != http.StatusOK || report.EffectiveRevision != 4 || len(report.PendingRevisions) != 0 || len(report.Items) != 2 ||
		!impacted.Stale || impacted.InheritedFrom != parentID || impacted.ApprovedRevision != 2 ||
		len(impacted.Plans) != 1 || !impacted.Plans[0].Stale || len(impacted.Graphs) != 1 {
		t.Fatalf("impact after the confirmed change = %d %#v", code, report)
	}
	graph := impacted.Graphs[0]
	if graph.ID != oldGraph.ID || graph.CandidateSHA != commit(4) || len(graph.Evidence) != 1 || graph.Evidence[0].Result != "passed" ||
		len(graph.Obligations) != 1 || graph.Obligations[0].ID != obligationID {
		t.Fatalf("impacted graph = %#v", graph)
	}
	accept := harness.call(http.MethodPost, "/api/v1/objectives/"+child.ID+"/accept", `{"expected_revision":1,"evidence":"Checked"}`)
	if accept.Code != http.StatusConflict || !strings.Contains(accept.Body.String(), "changed after") {
		t.Fatalf("accepting the stale decomposed task = %d %s", accept.Code, accept.Body.String())
	}
	want := "requirement " + confirmed[:8] + " changed after"
	if problem := mergeProblem(old); !strings.Contains(problem, want) {
		t.Fatalf("stale candidate merge problem = %q, want %q", problem, want)
	}
	publish := harness.call(http.MethodPost, "/api/v1/agent-runs/"+old.ID+"/publish", `{"candidate_sha":"`+commit(4)+`","as_delegate":"`+delegate+`"}`)
	if publish.Code != http.StatusConflict || !strings.Contains(publish.Body.String(), want) {
		t.Fatalf("delegated publish of the stale candidate = %d %s", publish.Code, publish.Body.String())
	}
	// A person's publication keeps its earlier rules: no staleness check, the existing pull request answers.
	personal := harness.call(http.MethodPost, "/api/v1/agent-runs/"+old.ID+"/publish", `{"candidate_sha":"`+commit(4)+`"}`)
	if personal.Code != http.StatusConflict || strings.Contains(personal.Body.String(), want) ||
		!strings.Contains(personal.Body.String(), "already has a pull request") {
		t.Fatalf("a person's publish of the stale candidate = %d %s", personal.Code, personal.Body.String())
	}

	// A person without access to the product sees no impact at all; one who sees the product but not the repository
	// sees the item without its plans and graphs.
	if code, _ := impact(requestAccess{enforced: true, user: "outsider"}); code != http.StatusNotFound {
		t.Fatalf("impact for an outsider = %d, want 404", code)
	}
	original := objectives.products.items[item.ProductID]
	shared := original
	shared.AccessRepositories = map[string]string{strings.Repeat("7", 32): "github.com/acme/docs"}
	harness.store.stories.products.items[item.ProductID] = shared
	objectives.products.items[item.ProductID] = shared
	code, report = impact(requestAccess{enforced: true, user: "writer", repositories: []string{"github.com/acme/docs"}})
	if hidden := childOf(report); code != http.StatusOK || len(hidden.Plans) != 0 || len(hidden.Graphs) != 0 {
		t.Fatalf("impact without the repository grant = %d %#v", code, hidden)
	}
	harness.store.stories.products.items[item.ProductID] = original
	objectives.products.items[item.ProductID] = original

	// The owner approves the change into the Objective; the old candidate stays stale, a re-plan is current.
	reproposed := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments with expiry","requirement_ids":["`+confirmed+`"]}`)).Proposals[1].ID
	if response := harness.call(http.MethodPost, proposals+"/"+reproposed+"/approve", `{"expected_revision":1,"objective_id":"`+parentID+`"}`); response.Code != http.StatusCreated {
		t.Fatalf("approve the change into the objective = %d %s", response.Code, response.Body.String())
	}
	if problem := mergeProblem(old); !strings.Contains(problem, want) {
		t.Fatalf("the candidate planned before the change became mergeable: %q", problem)
	}
	// A plan saved before plans froze revisions is judged by when the revision in force was confirmed.
	graphs := harness.store.graphs
	graphs.mu.Lock()
	for index := range graphs.plans[child.ID] {
		graphs.plans[child.ID][index].RequirementRefs = nil
	}
	graphs.mu.Unlock()
	if problem := mergeProblem(old); !strings.Contains(problem, want) {
		t.Fatalf("a legacy plan's candidate became mergeable after the change was approved: %q", problem)
	}
	if _, report = impact(requestAccess{}); !childOf(report).Plans[0].Stale {
		t.Fatalf("impact shows the legacy plan current: %#v", childOf(report).Plans)
	}
	harness.pullNumber, harness.pullHead = 24, commit(6)
	current, _ := deliverChildCandidate(t, harness, commit(6), delegate)
	// The regression obligation the stale graph delivered still binds the re-planned candidate.
	if problem := mergeProblem(current); !strings.Contains(problem, "regression obligation "+obligationID[:8]) {
		t.Fatalf("the re-planned candidate skipped the existing regression obligation: %q", problem)
	}
	recheck := harness.call(http.MethodPost, "/api/v1/agent-runs/"+current.ID+"/evidence", `{"kind":"browser","commit_sha":"`+commit(6)+
		`","result":"passed","summary":"Card form still loads.","obligation":"`+obligationID+`","as_delegate":"`+delegate+`"}`)
	if recheck.Code != http.StatusCreated {
		t.Fatalf("record regression evidence = %d %s", recheck.Code, recheck.Body.String())
	}
	if problem := mergeProblem(current); problem != "" {
		t.Fatalf("the re-planned candidate was refused: %s", problem)
	}
	if _, report = impact(requestAccess{}); childOf(report).Stale || childOf(report).ApprovedRevision != 4 || childOf(report).Plans[0].Stale {
		t.Fatalf("impact after the re-plan = %#v", childOf(report))
	}
}
