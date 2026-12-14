package main

import (
	"cmp"
	"slices"
)

// candidateRecords is what the escaped-defect records say about one delivering run's candidate.
type candidateRecords struct {
	defects  int
	attested bool
}

// standingDefectsLocked summarizes each run's records that were not withdrawn: standing defects, and whether a
// person or delegate attested the candidate free of defects.
func (store *agentRunStore) standingDefectsLocked() map[string]candidateRecords {
	withdrawn := map[string]bool{}
	for _, defect := range store.escapedDefects {
		withdrawn[defect.Withdraws] = true
	}
	summary := map[string]candidateRecords{}
	for _, defect := range store.escapedDefects {
		if defect.target() != "" || withdrawn[defect.ID] {
			continue
		}
		records := summary[defect.RunID]
		if defect.isDefect() {
			records.defects++
		} else {
			records.attested = true
		}
		summary[defect.RunID] = records
	}
	return summary
}

// evaluatedRun is a settled run's outcome with what attribution of escaped defects needs.
type evaluatedRun struct {
	id, graphID string
	outcome     runOutcome
}

// delivery is one merged candidate of one WorkGraph, or of one direct run.
type delivery struct{ scope, candidate string }

// attributeEscapedDefects credits each distinct delivered candidate once, with the standing defects and attestations
// of every run that delivered it, to the first run that delivered it and, in a WorkGraph, to its produce units and the
// reviewers that accepted, as their recorded unit evidence says. Pure, so the API and tests share it.
func attributeEscapedDefects(runs []evaluatedRun, records map[string]candidateRecords) []runOutcome {
	byGraph, deliveries := map[string][]int{}, map[delivery][]int{}
	var order []delivery
	for index, run := range runs {
		if run.graphID != "" {
			byGraph[run.graphID] = append(byGraph[run.graphID], index)
		}
		if run.outcome.MergedCandidate == "" {
			continue
		}
		key := delivery{cmp.Or(run.graphID, "run:"+run.id), run.outcome.MergedCandidate}
		if deliveries[key] == nil {
			order = append(order, key)
		}
		deliveries[key] = append(deliveries[key], index)
	}
	for _, key := range order {
		delivering := deliveries[key]
		slices.SortFunc(delivering, func(a, b int) int { return cmp.Compare(runs[a].id, runs[b].id) })
		var combined candidateRecords
		for _, index := range delivering {
			combined.defects += records[runs[index].id].defects
			combined.attested = combined.attested || records[runs[index].id].attested
		}
		credited := []int{delivering[0]}
		for _, member := range byGraph[runs[delivering[0]].graphID] {
			if review := runs[member].outcome.Review; !slices.Contains(delivering, member) && review != nil &&
				(review.Kind == unitProduce || review.Kind == unitReview && review.Verdict == "accept") {
				credited = append(credited, member)
			}
		}
		for _, index := range credited {
			outcome := &runs[index].outcome
			outcome.deliveredCandidates++
			outcome.escapedDefects += combined.defects
			if combined.attested && combined.defects == 0 {
				outcome.attestedClean++
			}
		}
	}
	outcomes := make([]runOutcome, len(runs))
	for index, run := range runs {
		outcomes[index] = run.outcome
	}
	return outcomes
}
