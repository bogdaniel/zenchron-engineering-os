package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func routingProfile(id, name, provider string, tools ...string) agentProfile {
	return agentProfile{ID: id, Name: name, Provider: provider, Status: "active", Tools: tools, Version: 1}
}

func cohortFor(provider, version, role string, runs, firstAttempt, withCost int, cost float64) agentCohort {
	cohort := agentCohort{Provider: provider, ProviderVersion: version, Model: "provider default", Role: role,
		Repository: "github.com/acme/api", Runs: runs, FirstAttemptSucceeded: firstAttempt, RunsWithCost: withCost,
		CostUSD: cost, MedianActiveSeconds: 60}
	cohort.finish()
	return cohort
}

// #815 capability 8: hard eligibility comes before any ranking, ranking uses only the evidence of the version the
// worker runs, an unknown cost never looks cheap, and an unavailable provider falls back to the next eligible agent.
func TestAgentRoutingRanksOnlyEligibleAgentsByEvidence(t *testing.T) {
	codexWriter := routingProfile("a1", "Codex engineer", workerapi.ProviderCodex, "code.write", "tests.run")
	claudeWriter := routingProfile("a2", "Claude engineer", workerapi.ProviderClaude, "code.write", "tests.run")
	newcomer := routingProfile("a3", "New engineer", workerapi.ProviderCodex, "code.write", "tests.run")
	newcomer.Model = "gpt-6"
	noTests := routingProfile("a4", "Editor", workerapi.ProviderCodex, "code.write")
	reviewer := routingProfile("a5", "Reviewer", workerapi.ProviderClaude, "git.diff")
	disabled := routingProfile("a6", "Retired", workerapi.ProviderCodex, "code.write", "tests.run")
	disabled.Status = "disabled"
	profiles := map[string]agentProfile{}
	for _, profile := range []agentProfile{codexWriter, claudeWriter, newcomer, noTests, reviewer, disabled} {
		profiles[profile.ID] = profile
	}
	worker := workerRecord{Name: "mac", Providers: []workerapi.ProviderStatus{
		{ID: workerapi.ProviderCodex, Version: "0.173.0", Ready: true, SandboxedCommands: true},
		{ID: workerapi.ProviderClaude, Version: "2.1.330", Ready: true, SandboxedCommands: true}}}
	evaluation := agentEvaluation{Cohorts: []agentCohort{
		cohortFor(workerapi.ProviderCodex, "0.173.0", roleProducer, 20, 16, 0, 0),
		cohortFor(workerapi.ProviderClaude, "2.1.330", roleProducer, 20, 16, 20, 4),
		// A strong record of an older Codex version must not rank today's version.
		cohortFor(workerapi.ProviderCodex, "0.170.0", roleProducer, 40, 40, 0, 0),
	}}
	byID := func(candidates []routingCandidate) map[string]routingCandidate {
		result := map[string]routingCandidate{}
		for _, candidate := range candidates {
			result[candidate.AgentID] = candidate
		}
		return result
	}
	routed := byID(routeAgents(profiles, worker, "github.com/acme/api", roleProducer, []string{"tests.run"}, "", evaluation))
	// Equal success: the known cost ranks before the unknown one, which is never treated as cheaper.
	if routed["a2"].Rank != 1 || routed["a1"].Rank != 2 || routed["a2"].CostState != costKnown || routed["a1"].CostState != costUnknown ||
		routed["a1"].MeanKnownCostUSD != nil || *routed["a2"].MeanKnownCostUSD != 0.2 {
		t.Fatalf("ranked producers = %+v / %+v", routed["a1"], routed["a2"])
	}
	if newcomerRoute := routed["a3"]; !newcomerRoute.Eligible || newcomerRoute.Rank != 0 || newcomerRoute.Evidence != evidenceInsufficient {
		t.Fatalf("cold-start candidate = %+v", newcomerRoute)
	}
	for id, want := range map[string]string{"a4": "needs tests.run", "a5": "may not write code", "a6": "disabled"} {
		if candidate := routed[id]; candidate.Eligible || candidate.Rank != 0 || !strings.Contains(candidate.Reason, want) {
			t.Errorf("%s = %+v, want refused for %q", id, candidate, want)
		}
	}

	// Provider fallback: Claude signs out, so the Codex engineer is the first eligible choice.
	worker.Providers[1] = workerapi.ProviderStatus{ID: workerapi.ProviderClaude, Ready: false, Reason: "not signed in"}
	fallback := routeAgents(profiles, worker, "github.com/acme/api", roleProducer, []string{"tests.run"}, "", evaluation)
	if fallback[0].AgentID != "a1" || fallback[0].Rank != 1 || byID(fallback)["a2"].Eligible ||
		!strings.Contains(byID(fallback)["a2"].Reason, "not signed in") {
		t.Fatalf("fallback order = %+v", fallback)
	}

	// Reviewers: read-only profiles only, never the reviewed agent, and only with sandboxed commands.
	worker.Providers[1] = workerapi.ProviderStatus{ID: workerapi.ProviderClaude, Version: "2.1.330", Ready: true}
	reviews := byID(routeAgents(profiles, worker, "github.com/acme/api", roleReviewer, nil, "a5", evaluation))
	if reviews["a5"].Eligible || !strings.Contains(reviews["a5"].Reason, "independent") ||
		!strings.Contains(reviews["a5"].Reason, "cannot run Git and checks") || reviews["a1"].Eligible {
		t.Fatalf("review routing = %+v / %+v", reviews["a5"], reviews["a1"])
	}
}

// The routing API refuses unknown roles and reveals nothing about a project the caller may not read.
func TestAgentRoutingAPIChecksRoleAndAccess(t *testing.T) {
	harness := newGraphHarness(t)
	path := "/api/v1/projects/" + testProjectID + "/agent-routing"
	if response := harness.call("GET", path+"?role=owner", ""); response.Code != 400 {
		t.Fatalf("unknown role = HTTP %d", response.Code)
	}
	outsider := requestAccess{enforced: true, user: "outsider", repositories: []string{"github.com/other/repo"}}
	if response := harness.callAs(outsider, "GET", path+"?role=producer", ""); response.Code != 404 {
		t.Fatalf("unreadable project = HTTP %d", response.Code)
	}
	if response := harness.call("GET", path+"?role=producer&product_id="+strings.Repeat("f", 32), ""); response.Code != 404 {
		t.Fatalf("unknown product = HTTP %d", response.Code)
	}
	response := harness.call("GET", path+"?role=producer&capabilities=code.write,%20tests.run", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"candidates":[`) {
		t.Fatalf("routing = HTTP %d %s", response.Code, response.Body.String())
	}
}

// The ranking is one total order: shuffled candidates always rank the same way (review of #821).
func TestRoutingOrderIsIndependentOfInputOrder(t *testing.T) {
	candidate := func(id string, cost string, mean, median float64) routingCandidate {
		rate := 0.8
		result := routingCandidate{AgentID: id, Name: id, Eligible: true, Evidence: evidenceLimited, CostState: cost,
			FirstAttemptSuccessRate: &rate, MedianActiveSeconds: &median}
		if cost == costKnown {
			result.MeanKnownCostUSD = &mean
		}
		return result
	}
	a, b, c := candidate("a", costKnown, 1, 100), candidate("b", costUnknown, 0, 50), candidate("c", costKnown, 2, 10)
	for _, input := range [][]routingCandidate{{a, b, c}, {b, c, a}, {c, a, b}, {c, b, a}} {
		sorted := slices.Clone(input)
		slices.SortFunc(sorted, compareCandidates)
		if sorted[0].AgentID != "a" || sorted[1].AgentID != "c" || sorted[2].AgentID != "b" {
			t.Fatalf("order from %v = %s %s %s", []string{input[0].AgentID, input[1].AgentID, input[2].AgentID},
				sorted[0].AgentID, sorted[1].AgentID, sorted[2].AgentID)
		}
	}
}

// Budgets come before ranking: a used delegated run cap excludes everyone, a known cost above the remaining monthly
// budget excludes that candidate, and an unknown cost is reported as unchecked rather than assumed to fit.
func TestRoutingAppliesProductBudgets(t *testing.T) {
	candidate := func(id, state string, mean float64) routingCandidate {
		rate, median := 0.9, 10.0
		result := routingCandidate{AgentID: id, Name: id, Eligible: true, Evidence: evidenceLimited, CostState: state,
			FirstAttemptSuccessRate: &rate, MedianActiveSeconds: &median, Reason: "eligible"}
		if state != costUnknown {
			result.MeanKnownCostUSD = &mean
		}
		return result
	}
	remaining := 1.0
	candidates := []routingCandidate{candidate("expensive", costKnown, 2), candidate("cheap", costKnown, 0.5),
		candidate("unknown", costUnknown, 0)}
	applyBudget(candidates, routingBudget{RemainingUSD: &remaining})
	byID := map[string]routingCandidate{}
	for _, item := range candidates {
		byID[item.AgentID] = item
	}
	if byID["expensive"].Eligible || !strings.Contains(byID["expensive"].Reason, "remaining monthly budget of $1.00") ||
		byID["cheap"].Rank != 1 || !byID["unknown"].Eligible || !strings.Contains(byID["unknown"].Reason, "could not be checked") {
		t.Fatalf("budgeted routing = %+v", candidates)
	}
	capped := []routingCandidate{candidate("cheap", costKnown, 0.5)}
	applyBudget(capped, routingBudget{RunsThisMonth: 50, MaxRunsPerMonth: 50})
	if capped[0].Eligible || capped[0].Rank != 0 || !strings.Contains(capped[0].Reason, "50 runs this month is used") {
		t.Fatalf("run cap = %+v", capped[0])
	}
}
