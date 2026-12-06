package main

import (
	"slices"
	"strings"
)

// Evidence kinds (#707), weakest first: what a provider says about its own work, Zenchron's own verification of the
// commit, an independent reviewer's verdict on it, and a recorded browser check of it.
const (
	evidenceProviderReported  = "provider_reported"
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
}

// criteriaEvidence states, for every acceptance criterion of every unit, which evidence of which kind exists for the
// unit's current commit (#705, #707). A criterion that names a browser check is evidenced only by a recorded browser
// check of that commit; until one exists it stays outstanding, whatever else was reported.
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
		if started && commit != "" && run.CommitSHA == commit && run.Verification != "" {
			common = append(common, reportEvidence{Kind: evidenceZenchronVerified, Result: run.Verification, Source: "run " + run.ID})
		}
		common = append(common, reviewsOf(graph, unit, commit, runs)...)
		if unit.Kind == unitReview && started && unit.Verdict != "" {
			// A review unit's own criteria are judged by its verdict on the commit it examined.
			common = append(common, reportEvidence{Kind: evidenceIndependentReview, Result: unit.Verdict, Source: "run " + run.ID,
				By: unit.AgentName})
		}
		for _, criterion := range unit.Acceptance {
			entry := reportCriterion{Unit: unit.Key, Criterion: criterion, Commit: commit, Owner: cmpOr(unit.AgentName, "Zenchron integrator"),
				Evidence: slices.Clone(common)}
			browser := strings.Contains(strings.ToLower(criterion), "browser")
			if browser {
				entry.Owner = "operator or delivery delegate (POST /api/v1/agent-runs/{id}/evidence)"
				entry.Evidence = nil
				for _, item := range run.Evidence {
					if item.Kind == evidenceBrowser && item.CommitSHA == commit && commit != "" {
						entry.Evidence = append(entry.Evidence, reportEvidence{Kind: evidenceBrowser, Result: item.Result,
							Source: item.Summary, By: item.By})
					}
				}
			}
			entry.Status = criterionStatus(entry.Evidence, browser)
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
			evidence = append(evidence, reportEvidence{Kind: evidenceIndependentReview, Result: reviewer.Verdict,
				Source: "review " + reviewer.Key + " (run " + run.ID + ")", By: reviewer.AgentName})
		}
	}
	return evidence
}

func criterionStatus(evidence []reportEvidence, browser bool) string {
	if slices.ContainsFunc(evidence, func(item reportEvidence) bool {
		return item.Result == "failed" || item.Result == "block"
	}) {
		return criterionFailed
	}
	independent := slices.ContainsFunc(evidence, func(item reportEvidence) bool {
		return item.Kind != evidenceProviderReported && (item.Result == "passed" || item.Result == "accept")
	})
	switch {
	case independent && (!browser || slices.ContainsFunc(evidence, func(item reportEvidence) bool { return item.Kind == evidenceBrowser })):
		return criterionEvidenced
	case len(evidence) > 0 && !browser:
		return criterionClaimed
	}
	return criterionOutstanding
}

func cmpOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
