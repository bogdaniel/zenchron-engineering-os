package main

import (
	"cmp"
	"slices"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Evidence kinds (#707), weakest first: what a provider says about its own work, a verdict on the commit by the
// profile of a run that produced it (#907, never independent), Zenchron's own verification of the commit, an
// independent reviewer's verdict on it, and a recorded browser check of it.
const (
	evidenceProviderReported  = "provider_reported"
	evidenceSameProfileReview = "same_profile_review"
	evidenceZenchronVerified  = "zenchron_verified"
	evidenceIndependentReview = "independent_review"
	evidenceBrowser           = "browser"
)

// Criterion states: evidenced by at least one independent kind, claimed only by the provider, outstanding without
// any record, or failed by a record.
const (
	criterionEvidenced   = "evidenced"
	criterionClaimed     = "claimed"
	criterionOutstanding = "outstanding"
	criterionFailed      = "failed"
)

type reportCriterion struct {
	Unit      string           `json:"unit"`
	Criterion string           `json:"criterion"`
	Commit    string           `json:"commit,omitempty"`
	Status    string           `json:"status"`
	Owner     string           `json:"owner"`
	Evidence  []reportEvidence `json:"evidence"`
}

type reportEvidence struct {
	Kind   string `json:"kind"`
	Result string `json:"result"`
	Source string `json:"source"`
	By     string `json:"by,omitempty"`
	// EvidenceClass is what the item establishes about the criterion (#1022), derived by criterionEvidenceClass.
	EvidenceClass string `json:"evidence_class"`
}

// criteriaEvidence states, for every acceptance criterion of every unit, which evidence of which kind exists for the
// unit's current commit (#705, #707). An integrate criterion that names a browser check is evidenced only by a
// recorded browser check of the integrated candidate, the one the merge gate requires; until one exists it stays
// outstanding. A failed check of that commit keeps it failed, as the merge gate refuses any candidate with failed
// evidence.
func criteriaEvidence(graph workGraph, runs map[string]agentRun) []reportCriterion {
	var criteria []reportCriterion
	for _, unit := range graph.Units {
		run, started := graph.current(&unit, runs)
		commit := unit.Candidate
		if unit.Kind == unitReview && started {
			commit = run.BaseCommit
		}
		var common []reportEvidence
		if started && unit.HandoffAt > 0 && unit.Kind == unitProduce {
			common = append(common, reportEvidence{Kind: evidenceProviderReported, Result: "reported", Source: "handoff of run " + run.ID})
		}
		if started && commit != "" && run.CommitSHA == commit && (run.Verification == "passed" || run.Verification == "failed") {
			common = append(common, reportEvidence{Kind: evidenceZenchronVerified, Result: run.Verification, Source: "run " + run.ID})
		}
		common = append(common, reviewsOf(graph, unit, commit, runs)...)
		if unit.Kind == unitReview && started && unit.Verdict != "" {
			// A review unit's own criteria are judged by its verdict on the commit it examined.
			common = append(common, reportEvidence{Kind: evidenceIndependentReview, Result: unit.Verdict, Source: "run " + run.ID,
				By: unit.AgentName})
		}
		for _, criterion := range unit.Acceptance {
			entry := reportCriterion{Unit: unit.Key, Criterion: criterion, Commit: commit,
				Owner: cmp.Or(unit.AgentName, "Zenchron integrator"), Evidence: slices.Clone(common)}
			browser := unit.Kind == unitIntegrate && namesBrowserCheck(criterion)
			if browser {
				entry.Owner = "operator or delivery delegate (POST /api/v1/agent-runs/{id}/evidence)"
				entry.Evidence = browserEvidence(unit, commit, runs)
			}
			entry.Status = criterionStatus(entry.Evidence, browser)
			for index := range entry.Evidence {
				entry.Evidence[index].EvidenceClass = criterionEvidenceClass(entry.Evidence[index])
			}
			criteria = append(criteria, entry)
		}
	}
	return criteria
}

// reviewsOf returns the verdicts of review units that judged this unit's exact commit.
func reviewsOf(graph workGraph, unit workUnit, commit string, runs map[string]agentRun) []reportEvidence {
	if unit.Kind == unitReview || commit == "" {
		return nil
	}
	var evidence []reportEvidence
	for _, reviewer := range graph.Units {
		if reviewer.Kind != unitReview || !slices.Contains(reviewer.DependsOn, unit.Key) || reviewer.Verdict == "" {
			continue
		}
		if run, started := graph.current(&reviewer, runs); started && run.BaseCommit == commit {
			kind := evidenceIndependentReview
			// #1022, #907: a producer's review stays non-independent after recovery, and a review of the integrated
			// candidate is compared with every producer that contributed to it.
			if sameProfileReview(graph, unit, commit, run, runs) {
				kind = evidenceSameProfileReview
			}
			evidence = append(evidence, reportEvidence{Kind: kind, Result: reviewer.Verdict,
				Source: "review " + reviewer.Key + " (run " + run.ID + ")", By: reviewer.AgentName})
		}
	}
	return evidence
}

func sameProfileReview(graph workGraph, unit workUnit, commit string, reviewer agentRun, runs map[string]agentRun) bool {
	producers := []*workUnit{}
	if unit.Kind == unitProduce {
		producers = append(producers, &unit)
	} else if unit.Kind == unitIntegrate {
		producers = graph.upstreamProducers(&unit)
	}
	if len(producers) == 0 {
		return true
	}
	for _, producer := range producers {
		producerRuns := append(slices.Clone(producer.RunIDs), producer.FromRun)
		matched := false
		for _, id := range producerRuns {
			if id == "" {
				continue
			}
			producerRun, exists := runs[id]
			if !exists || producerRun.CommitSHA == "" {
				continue
			}
			if unit.Kind == unitIntegrate && !slices.ContainsFunc(unit.Inputs, func(input workerapi.MergeInput) bool {
				return input.Commit == producerRun.CommitSHA && input.Branch == producerRun.Branch
			}) {
				continue
			}
			if unit.Kind == unitProduce && producerRun.CommitSHA != commit {
				continue
			}
			matched = true
			if sameProfile(producerRun, reviewer) {
				return true
			}
		}
		if !matched {
			return true
		}
	}
	return false
}

func criterionStatus(evidence []reportEvidence, browser bool) string {
	if slices.ContainsFunc(evidence, func(item reportEvidence) bool {
		return item.Result == "failed" || item.Result == "block"
	}) {
		return criterionFailed
	}
	independent := slices.ContainsFunc(evidence, func(item reportEvidence) bool {
		return item.Kind != evidenceProviderReported && item.Kind != evidenceSameProfileReview &&
			(item.Result == "passed" || item.Result == "accept")
	})
	switch {
	case independent && (!browser || slices.ContainsFunc(evidence, func(item reportEvidence) bool { return item.Kind == evidenceBrowser })):
		return criterionEvidenced
	case len(evidence) > 0 && !browser:
		return criterionClaimed
	}
	return criterionOutstanding
}

// browserEvidence returns the browser checks recorded for commit on any run of the unit.
func browserEvidence(unit workUnit, commit string, runs map[string]agentRun) []reportEvidence {
	var evidence []reportEvidence
	for _, runID := range unit.RunIDs {
		records := runs[runID].Evidence
		superseded := supersededRecords(records)
		for index, item := range records {
			if item.Kind != evidenceBrowser || item.CommitSHA != commit || commit == "" {
				continue
			}
			// Superseded records and withdrawals stay visible but no longer decide the status (#733).
			result := item.Result
			if superseded[index] {
				result += " (superseded)"
			}
			source := item.Summary
			if item.Reason != "" {
				source = "correction: " + item.Reason + " · " + item.Summary
			}
			evidence = append(evidence, reportEvidence{Kind: evidenceBrowser, Result: result, Source: source, By: item.By})
		}
	}
	return evidence
}

// sameProfile reports whether two runs ran under the same agent profile.
func sameProfile(first, second agentRun) bool {
	if first.AgentID != "" && first.AgentID == second.AgentID {
		return true
	}
	if first.Profile != nil && second.Profile != nil && first.Profile.ID != "" && first.Profile.ID == second.Profile.ID {
		return true
	}
	if first.AgentID == "" && (first.Profile == nil || first.Profile.ID == "") ||
		second.AgentID == "" && (second.Profile == nil || second.Profile.ID == "") {
		return true
	}
	return false
}
