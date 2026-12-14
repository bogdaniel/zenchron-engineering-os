package main

import (
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// recoveryUnit says whether a recovery plan reuses a unit's accepted candidate or runs the unit again, and why.
type recoveryUnit struct {
	Key     string `json:"key"`
	Kind    string `json:"kind"`
	Reuse   bool   `json:"reuse"`
	FromRun string `json:"from_run,omitempty"`
	Reason  string `json:"reason"`
}

// recoveryProposal is a plan revision for a failed or cancelled graph that admits every accepted producer candidate
// through from_run (#723) instead of rebuilding it. It is only a proposal: it is sent through the normal propose path
// and needs the normal approval.
type recoveryProposal struct {
	GraphID   string         `json:"graph_id"`
	ProjectID string         `json:"project_id"`
	Plan      planProposal   `json:"plan"`
	Units     []recoveryUnit `json:"units"`
}

// recoveryPlan answers GET /api/v1/work-graphs/{id}/recovery-plan. It reads only, so a caller who may read the graph
// may ask; proposing and approving the result keeps their own checks.
func (store *workGraphStore) recoveryPlan(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	store.mu.Lock()
	graph, _, err := store.graphLocked(strings.ToLower(r.PathValue("id")))
	if err != nil {
		store.mu.Unlock()
		writeGraphReadError(w, err)
		return
	}
	if graph == nil || !store.mayRead(access, graph) {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if graph.Status != graphFailed && graph.Status != graphCancelled {
		store.mu.Unlock()
		http.Error(w, "only a failed or cancelled work graph can be recovered", http.StatusConflict)
		return
	}
	if successor := store.successorLocked(graph.ID); successor != "" {
		store.mu.Unlock()
		http.Error(w, "work graph "+graph.ID+" was already recovered by "+successor+"; recover that graph instead", http.StatusConflict)
		return
	}
	plan, found, err := store.planLocked(graph.ObjectiveID, graph.PlanRevision)
	if err != nil || !found || plan.GraphID != graph.ID {
		store.mu.Unlock()
		log.Printf("recovery plan of graph %s: approved plan revision %d of objective %s unreadable (found %t, plan graph %q): %v",
			graph.ID, graph.PlanRevision, graph.ObjectiveID, found, plan.GraphID, err)
		http.Error(w, "the approved plan of this work graph could not be read", http.StatusInternalServerError)
		return
	}
	proposal := recoveryProposal{GraphID: graph.ID, ProjectID: graph.ProjectID, Plan: plan.planProposal}
	proposal.Plan.RecoversGraphID = graph.ID
	proposal.Plan.Units = slices.Clone(plan.Units)
	reused := store.reusableCandidates(access, graph)
	unavailable := store.providerUnavailableUnitsLocked(graph)
	store.mu.Unlock()
	// A requirement revision that changed after approval makes every candidate of the plan stale (#632, #799).
	if stale := store.staleRequirementOf(plan); stale != "" {
		reused = map[string]recoveryUnit{}
		for _, unit := range plan.Units {
			if unit.Kind == unitProduce {
				reused[unit.Key] = recoveryUnit{Reason: staleCandidateProblem(stale)}
			}
		}
	}
	for index := range proposal.Plan.Units {
		unit := &proposal.Plan.Units[index]
		decision := recoveryUnit{Key: unit.Key, Kind: unit.Kind, Reason: "reviews the recovered candidates again"}
		switch unit.Kind {
		case unitIntegrate:
			decision.Reason = "combines the recovered candidates again"
		case unitProduce:
			decision.Reuse, decision.FromRun, decision.Reason = reused[unit.Key].Reuse, reused[unit.Key].FromRun, reused[unit.Key].Reason
		}
		// #73: a unit Zenchron routed whose provider stayed unavailable is routed again among the ready providers when
		// the recovery is proposed: same eligibility, independence and approval as any routing. A pinned unit keeps its
		// profile; a person changes it.
		// The old profile's pins go too, or the routed profile would be refused as a changed assignment. A unit whose
		// persona a person chose is not routed again: routing does not keep personas.
		if !decision.Reuse && unavailable[unit.Key] && unit.AssignmentReason != "" && unit.PersonaID == "" {
			unit.AgentID, unit.AssignmentReason, unit.ProfileVersion, unit.ProfileDigest, unit.PersonaVersion =
				autoAgentID, "", 0, "", 0
			decision.Reason += "; its provider was unavailable, so it is routed again among ready providers"
		}
		// A unit admitted by an earlier recovery keeps no from_run unless its candidate is reused again now.
		unit.FromRun = ""
		if decision.Reuse {
			unit.FromRun = decision.FromRun
		}
		proposal.Units = append(proposal.Units, decision)
	}
	writeJSON(w, http.StatusOK, proposal)
}

// reusableCandidates decides for every producer whether its candidate can be admitted into a recovery plan. The
// caller holds store.mu; only the run store is read under it.
func (store *workGraphStore) reusableCandidates(access requestAccess, graph *workGraph) map[string]recoveryUnit {
	decisions := map[string]recoveryUnit{}
	var decide func(unit *workUnit) recoveryUnit
	decide = func(unit *workUnit) recoveryUnit {
		if decision, done := decisions[unit.Key]; done {
			return decision
		}
		decision := store.reusableCandidate(access, graph, unit)
		for _, dependency := range graph.upstreamProducers(unit) {
			if decision.Reuse && !decide(dependency).Reuse {
				decision = recoveryUnit{Reason: "builds on " + dependency.Key + ", which runs again"}
			}
		}
		decisions[unit.Key] = decision
		return decision
	}
	for _, producer := range graph.producers() {
		decide(producer)
	}
	return decisions
}

// reusableCandidate decides for one producer, ignoring what it builds on.
func (store *workGraphStore) reusableCandidate(access requestAccess, graph *workGraph, unit *workUnit) recoveryUnit {
	if unit.Failure != "" || unit.Restart {
		return recoveryUnit{Reason: "failed or was asked to run again"}
	}
	if len(unit.RunIDs) == 0 || unit.Candidate == "" {
		return recoveryUnit{Reason: "has no handed-off candidate"}
	}
	runID := unit.RunIDs[len(unit.RunIDs)-1]
	run, problem := store.runs.admittedSource(access, runID, graph.Repository)
	switch {
	case problem != "":
		return recoveryUnit{Reason: problem}
	case run.CommitSHA != unit.Candidate:
		return recoveryUnit{Reason: "its run moved past the handed-off candidate"}
	case graph.rejectsBase(run):
		return recoveryUnit{Reason: "its candidate started from a base other than the graph's"}
	case graph.pending(unit):
		return recoveryUnit{Reason: "has unanswered findings"}
	}
	if _, undecided := graph.openDecision(unit.Key); undecided {
		return recoveryUnit{Reason: "waits for a decision"}
	}
	reviewers := graph.reviewersOf(unit.Key)
	if len(reviewers) == 0 {
		return recoveryUnit{Reason: "no review judged its candidate"}
	}
	for _, reviewer := range reviewers {
		if reviewer.Verdict != "accept" || reviewer.Seen < unit.HandoffAt {
			return recoveryUnit{Reason: reviewer.Key + " has not accepted its latest candidate"}
		}
	}
	return recoveryUnit{Reuse: true, FromRun: runID, Reason: "its candidate was accepted by review"}
}

// upstreamProducers returns the producers a unit builds on, directly or through the review of one.
func (graph *workGraph) upstreamProducers(unit *workUnit) []*workUnit {
	var producers []*workUnit
	for _, key := range unit.DependsOn {
		dependency := graph.unit(key)
		if dependency.Kind == unitReview {
			dependency = graph.unit(dependency.DependsOn[0])
		}
		if dependency.Kind == unitProduce {
			producers = append(producers, dependency)
		}
	}
	return producers
}

// providerUnavailableUnitsLocked names the units whose current run ended because its provider was unavailable after
// the interruption budget (#73). The caller holds store.mu; only the run store is read under it.
func (store *workGraphStore) providerUnavailableUnitsLocked(graph *workGraph) map[string]bool {
	units := map[string]bool{}
	for index := range graph.Units {
		unit := &graph.Units[index]
		if len(unit.RunIDs) == 0 {
			continue
		}
		if run, exists := store.runs.get(unit.RunIDs[len(unit.RunIDs)-1]); exists &&
			run.TerminationReason == workerapi.TerminationProviderUnavailable {
			units[unit.Key] = true
		}
	}
	return units
}
