package main

import (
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
	// Equal success: Claude's known cost does not beat Codex's unknown one, so the median and then the name decide.
	if routed["a2"].Rank == 0 || routed["a1"].Rank == 0 || routed["a2"].CostState != costKnown || routed["a1"].CostState != costUnknown ||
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
	response := harness.call("GET", path+"?role=producer&capabilities=code.write", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"candidates":[`) {
		t.Fatalf("routing = HTTP %d %s", response.Code, response.Body.String())
	}
}
