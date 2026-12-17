package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// receiptValidator asks Chronwarden whether one admitted execution receipt is well formed and bound to the request it
// names (#1023). It is the seam to the external binary (gate clause b): nil validates nothing, so no receipt clears anything.
type receiptValidator func(ctx context.Context, request chronwarden.ReceiptRequest) (chronwarden.ReceiptResult, error)

// receiptOutcomes maps the host's stored outcomes onto the protocol's vocabulary. A not_tested receipt executed nothing,
// which is what the protocol's error outcome names, and Chronwarden answers it not-tested.
var receiptOutcomes = map[string]string{"passed": "passed", "failed": "failed", "not_tested": "error"}

// executionBinding is one protected check a finding lineage is bound to: the host's expectation for it, and the receipt
// the host admitted for that expectation (#1023). Admitted is nil until the host admits one.
type executionBinding struct {
	Lineage, Check, ReceiptID, OracleDigest string
	Subject                                 verificationSubject
	Admitted                                *admittedExecutionReceipt
}

// executionBindings snapshots every expectation the host has frozen or dispatched. A caller holding the graph lock takes
// the run lock here, which keeps the graphs-then-runs order.
// ponytail: a linear scan of the expectations per decision; index by lineage if decisions get slow.
func (store *agentRunStore) executionBindings() []executionBinding {
	store.mu.Lock()
	defer store.mu.Unlock()
	var bindings []executionBinding
	for id, expectation := range store.frozenExecutionExpectations {
		binding := executionBinding{Lineage: expectation.FindingLineage, Check: expectation.CheckID, ReceiptID: id,
			OracleDigest: expectation.OracleDigest, Subject: expectation.Subject}
		if receipt, admitted := store.independentExecutionReceipts[id]; admitted && receipt.OracleDigest == expectation.OracleDigest &&
			receipt.FindingLineage == expectation.FindingLineage && receipt.CheckID == expectation.CheckID &&
			receipt.Subject == expectation.Subject {
			binding.Admitted = &receipt
		}
		bindings = append(bindings, binding)
	}
	for id, pending := range store.pendingExecutionExpectations {
		if _, frozen := store.frozenExecutionExpectations[id]; frozen {
			continue
		}
		bindings = append(bindings, executionBinding{Lineage: pending.FindingLineage, Check: pending.CheckID, ReceiptID: id,
			OracleDigest: pending.OracleDigest, Subject: pending.Subject})
	}
	return bindings
}

// bindingsFor lists the bindings of one lineage and check, sorted by receipt id so the output is deterministic.
func bindingsFor(bindings []executionBinding, lineage, check string) []executionBinding {
	var matched []executionBinding
	for _, binding := range bindings {
		if binding.Lineage == lineage && binding.Check == check {
			matched = append(matched, binding)
		}
	}
	slices.SortFunc(matched, func(a, b executionBinding) int { return cmp.Compare(a.ReceiptID, b.ReceiptID) })
	return matched
}

// bindCarriedChecks binds each carried lineage that this candidate does not re-raise to every protected check the host
// holds for it (#1023). A carried record that names no check binds nothing, so its lineage could never clear. A bound
// lineage clears only when every one of its checks is disproven on this candidate, so each check gets one naming record
// and one claim. The record's receipt token is the binding's own receipt id: the protocol's binding shape is a
// not-tested execution record, and its classification is never trusted.
func bindCarriedChecks(review *chronwarden.Review, candidate string, bindings []executionBinding) {
	for _, lineage := range carriedLineagesOnly(*review) {
		checks := checksOf(bindings, lineage)
		if len(checks) == 0 {
			continue
		}
		severity := carriedSeverity(*review, lineage)
		review.Carried = slices.DeleteFunc(review.Carried, func(finding chronwarden.Finding) bool { return finding.ID == lineage })
		for _, check := range checks {
			receipt := bindingsFor(bindings, lineage, check)[0].ReceiptID
			review.Carried = append(review.Carried, chronwarden.Finding{ID: lineage, Role: obligationRole, Severity: severity,
				Classification: "not-tested", EvidenceKind: "execution", Receipt: receipt, Check: check, Origin: "host-gate"})
			review.Claims = append(review.Claims, chronwarden.Claim{ID: lineage, Commit: candidate, Check: check})
		}
	}
}

// carriedLineagesOnly lists the carried lineages this review does not also raise on the candidate, sorted and unique.
// A lineage re-raised here is a new finding of this candidate, and it never clears through receipts.
func carriedLineagesOnly(review chronwarden.Review) []string {
	var lineages []string
	for _, finding := range review.Carried {
		if !slices.ContainsFunc(review.Findings, func(raised chronwarden.Finding) bool { return raised.ID == finding.ID }) {
			lineages = append(lineages, finding.ID)
		}
	}
	slices.Sort(lineages)
	return slices.Compact(lineages)
}

func checksOf(bindings []executionBinding, lineage string) []string {
	var checks []string
	for _, binding := range bindings {
		if binding.Lineage == lineage {
			checks = append(checks, binding.Check)
		}
	}
	slices.Sort(checks)
	return slices.Compact(checks)
}

func carriedSeverity(review chronwarden.Review, lineage string) string {
	for _, finding := range review.Carried {
		if finding.ID == lineage {
			return finding.Severity
		}
	}
	return "high"
}

// applyReceiptEvidence validates the admitted receipts for this candidate and adds the answers the review may use (#1023).
// A bound check counts only when exactly one admitted receipt names this candidate, lineage, check and frozen oracle, and
// the validator accepts it: a disproof becomes a host-gate finding with a passed execution, a confirmed defect a failed one,
// and anything else adds nothing, so the lineage stays open. It runs with no store lock held.
func applyReceiptEvidence(ctx context.Context, validate receiptValidator, review chronwarden.Review,
	bindings []executionBinding) (chronwarden.Review, error) {
	if validate == nil {
		return review, nil
	}
	candidate := review.Subject.Head
	for _, claim := range slices.Clone(review.Claims) {
		if claim.Check == "" || claim.Commit != candidate {
			continue
		}
		binding, found := candidateBinding(bindings, review.Subject, claim)
		if !found {
			continue
		}
		request, mapped := receiptRequestFor(review.Subject, binding)
		if !mapped {
			continue
		}
		result, err := validate(ctx, request)
		if err != nil {
			return review, fmt.Errorf("validate the execution receipt %s: %w", binding.Admitted.ReceiptID, err)
		}
		review = addReceiptEvidence(review, binding, candidate, result)
	}
	return review, nil
}

// candidateBinding returns the one admitted receipt for claim's lineage and check on the review's subject. Zero or several
// receipts are no evidence at all, so an ambiguous binding fails closed.
func candidateBinding(bindings []executionBinding, subject chronwarden.Subject, claim chronwarden.Claim) (executionBinding, bool) {
	var matched []executionBinding
	for _, binding := range bindings {
		if binding.Admitted != nil && binding.Lineage == claim.ID && binding.Check == claim.Check &&
			binding.Admitted.Subject == candidateSubjectOf(subject, claim.Commit) {
			matched = append(matched, binding)
		}
	}
	if len(matched) != 1 {
		return executionBinding{}, false
	}
	return matched[0], true
}

// candidateSubjectOf is the repository subject tuple of a review on candidate.
func candidateSubjectOf(subject chronwarden.Subject, candidate string) verificationSubject {
	return verificationSubject{Repository: subject.Repository, Target: subject.Target, Head: candidate, Base: subject.Base,
		MergeBase: subject.MergeBase, Tree: subject.Tree}
}

// receiptRequestFor maps one admitted receipt onto the validator's request. Only protected-worker executions map: the
// protocol's protected-runner class is the host's protected_worker class, and any other class clears nothing.
func receiptRequestFor(subject chronwarden.Subject, binding executionBinding) (chronwarden.ReceiptRequest, bool) {
	receipt := *binding.Admitted
	outcome, known := receiptOutcomes[receipt.Outcome]
	if receipt.ExecutorClass != executorClassProtectedWorker || !known || receipt.OracleDigest != binding.OracleDigest {
		return chronwarden.ReceiptRequest{}, false
	}
	return chronwarden.ReceiptRequest{Subject: subject, Finding: binding.Lineage, Check: binding.Check,
		FrozenOracleSHA256: binding.OracleDigest, Receipt: chronwarden.ExecutionReceipt{ID: receipt.ReceiptID,
			Repository: receipt.Subject.Repository, Target: receipt.Subject.Target, Head: receipt.Subject.Head,
			Base: receipt.Subject.Base, MergeBase: receipt.Subject.MergeBase, Tree: receipt.Subject.Tree,
			Finding: receipt.FindingLineage, Check: receipt.CheckID, OracleSHA256: receipt.OracleDigest,
			OutputSHA256: receipt.OutputDigest, Executor: receipt.ExecutorID, ExecutorClass: "protected-runner", Outcome: outcome,
			Discovered: uint32(receipt.Discovered), Executed: uint32(receipt.Executed), Skipped: uint32(receipt.Skipped)}}, true
}

// addReceiptEvidence adds what one validated answer may contribute. Only an accepted answer counts.
func addReceiptEvidence(review chronwarden.Review, binding executionBinding, candidate string,
	result chronwarden.ReceiptResult) chronwarden.Review {
	if result.Status != "accepted" {
		return review
	}
	receipt := binding.Admitted.ReceiptID
	switch result.Result {
	case "disproven":
		review.Findings = append(review.Findings, chronwarden.Finding{ID: binding.Lineage, Role: obligationRole,
			Severity: carriedSeverity(review, binding.Lineage), Classification: "disproven", EvidenceKind: "execution",
			Receipt: receipt, Check: binding.Check, Origin: "host-gate"})
		review.Executions = append(review.Executions, chronwarden.ExecutionEvidence{ID: binding.Lineage, Commit: candidate,
			Result: "passed", Receipt: receipt, Check: binding.Check})
	case "confirmed":
		review.Executions = append(review.Executions, chronwarden.ExecutionEvidence{ID: binding.Lineage, Commit: candidate,
			Result: "failed", Receipt: receipt, Check: binding.Check})
	}
	return review
}
