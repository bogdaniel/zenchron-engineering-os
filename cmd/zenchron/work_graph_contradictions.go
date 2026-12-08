package main

import (
	"fmt"
	"regexp"
	"strings"
)

// conflictingFinding returns a finding the producer addressed in its latest pass that the new finding contradicts
// (#731): it came from another reviewer, the final review or the operator (never Zenchron's own admission findings),
// and either both point at the same line of the same file, or the new finding asks to undo work on the same file (or
// one of them names none). Independent findings that merely touch the same unit or file are ordinary remediation
// (#785). Sending a real contradiction straight back would spend the producer's attempts on a disagreement that only a
// person can settle.
// ponytail: location and revert wording, not meaning; ask a reviewer to classify the pair if this misjudges.
func (graph *workGraph) conflictingFinding(owner string, finding graphMessage) (graphMessage, bool) {
	unit := graph.unit(owner)
	if unit == nil || unit.Kind != unitProduce || unit.HandoffAt == 0 {
		return graphMessage{}, false
	}
	// The latest pass answered the findings between the producer's previous handoff and its latest one.
	start := 0
	for index := unit.HandoffAt - 2; index >= 0; index-- {
		if message := graph.Messages[index]; message.Type == messageHandoff && message.From == owner {
			start = index + 1
			break
		}
	}
	for index := unit.HandoffAt - 2; index >= start; index-- {
		earlier := graph.Messages[index]
		if earlier.Type != messageFinding || earlier.From == finding.From || earlier.From == zenchronSender ||
			len(earlier.To) != 1 || earlier.To[0] != owner {
			continue
		}
		sameLine := earlier.File != "" && earlier.File == finding.File && earlier.Line > 0 && earlier.Line == finding.Line
		sameFile := earlier.File == "" || finding.File == "" || earlier.File == finding.File
		if sameLine || (sameFile && asksToUndo(finding)) {
			return earlier, true
		}
	}
	return graphMessage{}, false
}

// undoWording is how a finding asks to take back earlier work.
var undoWording = regexp.MustCompile(`(?i)\b(revert|undo|roll ?back|back out|remove the (fix|change))\b`)

func asksToUndo(finding graphMessage) bool {
	return undoWording.MatchString(finding.Title + "\n" + finding.Body)
}

// escalateConflictingFindings asks a person to settle new findings that may contradict what the producer did for an
// earlier one. The request suspends only that producer and carries each held finding in full, so whichever option is
// chosen the producer (who sees the request) and the reviewers (who see the resolution) work from the same facts.
func (graph *workGraph) escalateConflictingFindings(owner string, earlier graphMessage, held []graphMessage) {
	var body strings.Builder
	fmt.Fprintf(&body, "Findings on %q may contradict what it did for an earlier finding.\nEarlier, from %q (addressed): %s\n",
		owner, earlier.From, truncateUTF8(findingSummary(earlier), 400))
	for _, finding := range held {
		fmt.Fprintf(&body, "Now, from %q on %s: %s\n", finding.From, shortCommit(finding.Commit), truncateUTF8(findingSummary(finding), 400))
	}
	body.WriteString("Decide which applies; the producer resumes with your decision, and its reviewers see it.")
	graph.add(graphMessage{Type: messageDecisionRequest, From: owner, To: []string{"operator"}, Commit: held[0].Commit,
		Title: "Conflicting findings", Body: truncateUTF8(body.String(), 2000), Notes: []string{
			"Keep the earlier instruction; the new finding does not apply",
			"Follow the new finding instead of the earlier one",
			"Both apply: address the new finding while keeping the earlier one",
		}})
}

// findingSummary is a finding's title, location, severity and detail on one line.
func findingSummary(message graphMessage) string {
	summary := message.Title
	if message.File != "" {
		summary += fmt.Sprintf(" (%s:%d)", message.File, message.Line)
	}
	if message.Severity != "" {
		summary += " [" + message.Severity + "]"
	}
	if message.Body != "" && message.Body != message.Title {
		summary += ": " + message.Body
	}
	return summary
}
