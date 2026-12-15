package main

import (
	"fmt"
	"slices"
)

// reusableReview returns the accepted review whose evidence covers an integrated-candidate review (#54, owner decision
// 2026-12-11): the integrated tree is byte-identical to the tree that review accepted, and the review had the same
// reviewer profile, persona, instructions, acceptance and capabilities. A final review with confirmed requirements
// has an extra mandate (work_graph_context.go) and is never reused, and so is one whose integrate unit names its own
// acceptance or has findings or decisions addressed to it, and so is one that recorded an external assumption nothing has
// revalidated (#1032). A unit that already ran a review never reuses one, so its own
// verdict on a tree is never overruled. Any difference means a fresh review.
func (store *workGraphStore) reusableReview(graph *workGraph, unit *workUnit, runs map[string]agentRun) (*workUnit, bool) {
	if unit.Kind != unitReview || len(unit.RunIDs) > 0 || graph.addressedFindingsOrDecisions(unit.Key) {
		return nil, false
	}
	target := graph.unit(unit.DependsOn[0])
	if target == nil || target.Kind != unitIntegrate || store.planRequirementContext(graph) != "" {
		return nil, false
	}
	integrated, exists := graph.current(target, runs)
	if !exists || integrated.CommitSHA != target.Candidate || integrated.CommitTreeSHA == "" {
		return nil, false
	}
	for index := range graph.Units {
		earlier := &graph.Units[index]
		if earlier == unit || earlier.Kind != unitReview || !sameReviewRequirements(earlier, unit) || !graph.settled(earlier, runs) {
			continue
		}
		reviewed := graph.unit(earlier.DependsOn[0])
		review, reviewExists := graph.current(earlier, runs)
		produced, producedExists := graph.current(reviewed, runs)
		if reviewed.Kind != unitProduce || len(target.Acceptance) > 0 && !slices.Equal(target.Acceptance, reviewed.Acceptance) ||
			!reviewExists || !producedExists || review.BaseCommit != reviewed.Candidate || graph.recordedAssumption(review.ID) ||
			produced.CommitSHA != reviewed.Candidate || produced.CommitTreeSHA != integrated.CommitTreeSHA {
			continue
		}
		return earlier, true
	}
	return nil, false
}

func sameReviewRequirements(left, right *workUnit) bool {
	return left.AgentID == right.AgentID && left.ProfileDigest == right.ProfileDigest && left.ProfileVersion == right.ProfileVersion &&
		left.PersonaID == right.PersonaID && left.PersonaVersion == right.PersonaVersion &&
		left.Instructions == right.Instructions && slices.Equal(left.Acceptance, right.Acceptance) &&
		slices.Equal(left.Capabilities, right.Capabilities)
}

// reuseReview records the earlier accepted review as this unit's verdict for the current integrated candidate.
func (graph *workGraph) reuseReview(unit, earlier *workUnit, runs map[string]agentRun) {
	target := graph.unit(unit.DependsOn[0])
	integrated, _ := graph.current(target, runs)
	review, _ := graph.current(earlier, runs)
	unit.Verdict, unit.ReusedReview, unit.ReusedTree = "accept", review.ID, integrated.CommitTreeSHA
	unit.Seen = graph.add(graphMessage{Type: messageStateUpdate, From: zenchronSender, To: []string{unit.Key},
		RunID: review.ID, Commit: integrated.CommitSHA, Body: fmt.Sprintf("Reused review %q (run %s) of %s: the integrated "+
			"candidate %s has the identical tree %s and the review had the same requirements; no new review was run.",
			earlier.Key, shortCommit(review.ID), shortCommit(review.BaseCommit), shortCommit(integrated.CommitSHA),
			shortCommit(integrated.CommitTreeSHA))})
}

// planRequirementContext returns the requirements the graph's plan froze. A plan it cannot find reads as having
// requirements, so reuse fails closed.
func (store *workGraphStore) planRequirementContext(graph *workGraph) string {
	if graph.PlanRevision < 1 || graph.PlanRevision > len(store.plans[graph.ObjectiveID]) {
		return "unknown plan"
	}
	plan := store.plans[graph.ObjectiveID][graph.PlanRevision-1]
	if plan.GraphID != graph.ID || plan.Hash != graph.PlanHash {
		return "unknown plan"
	}
	return plan.RequirementContext
}

// addressedFindingsOrDecisions reports whether a finding or decision is addressed to the unit: context the earlier review
// never saw.
func (graph *workGraph) addressedFindingsOrDecisions(key string) bool {
	return slices.ContainsFunc(graph.Messages, func(message graphMessage) bool {
		return (message.Type == messageFinding || message.Type == messageDecisionRequest ||
			message.Type == messageDecisionResolution) && slices.Contains(message.To, key)
	})
}
