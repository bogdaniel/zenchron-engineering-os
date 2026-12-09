package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// autoAgentID asks Zenchron to route a produce or review unit (#821); an empty agent_id asks the same.
const autoAgentID = "auto"

func routedAutomatically(unit planUnit) bool {
	id := strings.ToLower(strings.TrimSpace(unit.AgentID))
	return (unit.Kind == unitProduce || unit.Kind == unitReview) && (id == "" || id == autoAgentID)
}

// routePlanUnits assigns every unit that left agent_id empty or "auto" through routeAgents, before the plan's
// assignments are pinned and validated; a unit that names a profile is never changed. Evidence is read only from
// outcomes, which the caller restricts to runs the proposer may see (visibleRepositoryOutcomes). The caller computes
// outcomes and budget because only it knows which locks it holds.
func (store *workGraphStore) routePlanUnits(proposal *planProposal, project projectRecord, productID string,
	profiles map[string]agentProfile, budget *routingBudget, outcomes []runOutcome) []string {
	if !slices.ContainsFunc(proposal.Units, routedAutomatically) {
		return nil
	}
	worker, online := store.runs.registry.onlineWorker(project.WorkerID)
	if !online {
		return []string{"units with agent_id \"auto\" are routed among the project's worker's providers, and that worker is offline"}
	}
	policy, _ := store.agents.policyFor(productID)
	evaluation := agentEvaluation{}
	if !policy.Obligations.DeterministicRouting {
		evaluation = evaluateAgents(outcomes)
	}
	return assignAutoUnits(proposal, profiles, worker, project.GitRemote, budget, evaluation, policy)
}

// routePlannedUnitsLocked routes a planner's plan as it is admitted; the caller holds store.mu.
func (store *workGraphStore) routePlannedUnitsLocked(plan *objectivePlan, productID string,
	profiles map[string]agentProfile) []string {
	if !slices.ContainsFunc(plan.Units, routedAutomatically) {
		return nil
	}
	project, online := store.runs.registry.onlineProject(plan.ProjectID)
	if !online {
		return []string{"units with agent_id \"auto\" are routed on the plan's project, which is offline"}
	}
	var budget *routingBudget
	if linked, exists := store.objectives.products.get(productID); productID != "" && exists {
		measured := productBudgetOf(linked, store.productRunsThisMonthLocked(productID))
		budget = &measured
	}
	outcomes := store.visibleRepositoryOutcomesLocked(proposerAccess(*plan), plan.Repository)
	return store.routePlanUnits(&plan.planProposal, project, productID, profiles, budget, outcomes)
}

// proposerAccess is what a planner plan's proposer may see when it is admitted without a request. No request means
// no access policy to consult, so it fails closed: the proposer sees the plan's repository and what they created, never
// more, even if they are an administrator. Without enforcement nobody is recorded and everything is visible.
func proposerAccess(plan objectivePlan) requestAccess {
	if plan.CreatedBy == "" {
		return requestAccess{}
	}
	return requestAccess{enforced: true, user: plan.CreatedBy, repositories: []string{plan.Repository}}
}

// visibleRepositoryOutcomes returns the settled outcomes, live and archived, of WorkGraph runs in repository whose
// objective access may see, so hidden objectives never change a recommendation, a ranking or its explanation.
func (store *workGraphStore) visibleRepositoryOutcomes(access requestAccess, repository string) []runOutcome {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.visibleRepositoryOutcomesLocked(access, repository)
}

// visibleRepositoryOutcomesLocked is visibleRepositoryOutcomes for a caller holding store.mu; it takes the run lock
// after it.
func (store *workGraphStore) visibleRepositoryOutcomesLocked(access requestAccess, repository string) []runOutcome {
	graphIDs := map[string]bool{}
	for objectiveID, plans := range store.plans {
		item, exists := store.objectives.get(objectiveID)
		if !exists || !store.objectives.visible(access, item) {
			continue
		}
		for _, plan := range plans {
			if plan.GraphID != "" {
				graphIDs[plan.GraphID] = true
			}
		}
	}
	store.runs.mu.Lock()
	defer store.runs.mu.Unlock()
	var outcomes []runOutcome
	for _, run := range store.runs.items {
		if outcome, settled := outcomeOf(run); settled && graphIDs[run.GraphID] && sameRepository(outcome.Repository, repository) {
			outcomes = append(outcomes, outcome)
		}
	}
	for id, entry := range store.runs.archived {
		if _, live := store.runs.items[id]; !live && graphIDs[entry.GraphID] && entry.Outcome != nil &&
			sameRepository(entry.Outcome.Repository, repository) {
			outcome := *entry.Outcome
			outcome.SettledAt = entry.CreatedAt
			outcomes = append(outcomes, outcome)
		}
	}
	return outcomes
}

// assignAutoUnits routes producers first, so each reviewer is chosen independent of the producers it judges. Hard
// eligibility, the policy's independence and the product's budgets exclude candidates before any ranking; without
// evidence (or with learned routing disabled) the choice falls back to the first eligible profile by name.
func assignAutoUnits(proposal *planProposal, profiles map[string]agentProfile, worker workerRecord, repository string,
	budget *routingBudget, evaluation agentEvaluation, policy engineeringPolicy) []string {
	var problems []string
	for _, kind := range []string{unitProduce, unitReview} {
		units := make(map[string]planUnit, len(proposal.Units))
		for _, unit := range proposal.Units {
			units[unit.Key] = unit
		}
		for index := range proposal.Units {
			unit := &proposal.Units[index]
			if unit.Kind != kind || !routedAutomatically(*unit) {
				continue
			}
			role, reviewed := roleProducer, []planUnit(nil)
			if kind == unitReview {
				role = roleReviewer
				if len(unit.DependsOn) == 1 {
					reviewed = proposal.reviewedProducers(units[unit.DependsOn[0]])
				}
			}
			candidates := routeAgents(profiles, worker, repository, role, unit.Capabilities, "", evaluation)
			if budget != nil {
				applyBudget(candidates, *budget)
			}
			chosen, found := chooseCandidate(candidates, reviewed, profiles, policy.Obligations)
			if !found {
				problems = append(problems, fmt.Sprintf("unit %q asks to be routed, but no agent profile is eligible as %s: %s",
					unit.Key, role, exclusionSummary(candidates)))
				continue
			}
			unit.AgentID, unit.AssignmentReason = chosen.AgentID, routingRationale(chosen, policy)
		}
	}
	return problems
}

// chooseCandidate returns the best eligible candidate independent of every reviewed producer; candidates are in
// routing order, ranked first, then the unranked eligible ones by name.
func chooseCandidate(candidates []routingCandidate, reviewed []planUnit, profiles map[string]agentProfile,
	obligations policyObligations) (routingCandidate, bool) {
	for _, candidate := range candidates {
		if !candidate.Eligible || slices.ContainsFunc(reviewed, func(producer planUnit) bool {
			return !obligations.independent(profiles[producer.AgentID], profiles[candidate.AgentID])
		}) {
			continue
		}
		return candidate, true
	}
	return routingCandidate{}, false
}

// routingRationale records why a routed unit got its profile, naming the exact provider version and model whose
// evidence was used, so the assignment can be audited against the evaluation it rests on.
func routingRationale(chosen routingCandidate, policy engineeringPolicy) string {
	subject := fmt.Sprintf("routed automatically to %s (%s %s, model %s)", chosen.Name, chosen.Provider,
		cmp.Or(chosen.ProviderVersion, "version unknown"), chosen.Model)
	switch {
	case policy.Obligations.DeterministicRouting:
		return fmt.Sprintf("%s: learned routing is disabled by engineering policy v%d, so the first eligible profile by name",
			subject, policy.Version)
	case chosen.Rank == 0:
		return subject + ": no eligible profile has enough evidence here, so the first eligible profile by name; " + chosen.Reason
	}
	return fmt.Sprintf("%s, rank %d: %s", subject, chosen.Rank, chosen.Reason)
}

func exclusionSummary(candidates []routingCandidate) string {
	var reasons []string
	for _, candidate := range candidates {
		reasons = append(reasons, candidate.Name+" "+candidate.Reason)
	}
	return cmp.Or(strings.Join(reasons, "; "), "there are no agent profiles")
}
