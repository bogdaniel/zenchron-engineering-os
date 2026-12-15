package main

import (
	"fmt"
	"slices"
	"strings"
)

// classificationExternalAssumption is Chronwarden's wire token (chronwarden/1 docs/protocol.md) for a finding whose
// correctness rests on external behavior the reviewer could not observe. It is the only classification a reviewer may
// claim until #1022 admits evidence receipts: it lowers a finding's authority, never raises it.
const classificationExternalAssumption = "external-assumption"

const (
	maxContractSource        = 300
	maxAssumptionConsequence = 500
)

// assumptionProblem validates a finding's classification. An external assumption has a severity, names the contract it
// relies on in one line, and states what breaks if that contract is false; an unclassified finding carries neither.
func (finding reviewFinding) assumptionProblem() error {
	if finding.Classification == "" {
		if finding.ContractSource != "" || finding.Consequence != "" {
			return fmt.Errorf("only an %s finding may carry a contract_source or a consequence", classificationExternalAssumption)
		}
		return nil
	}
	if finding.Classification != classificationExternalAssumption {
		return fmt.Errorf("a finding's classification may only be %q", classificationExternalAssumption)
	}
	if finding.Severity == "" || strings.TrimSpace(finding.ContractSource) == "" || len(finding.ContractSource) > maxContractSource ||
		strings.ContainsAny(finding.ContractSource, "\r\n") || strings.TrimSpace(finding.Consequence) == "" ||
		len(finding.Consequence) > maxAssumptionConsequence {
		return fmt.Errorf("an %s finding needs a severity, a one-line contract_source of at most %d bytes, and a consequence "+
			"of at most %d bytes", classificationExternalAssumption, maxContractSource, maxAssumptionConsequence)
	}
	return nil
}

// recordAssumption keeps an external assumption on the reviewed commit, addressed to nobody: no producer can make an
// external contract true, so it starts no remediation pass and never reads as addressed. Nothing marks it revalidated
// yet; that needs observed evidence (#1023, #1024).
func (graph *workGraph) recordAssumption(origin graphMessage, finding reviewFinding) {
	message := origin
	message.Type, message.Title, message.Body, message.File = messageFinding, finding.Title, finding.Detail, finding.File
	message.Line, message.Severity, message.Classification = finding.Line, finding.Severity, finding.Classification
	message.ContractSource, message.Consequence = strings.TrimSpace(finding.ContractSource), strings.TrimSpace(finding.Consequence)
	graph.add(message)
}

// recordedAssumption reports whether the run recorded an external assumption.
func (graph *workGraph) recordedAssumption(runID string) bool {
	return slices.ContainsFunc(graph.Messages, func(message graphMessage) bool {
		return message.RunID == runID && message.Classification == classificationExternalAssumption
	})
}

// countAssumptions counts the external assumptions among messages.
func countAssumptions(messages []graphMessage) int {
	count := 0
	for _, message := range messages {
		if message.Type == messageFinding && message.Classification == classificationExternalAssumption {
			count++
		}
	}
	return count
}
