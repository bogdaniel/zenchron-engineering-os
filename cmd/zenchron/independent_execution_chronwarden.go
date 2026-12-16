package main

import (
	"context"
	"errors"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// chronwardenProtectedRunner is Chronwarden's name for the one executor class it treats as eligible. The mapping from
// the host's class is deliberate and closed: no other host class is ever sent as protected.
const chronwardenProtectedRunner = "protected-runner"

var errReceiptNotEvaluable = errors.New("admitted execution receipt cannot be sent to Chronwarden")

// chronwardenReceiptRequest maps one receipt this host admitted to Chronwarden's review-receipt request. Chronwarden owns
// what the receipt means (confirmed, disproven or not-tested); this only translates host facts:
//   - the claimed subject is the receipt's, the observed subject is the host's own run record, so a receipt for another
//     candidate is a mismatch Chronwarden reports rather than something this code compares. Both come from the host's
//     records (the merge base is assumed), so this proves consistency, not repository truth. The mode is "local": an
//     execution of a run candidate has no pull request, and none is invented;
//   - the executor class is the host-authenticated one, mapped only for the protected worker class;
//   - the outcome is derived from the counts the host computed from raw output, and Chronwarden judges the counts. The
//     host's older derived outcome is not sent, so there is one place that decides what a skipped test means.
//
// It authenticates nothing and is only meaningful after admission.
func chronwardenReceiptRequest(requestID string, receipt admittedExecutionReceipt, run agentRun) (chronwarden.ReceiptRequest, error) {
	if receipt.ExecutorClass != executorClassProtectedWorker {
		return chronwarden.ReceiptRequest{}, errReceiptNotEvaluable
	}
	outcome := "error"
	switch {
	case receipt.Failed > 0:
		outcome = "failed"
	case receipt.Executed > 0:
		outcome = "passed"
	}
	claimed, observed := receipt.Subject, runSubject(run)
	subject := chronwarden.Subject{Request: requestID, Repository: claimed.Repository, Target: claimed.Target, Mode: "local",
		Head: claimed.Head, Base: claimed.Base, MergeBase: claimed.MergeBase, Tree: claimed.Tree,
		ObservedRepository: observed.Repository, ObservedTarget: observed.Target, ObservedHead: observed.Head,
		ObservedBase: observed.Base, ObservedMergeBase: observed.MergeBase, ObservedTree: observed.Tree}
	return chronwarden.ReceiptRequest{Subject: subject, Finding: receipt.FindingLineage, Check: receipt.CheckID,
		FrozenOracleSHA256: receipt.OracleDigest, Receipt: chronwarden.ExecutionReceipt{
			ID: receipt.ReceiptID, Repository: claimed.Repository, Target: claimed.Target, Head: claimed.Head,
			Base: claimed.Base, MergeBase: claimed.MergeBase, Tree: claimed.Tree, Finding: receipt.FindingLineage,
			Check: receipt.CheckID, OracleSHA256: receipt.OracleDigest, OutputSHA256: receipt.OutputDigest,
			Executor: receipt.ExecutorID, ExecutorClass: chronwardenProtectedRunner, Outcome: outcome,
			Discovered: uint32(receipt.Discovered), Executed: uint32(receipt.Executed), Skipped: uint32(receipt.Skipped)}}, nil
}

// evaluateAdmittedReceipt asks Chronwarden to classify a receipt this host admitted. The result is evidence for the
// obligation owner; it never clears an obligation by itself.
func evaluateAdmittedReceipt(ctx context.Context, binary *chronwarden.Binary, receipt admittedExecutionReceipt, run agentRun) (chronwarden.ReceiptResult, error) {
	request, err := chronwardenReceiptRequest("evaluate-"+receipt.ReceiptID, receipt, run)
	if err != nil {
		return chronwarden.ReceiptResult{}, err
	}
	return chronwarden.ValidateReceipt(ctx, binary, request)
}
