package main

import (
	"fmt"
	"slices"
	"strings"
)

// remediatedFindingFromAnother returns a finding from a different source that the producer already addressed in a
// later handoff (#731). A new finding after such a remediation may contradict it, as when a reviewer asks to undo what
// an operator asked for; sending it straight back would spend the producer's attempts on a disagreement that only a
// person can settle.
// ponytail: escalates any such sequence, not only true contradictions; classify with a review question if people
// are asked too often.
func (graph *workGraph) remediatedFindingFromAnother(owner, from string) (graphMessage, bool) {
	unit := graph.unit(owner)
	if unit == nil || unit.Kind != unitProduce {
		return graphMessage{}, false
	}
	for index := min(unit.HandoffAt, len(graph.Messages)) - 1; index >= 0; index-- {
		message := graph.Messages[index]
		if message.Type == messageFinding && slices.Contains(message.To, owner) && message.From != from {
			return message, true
		}
	}
	return graphMessage{}, false
}

// escalateConflictingFindings asks a person to settle findings that may contradict what the producer already did. The
// request suspends only that producer; the resolution reaches it and every reviewer of its work as a standing decision.
func (graph *workGraph) escalateConflictingFindings(owner string, pairs []graphMessage) {
	var body strings.Builder
	fmt.Fprintf(&body, "Findings on %q may contradict work it already did for an earlier finding. ", owner)
	for index := 0; index+1 < len(pairs); index += 2 {
		earlier, later := pairs[index], pairs[index+1]
		fmt.Fprintf(&body, "Earlier, from %q (addressed): %s. Now, from %q on %s: %s. ", earlier.From,
			truncateUTF8(cmpTitle(earlier), 200), later.From, shortCommit(later.Commit), truncateUTF8(cmpTitle(later), 200))
	}
	body.WriteString("Decide which applies; the producer resumes with your decision, and reviewers see it.")
	graph.add(graphMessage{Type: messageDecisionRequest, From: owner, To: []string{"operator"}, Commit: pairs[1].Commit,
		Title: "Conflicting findings", Body: truncateUTF8(body.String(), 2000), Notes: []string{
			"Keep the earlier instruction; the new finding does not apply",
			"Follow the new finding instead of the earlier one",
			"Both apply: address the new finding while keeping the earlier one",
		}})
}

func cmpTitle(message graphMessage) string {
	if message.Title != "" {
		return message.Title
	}
	return message.Body
}
