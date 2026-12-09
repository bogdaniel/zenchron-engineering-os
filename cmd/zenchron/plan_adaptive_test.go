package main

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #817: the shape recommended before planning follows the objective's requirements and the repository's recorded
// merge conflicts.
func TestRecommendedStrategyFollowsTheFacts(t *testing.T) {
	conflicts := []runOutcome{{TerminationReason: workerapi.TerminationMergeConflict},
		{TerminationReason: workerapi.TerminationMergeConflict}}
	for name, test := range map[string]struct {
		requirements int
		outcomes     []runOutcome
		want         string
	}{
		"small fix": {1, conflicts, strategySingle},
		"coupled":   {3, conflicts, strategySequential},
		"disjoint":  {2, conflicts[:1], strategyParallel},
		"staged":    {5, nil, strategyMultiStage},
	} {
		if got, reason := recommendStrategy(test.requirements, test.outcomes); got != test.want || reason == "" {
			t.Errorf("%s: recommended %q (%q), want %s", name, got, reason, test.want)
		}
	}
}

// #817: a plan larger than recommended is refused unless it states why, and the recommendation is recorded.
func TestPlanLargerThanRecommendedNeedsAStatedReason(t *testing.T) {
	harness := newGraphHarness(t)
	unstated := strings.Replace(harness.reviewedPlan(), `"shape_reason":"Each fixture producer owns its own directory.",`, "", 1)
	_, response := harness.propose(unstated)
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "larger than the recommended single") {
		t.Fatalf("unstated parallel plan = HTTP %d %s", response.StatusCode, body)
	}
	plan, response := harness.propose(harness.reviewedPlan())
	if response.StatusCode != http.StatusCreated || plan.RecommendedStrategy != strategySingle ||
		plan.Strategy != strategyParallel || plan.ShapeReason == "" {
		t.Fatalf("stated plan = HTTP %d %+v", response.StatusCode, plan)
	}
}

// #817: a plan proposed before the current checks existed is re-checked at approval, and queues nothing when it fails.
func TestApprovalRechecksAPlanProposedBeforeTheCurrentRules(t *testing.T) {
	for name, legacy := range map[string]func(*objectivePlan){
		"undeclared owns": func(plan *objectivePlan) { plan.Units[0].Owns = nil },
		"unstated shape":  func(plan *objectivePlan) { plan.ShapeReason, plan.RecommendedStrategy = "", "" },
	} {
		harness := newGraphHarness(t)
		proposed, _ := harness.propose(harness.reviewedPlan())
		harness.store.graphs.mu.Lock()
		legacy(&harness.store.graphs.plans[harness.objectiveID][proposed.Revision-1])
		harness.store.graphs.mu.Unlock()
		response := harness.call(http.MethodPost, harness.approvePath(proposed.Revision), "")
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "the current proposal checks") {
			t.Fatalf("%s: approval = %d %s", name, response.Code, response.Body.String())
		}
		if harness.runCount() != 0 {
			t.Fatalf("%s: a refused plan queued runs", name)
		}
	}
}

// #817: a compiled plan keeps compiling without owns, but its undeclared concurrent producers never run in parallel.
func TestCompiledPlanWithUndeclaredProducersRunsOneUnitAtATime(t *testing.T) {
	plan := objectivePlan{WorkflowMode: workflowModeCompiled, planProposal: planProposal{MaxParallel: 2,
		Units: []planUnit{{Key: "api", Kind: unitProduce}, {Key: "ui", Kind: unitProduce}}}}
	if plan.graphParallel() != 1 || len(plan.currentProposalProblems()) != 0 {
		t.Fatalf("compiled undeclared: parallel %d, problems %v", plan.graphParallel(), plan.currentProposalProblems())
	}
	plan.Units[0].Owns, plan.Units[1].Owns = []string{"api/"}, []string{"ui/"}
	if plan.graphParallel() != 2 {
		t.Fatalf("compiled with owns: parallel %d, want 2", plan.graphParallel())
	}
}

// #821: units left to Zenchron are routed to eligible, independent profiles with a recorded rationale; a named
// profile is never replaced.
func TestPlanRoutesAutoUnitsAndKeepsPinnedOnes(t *testing.T) {
	harness := newGraphHarness(t)
	auto := harness.planBody(unitJSON("api", unitProduce, "auto"), unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("review", unitReview, "", "integrate"))
	plan, response := harness.propose(auto)
	if response.StatusCode != http.StatusCreated || plan.Units[0].AgentID != harness.profile.ID ||
		plan.Units[2].AgentID != harness.reviewer.ID ||
		!strings.Contains(plan.Units[0].AssignmentReason, "first eligible profile by name") {
		t.Fatalf("routed plan = HTTP %d %+v", response.StatusCode, plan.Units)
	}
	pinned := harness.planBody(unitJSON("api", unitProduce, harness.second.ID), unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("review", unitReview, "auto", "integrate"))
	if plan, response = harness.propose(pinned); response.StatusCode != http.StatusCreated ||
		plan.Units[0].AgentID != harness.second.ID || plan.Units[0].AssignmentReason != "" {
		t.Fatalf("pinned plan = HTTP %d %+v", response.StatusCode, plan.Units)
	}
}

// #821: evidence ranks among eligible profiles, a reviewer is independent of the producers it judges, learned routing
// can be disabled, and a used-up delegated run budget refuses routing instead of assigning anyway.
func TestAutoAssignmentAppliesConstraintsBeforeEvidence(t *testing.T) {
	alpha := routingProfile("a1", "Alpha engineer", workerapi.ProviderCodex, "code.write")
	beta := routingProfile("a2", "Beta engineer", workerapi.ProviderClaude, "code.write")
	codexReviewer := routingProfile("a3", "Codex reviewer", workerapi.ProviderCodex, "git.diff")
	claudeReviewer := routingProfile("a4", "Claude reviewer", workerapi.ProviderClaude, "git.diff")
	profiles := map[string]agentProfile{}
	for _, profile := range []agentProfile{alpha, beta, codexReviewer, claudeReviewer} {
		profiles[profile.ID] = profile
	}
	worker := workerRecord{Name: "mac", Providers: []workerapi.ProviderStatus{
		{ID: workerapi.ProviderCodex, Version: "0.173.0", Ready: true, SandboxedCommands: true},
		{ID: workerapi.ProviderClaude, Version: "2.1.330", Ready: true, SandboxedCommands: true}}}
	evaluation := agentEvaluation{Cohorts: []agentCohort{
		cohortFor(workerapi.ProviderCodex, "0.173.0", roleProducer, 20, 8, 0, 0),
		cohortFor(workerapi.ProviderClaude, "2.1.330", roleProducer, 20, 18, 0, 0)}}
	proposal := func() *planProposal {
		return &planProposal{Units: []planUnit{{Key: "api", Kind: unitProduce, AgentID: "auto"},
			{Key: "integrate", Kind: unitIntegrate, DependsOn: []string{"api"}},
			{Key: "review", Kind: unitReview, DependsOn: []string{"integrate"}}}}
	}
	vendor := engineeringPolicy{Version: 3, Obligations: policyObligations{MinReviews: 1,
		Independence: []string{independenceVendorFamily}}}

	learned := proposal()
	if problems := assignAutoUnits(learned, profiles, worker, "github.com/acme/api", nil, evaluation, vendor); len(problems) != 0 ||
		learned.Units[0].AgentID != "a2" || learned.Units[2].AgentID != "a3" || !strings.Contains(learned.Units[0].AssignmentReason, "rank 1") ||
		!strings.Contains(learned.Units[0].AssignmentReason, "2.1.330") {
		t.Fatalf("learned routing: %v %+v", problems, learned.Units)
	}

	vendor.Obligations.DeterministicRouting = true
	deterministic := proposal()
	if problems := assignAutoUnits(deterministic, profiles, worker, "github.com/acme/api", nil, agentEvaluation{}, vendor); len(problems) != 0 ||
		deterministic.Units[0].AgentID != "a1" || deterministic.Units[2].AgentID != "a4" ||
		!strings.Contains(deterministic.Units[0].AssignmentReason, "learned routing is disabled by engineering policy v3") {
		t.Fatalf("deterministic routing: %v %+v", problems, deterministic.Units)
	}

	exhausted := proposal()
	budget := routingBudget{RunsThisMonth: 5, MaxRunsPerMonth: 5}
	problems := assignAutoUnits(exhausted, profiles, worker, "github.com/acme/api", &budget, evaluation, engineeringPolicy{})
	if len(problems) != 2 || !strings.Contains(problems[0], "delegated budget of 5 runs") || exhausted.Units[0].AgentID != "auto" {
		t.Fatalf("exhausted budget: %v %+v", problems, exhausted.Units)
	}
}

// #821 review: runs of an objective the proposer cannot see in the same repository change neither the recommendation
// nor the routing evidence (and so no assignment or its reason); a visible objective's runs do.
func TestHiddenObjectivesDoNotInfluenceRecommendationOrRouting(t *testing.T) {
	harness := newGraphHarness(t)
	store, repository := harness.store.graphs, "github.com/acme/platform"
	hiddenProduct := product{ID: strings.Repeat("d", 32), Name: "Hidden", CreatedBy: "mallory",
		AccessRepositories: map[string]string{"secret": "github.com/acme/secret"}}
	store.objectives.products.items[hiddenProduct.ID] = hiddenProduct
	objectives := map[string]objective{
		"visible": {ID: strings.Repeat("1", 32), CreatedBy: "alice"},
		"hidden":  {ID: strings.Repeat("2", 32), CreatedBy: "mallory", ProductID: hiddenProduct.ID},
	}
	for name, item := range objectives {
		store.objectives.items[item.ID] = item
		graphID := strings.Repeat(map[string]string{"visible": "e", "hidden": "f"}[name], 32)
		store.plans[item.ID] = []objectivePlan{{ObjectiveID: item.ID, Revision: 1, GraphID: graphID}}
		for index := range 2 {
			id := name + "-conflict-" + string(rune('a'+index))
			store.runs.items[id] = agentRun{ID: id, GraphID: graphID, Repository: repository, Status: "failed",
				TerminationReason: workerapi.TerminationMergeConflict}
		}
	}
	alice := requestAccess{enforced: true, user: "alice", repositories: []string{repository}}
	outcomes := store.visibleRepositoryOutcomes(alice, repository)
	if len(outcomes) != 2 {
		t.Fatalf("alice sees %d outcomes, want only the 2 of her own objective", len(outcomes))
	}
	if strategy, reason := recommendStrategy(2, outcomes); strategy != strategySequential || !strings.Contains(reason, "2 recorded runs") {
		t.Fatalf("recommendation = %s (%s), want sequential from 2 visible conflicts", strategy, reason)
	}
	delete(store.objectives.items, objectives["visible"].ID)
	if outcomes = store.visibleRepositoryOutcomes(alice, repository); len(outcomes) != 0 {
		t.Fatalf("hidden objective's runs reached alice: %d outcomes", len(outcomes))
	}
	if strategy, _ := recommendStrategy(2, outcomes); strategy != strategyParallel {
		t.Fatalf("hidden conflicts changed the recommendation to %s", strategy)
	}
	if evaluation := evaluateAgents(outcomes); len(evaluation.Cohorts) != 0 {
		t.Fatalf("hidden runs reached routing evidence: %+v", evaluation.Cohorts)
	}
}
