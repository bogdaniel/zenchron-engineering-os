package main

import (
	"slices"
	"strings"
)

// acceptedCandidateNote starts the state update a review unit records when it accepts a candidate; evaluation reads
// it back to know when a reviewer's acceptance stood.
const acceptedCandidateNote = "Accepted candidate "

// unitEvidence is what a finished WorkGraph records about one unit's work beyond whether its runs succeeded (#820):
// whether independent review accepted it, what later stages found, and how many remediation passes it took. It is
// attached to the unit's current run only, so a unit counts once.
type unitEvidence struct {
	Kind string `json:"kind"`
	// Produce units that had reviewers. Accepted: the graph completed with every reviewer accepting the final
	// candidate. ReviewFindings come from independent reviewers; LaterFindings from integration, Zenchron's
	// verification or a person.
	Accepted            bool `json:"accepted,omitempty"`
	AcceptedFirstReview bool `json:"accepted_first_review,omitempty"`
	ReviewFindings      int  `json:"review_findings,omitempty"`
	LaterFindings       int  `json:"later_findings,omitempty"`
	RemediationPasses   int  `json:"remediation_passes,omitempty"`
	// Review units. EscapedFindings are findings another source reported on the reviewed work while this reviewer's
	// acceptance of it stood: defects the reviewer let through to a later stage.
	Verdict         string `json:"verdict,omitempty"`
	EscapedFindings int    `json:"escaped_findings,omitempty"`
}

// unitEvidence returns the evidence of the graph's produce and review units by the ID of each unit's current run.
// Produce units without reviewers and reviewers without a verdict carry none.
func (graph *workGraph) unitEvidence(runs map[string]agentRun) map[string]unitEvidence {
	evidence := map[string]unitEvidence{}
	for index := range graph.Units {
		unit := &graph.Units[index]
		if len(unit.RunIDs) == 0 {
			continue
		}
		current := unit.RunIDs[len(unit.RunIDs)-1]
		switch {
		case unit.Kind == unitProduce && len(graph.reviewersOf(unit.Key)) > 0:
			evidence[current] = graph.producerEvidence(unit, runs)
		case unit.Kind == unitReview && unit.Verdict != "":
			evidence[current] = unitEvidence{Kind: unitReview, Verdict: unit.Verdict, EscapedFindings: graph.escapedFindings(unit)}
		}
	}
	return evidence
}

func (graph *workGraph) producerEvidence(unit *workUnit, runs map[string]agentRun) unitEvidence {
	evidence := unitEvidence{Kind: unitProduce,
		RemediationPasses: remediationPasses(unit.Key, unitAttemptLog(*unit, runs), graph.Messages)}
	for _, message := range graph.Messages {
		if message.Type != messageFinding || !slices.Contains(message.To, unit.Key) {
			continue
		}
		if from := graph.unit(message.From); from != nil && from.Kind == unitReview {
			evidence.ReviewFindings++
			continue
		}
		evidence.LaterFindings++
	}
	evidence.Accepted = graph.Status == graphCompleted && !slices.ContainsFunc(graph.reviewersOf(unit.Key),
		func(reviewer *workUnit) bool { return reviewer.Verdict != "accept" || reviewer.Seen < unit.HandoffAt })
	evidence.AcceptedFirstReview = evidence.Accepted && evidence.ReviewFindings == 0
	return evidence
}

// escapedFindings counts findings on the reviewed work that a later stage reported while the reviewer's acceptance
// stood; a peer reviewer of the same target judges the same candidate and is not a later stage. A new handoff of the reviewed work, or the reviewer's own block, ends the acceptance. A reviewer of
// the integrated candidate covers every produce unit, since findings on it go to them.
func (graph *workGraph) escapedFindings(reviewer *workUnit) int {
	covered := []string{reviewer.DependsOn[0]}
	if target := graph.unit(reviewer.DependsOn[0]); target != nil && target.Kind == unitIntegrate {
		for _, producer := range graph.producers() {
			covered = append(covered, producer.Key)
		}
	}
	accepted, escaped := false, 0
	for _, message := range graph.Messages {
		peer := graph.unit(message.From)
		switch {
		case peer != nil && peer.Kind == unitReview && peer.DependsOn[0] == reviewer.DependsOn[0] && peer.Key != reviewer.Key:
			continue
		case message.From == reviewer.Key && message.Type == messageStateUpdate &&
			strings.HasPrefix(message.Body, acceptedCandidateNote):
			accepted = true
		case message.From == reviewer.Key && message.Type == messageFinding,
			message.Type == messageHandoff && slices.Contains(covered, message.From):
			accepted = false
		case accepted && message.Type == messageFinding &&
			slices.ContainsFunc(message.To, func(key string) bool { return slices.Contains(covered, key) }):
			escaped++
		}
	}
	return escaped
}
