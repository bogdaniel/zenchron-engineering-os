package main

import (
	"fmt"
	"slices"
)

// reviewPolicyPin is the engineering policy's independence a graph was approved under (#1021). Its reviews are judged
// against it when they are dispatched, so a policy saved later never reaches approved work (saveEngineeringPolicy).
type reviewPolicyPin struct {
	Version      int      `json:"version"`
	Digest       string   `json:"digest"`
	Independence []string `json:"independence"`
}

// reviewIndependence is a review run's independence provenance (#1021), recorded when the run is created: the
// dimensions required of it, those it satisfies against every author of the work it judges, and those authors' runs.
// The review's context is fresh by construction: a new run in its own worktree, built from durable graph state, whose
// provider adapter never resumes a session.
type reviewIndependence struct {
	PolicyVersion int      `json:"policy_version,omitempty"`
	PolicyDigest  string   `json:"policy_digest,omitempty"`
	Required      []string `json:"required"`
	Satisfied     []string `json:"satisfied"`
	AuthorRunIDs  []string `json:"author_run_ids"`
}

// ponytail: admission lineage is followed at most maxAdmissionLineage runs deep and a longer or cyclic chain fails
// closed; raise the bound if recoveries of recoveries ever nest deeper.
const maxAdmissionLineage = 16

// authorProfile is what independence compares of the run that wrote work.
func authorProfile(run agentRun) agentProfile {
	return agentProfile{ID: run.AgentID, Provider: run.Provider}
}

// admissionLineageLocked returns the run a produce unit admits (from_run) and every run that work was admitted from in
// turn, through the units of earlier graphs. A link that cannot be read is a problem: authorship is never guessed.
func (store *workGraphStore) admissionLineageLocked(runID string) ([]agentRun, string) {
	var lineage []agentRun
	seen := make(map[string]bool)
	for runID != "" {
		if len(lineage) == maxAdmissionLineage {
			return nil, fmt.Sprintf("the admission lineage is longer than %d runs", maxAdmissionLineage)
		}
		if seen[runID] {
			return nil, fmt.Sprintf("the admission lineage contains a cycle at run %s", shortCommit(runID))
		}
		seen[runID] = true
		run, exists := store.runs.get(runID)
		if !exists || run.AgentID == "" {
			return nil, fmt.Sprintf("admitted run %s or its agent profile cannot be read", shortCommit(runID))
		}
		lineage = append(lineage, run)
		if run.GraphID == "" {
			break
		}
		graph := store.findGraphLocked(run.GraphID)
		if graph == nil || graph.unit(run.UnitKey) == nil {
			return nil, fmt.Sprintf("the work graph of admitted run %s cannot be read", shortCommit(run.ID))
		}
		unit := graph.unit(run.UnitKey)
		for _, unitRunID := range unit.RunIDs {
			if seen[unitRunID] {
				continue
			}
			unitRun, exists := store.runs.get(unitRunID)
			if !exists || unitRun.AgentID == "" {
				return nil, fmt.Sprintf("run %s of admitted unit %q or its agent profile cannot be read", shortCommit(unitRunID), unit.Key)
			}
			lineage = append(lineage, unitRun)
			seen[unitRunID] = true
			if len(lineage) > maxAdmissionLineage {
				return nil, fmt.Sprintf("the admission lineage is longer than %d runs", maxAdmissionLineage)
			}
		}
		runID = unit.FromRun
	}
	return lineage, ""
}

// reviewAuthorsLocked returns every run whose work a review unit judges: each run of the produce unit it reviews, or
// of every producer for a review of the integrated candidate, plus their admission lineage.
func (store *workGraphStore) reviewAuthorsLocked(graph *workGraph, unit *workUnit, runs map[string]agentRun) ([]agentRun, string) {
	if unit == nil || unit.Kind != unitReview || len(unit.DependsOn) == 0 {
		return nil, "the review unit has no reviewed dependency"
	}
	producers := graph.producers()
	if target := graph.unit(unit.DependsOn[0]); target != nil && target.Kind == unitProduce {
		producers = []*workUnit{target}
	}
	var authors []agentRun
	for _, producer := range producers {
		for _, id := range producer.RunIDs {
			run, exists := runs[id]
			if !exists || run.AgentID == "" {
				return nil, fmt.Sprintf("run %s of unit %q or its agent profile cannot be read", shortCommit(id), producer.Key)
			}
			authors = append(authors, run)
		}
		lineage, problem := store.admissionLineageLocked(producer.FromRun)
		if problem != "" {
			return nil, fmt.Sprintf("unit %q: %s", producer.Key, problem)
		}
		authors = append(authors, lineage...)
	}
	if len(authors) == 0 {
		return nil, "the reviewed work has no authoring run"
	}
	return authors, ""
}

// judgeReviewIndependenceLocked decides at dispatch whether reviewer may judge a review unit's work: never a profile
// that authored any of it, and never one the graph's pinned policy dimensions forbid. It returns the provenance to
// record on the review run, or the reason the review is refused.
func (store *workGraphStore) judgeReviewIndependenceLocked(graph *workGraph, unit *workUnit, reviewer agentProfile,
	runs map[string]agentRun) (*reviewIndependence, string) {
	authors, problem := store.reviewAuthorsLocked(graph, unit, runs)
	if problem != "" {
		return nil, problem
	}
	record := &reviewIndependence{Required: []string{independenceProfile}, Satisfied: []string{}, AuthorRunIDs: []string{}}
	if pin := graph.ReviewPolicy; pin != nil {
		record.PolicyVersion, record.PolicyDigest = pin.Version, pin.Digest
		for _, dimension := range pin.Independence {
			if !slices.Contains(record.Required, dimension) {
				record.Required = append(record.Required, dimension)
			}
		}
	}
	for _, dimension := range independenceDimensions {
		shared := slices.IndexFunc(authors, func(author agentRun) bool { return !differs(dimension, authorProfile(author), reviewer) })
		if shared < 0 {
			record.Satisfied = append(record.Satisfied, dimension)
			continue
		}
		if slices.Contains(record.Required, dimension) {
			return nil, fmt.Sprintf("reviewer %q is not independent in %s of run %s (unit %q), which wrote work it would judge",
				reviewer.Name, dimension, shortCommit(authors[shared].ID), authors[shared].UnitKey)
		}
	}
	for _, author := range authors {
		if !slices.Contains(record.AuthorRunIDs, author.ID) {
			record.AuthorRunIDs = append(record.AuthorRunIDs, author.ID)
		}
	}
	return record, ""
}

// admittedAuthorProblemsLocked refuses a plan whose reviewer would judge admitted work (from_run) that its own profile,
// or a profile the current policy's dimensions forbid, wrote somewhere in the admission lineage. Plan validation sees
// only the producer's newly assigned profile; this sees who actually wrote the candidate.
func (store *workGraphStore) admittedAuthorProblemsLocked(proposal planProposal, profiles map[string]agentProfile,
	productID string) []string {
	policy, _ := store.agents.policyFor(productID)
	units := make(map[string]planUnit, len(proposal.Units))
	for _, unit := range proposal.Units {
		units[unit.Key] = unit
	}
	var problems []string
	for _, review := range proposal.Units {
		if review.Kind != unitReview || len(review.DependsOn) != 1 {
			continue
		}
		for _, producer := range proposal.reviewedProducers(units[review.DependsOn[0]]) {
			lineage, problem := store.admissionLineageLocked(producer.FromRun)
			if problem != "" {
				problems = append(problems, fmt.Sprintf("unit %q: %s", producer.Key, problem))
				continue
			}
			for _, author := range lineage {
				if !policy.Obligations.independent(authorProfile(author), profiles[review.AgentID]) {
					problems = append(problems, fmt.Sprintf("unit %q reviews %q, whose admitted work run %s wrote; every reviewer must be %s",
						review.Key, producer.Key, shortCommit(author.ID), policy.Obligations.describe()))
					break
				}
			}
		}
	}
	return problems
}
