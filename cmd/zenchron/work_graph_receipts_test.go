package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// receiptTestBinding is the host's expectation for lineage and check on candidate commit(5), with the receipt it admitted.
func receiptTestBinding(lineage, check, receiptID string, receipt admittedExecutionReceipt) executionBinding {
	subject := verificationSubject{Repository: "123", Target: "main", Head: commit(5), Base: commit(9), MergeBase: commit(8), Tree: commit(7)}
	receipt.ReceiptID, receipt.CheckID, receipt.FindingLineage, receipt.Subject = receiptID, check, lineage, subject
	receipt.OracleDigest, receipt.OutputDigest = strings.Repeat("1", 64), strings.Repeat("2", 64)
	receipt.ExecutorID, receipt.ExecutorClass = "runner-1", executorClassProtectedWorker
	if receipt.Outcome == "" {
		receipt.Outcome, receipt.Discovered, receipt.Executed = "passed", 3, 3
	}
	return executionBinding{Lineage: lineage, Check: check, ReceiptID: receiptID, OracleDigest: receipt.OracleDigest,
		Subject: subject, Admitted: &receipt}
}

// carriedReviewOn returns the review of a candidate commit(5) whose carried lineage carried-1 was raised on commit(4), with
// the bindings of its checks applied as the decision path does.
func carriedReviewOn(t *testing.T, bindings ...executionBinding) chronwarden.Review {
	t.Helper()
	graph := obligationMapGraph(graphMessage{ID: "carried-1", Type: messageFinding, From: "check", To: []string{"api"}, Commit: commit(4)})
	review := obligationReview(graph, commit(5), obligationTestFrameFor(commit(5)))
	bindCarriedChecks(&review, commit(5), bindings)
	return review
}

// disprovingValidator accepts every request as the given result and records what it was asked.
func disprovingValidator(result string, asked *[]chronwarden.ReceiptRequest) receiptValidator {
	return func(_ context.Context, request chronwarden.ReceiptRequest) (chronwarden.ReceiptResult, error) {
		*asked = append(*asked, request)
		return chronwarden.ReceiptResult{Status: "accepted", Result: result}, nil
	}
}

// passedExecutions lists the lineages with a passed execution on candidate in review.
func passedExecutions(review chronwarden.Review) []string {
	var lineages []string
	for _, execution := range review.Executions {
		if execution.Result == "passed" && execution.Commit == commit(5) {
			lineages = append(lineages, execution.ID)
		}
	}
	return lineages
}

func TestDisprovingReceiptClearsItsCarriedLineageThroughTheReviewEvidence(t *testing.T) {
	binding := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{})
	review := carriedReviewOn(t, binding)
	var asked []chronwarden.ReceiptRequest
	got, err := applyReceiptEvidence(context.Background(), disprovingValidator("disproven", &asked), review, []executionBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Finding != "carried-1" || asked[0].Check != "check-1" || asked[0].FrozenOracleSHA256 != binding.OracleDigest ||
		asked[0].Receipt.ExecutorClass != "candidate-controlled" || asked[0].Receipt.Outcome != "passed" || asked[0].Receipt.Head != commit(5) {
		t.Fatalf("validator asked %+v", asked)
	}
	if got := passedExecutions(got); len(got) != 1 || got[0] != "carried-1" {
		t.Fatalf("passed executions = %v, want carried-1", got)
	}
	if !slicesHasDisproof(got, "carried-1") {
		t.Fatalf("no host-gate disproof finding for carried-1: %+v", got.Findings)
	}
}

func TestEveryBoundCheckIsRecordedAndOneUndisprovenCheckKeepsTheLineageBound(t *testing.T) {
	bound := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{})
	unrun := executionBinding{Lineage: "carried-1", Check: "check-2", ReceiptID: "receipt-2", OracleDigest: strings.Repeat("3", 64),
		Subject: bound.Subject}
	review := carriedReviewOn(t, bound, unrun)
	if got := len(review.Carried); got != 2 || len(review.Claims) != 2 {
		t.Fatalf("carried = %d, claims = %d; want one naming record and one claim per bound check", got, len(review.Claims))
	}
	var asked []chronwarden.ReceiptRequest
	got, err := applyReceiptEvidence(context.Background(), disprovingValidator("disproven", &asked), review, []executionBinding{bound, unrun})
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Check != "check-1" || len(passedExecutions(got)) != 1 {
		t.Fatalf("asked %+v, passed %v: only the disproven check may count", asked, passedExecutions(got))
	}
}

func TestFailedRunConfirmsADefectAndClearsNothing(t *testing.T) {
	binding := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{Outcome: "failed", Failed: 1})
	review := carriedReviewOn(t, binding)
	var asked []chronwarden.ReceiptRequest
	got, err := applyReceiptEvidence(context.Background(), disprovingValidator("confirmed", &asked), review, []executionBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	if len(passedExecutions(got)) != 0 || slicesHasDisproof(got, "carried-1") || !hasFailedExecution(got, "carried-1") {
		t.Fatalf("a failed run produced %+v", got.Executions)
	}
}

func TestNotTestedReceiptContributesNothing(t *testing.T) {
	binding := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{Outcome: "not_tested", Discovered: 0, Executed: 0})
	binding.Admitted.Discovered, binding.Admitted.Executed = 0, 0
	review := carriedReviewOn(t, binding)
	var asked []chronwarden.ReceiptRequest
	got, err := applyReceiptEvidence(context.Background(), disprovingValidator("not-tested", &asked), review, []executionBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Receipt.Outcome != "error" || len(got.Executions) != 0 || slicesHasDisproof(got, "carried-1") {
		t.Fatalf("a not-tested receipt asked %+v and produced %+v", asked, got.Executions)
	}
}

func TestReceiptsForAnotherCommitLineageOrOracleAreNeverAskedAbout(t *testing.T) {
	other := []executionBinding{
		receiptTestBinding("carried-1", "check-1", "receipt-a", admittedExecutionReceipt{}),
		receiptTestBinding("carried-2", "check-1", "receipt-b", admittedExecutionReceipt{}),
	}
	other[0].Admitted.Subject.Head = commit(6)
	other[0].Subject.Head = commit(6)
	digestMismatch := receiptTestBinding("carried-1", "check-1", "receipt-c", admittedExecutionReceipt{})
	digestMismatch.Admitted.OracleDigest = strings.Repeat("4", 64)
	for name, bindings := range map[string][]executionBinding{
		"another commit":  other[:1],
		"another lineage": other[1:],
		"another oracle":  {digestMismatch},
	} {
		review := carriedReviewOn(t, bindings...)
		var asked []chronwarden.ReceiptRequest
		got, err := applyReceiptEvidence(context.Background(), disprovingValidator("disproven", &asked), review, bindings)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(asked) != 0 || len(passedExecutions(got)) != 0 {
			t.Fatalf("%s: asked %+v, passed %v", name, asked, passedExecutions(got))
		}
	}
}

func TestUnadmittedOrAmbiguousReceiptsClearNothing(t *testing.T) {
	unadmitted := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{})
	unadmitted.Admitted = nil
	first := receiptTestBinding("carried-1", "check-1", "receipt-2", admittedExecutionReceipt{})
	second := receiptTestBinding("carried-1", "check-1", "receipt-3", admittedExecutionReceipt{})
	for name, bindings := range map[string][]executionBinding{"unadmitted": {unadmitted}, "two receipts for one check": {first, second}} {
		review := carriedReviewOn(t, bindings...)
		var asked []chronwarden.ReceiptRequest
		got, err := applyReceiptEvidence(context.Background(), disprovingValidator("disproven", &asked), review, bindings)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(asked) != 0 || len(passedExecutions(got)) != 0 {
			t.Fatalf("%s: asked %+v, passed %v", name, asked, passedExecutions(got))
		}
	}
}

func TestValidatorErrorOrNoValidatorLeavesTheObligationOpen(t *testing.T) {
	binding := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{})
	review := carriedReviewOn(t, binding)
	failing := func(context.Context, chronwarden.ReceiptRequest) (chronwarden.ReceiptResult, error) {
		return chronwarden.ReceiptResult{}, errors.New("binary refused")
	}
	if _, err := applyReceiptEvidence(context.Background(), failing, review, []executionBinding{binding}); err == nil {
		t.Fatal("a validator error was swallowed")
	}
	store := &workGraphStore{decider: func(context.Context, chronwarden.Review) (chronwarden.Decision, error) {
		t.Fatal("the decider was asked after the validator failed")
		return chronwarden.Decision{}, nil
	}, receipts: failing}
	verdict := store.decideReview(context.Background(), commit(5), review, obligationTestFrameFor(commit(5)), []executionBinding{binding})
	if verdict.Reason == "" || len(verdict.Cleared) != 0 {
		t.Fatalf("verdict after a validator error = %+v", verdict)
	}
	unvalidated, err := applyReceiptEvidence(context.Background(), nil, review, []executionBinding{binding})
	if err != nil || len(passedExecutions(unvalidated)) != 0 {
		t.Fatalf("no validator gave %v and passed %v", err, passedExecutions(unvalidated))
	}
}

func TestFindingRaisedOnTheCandidateNeverClears(t *testing.T) {
	graph := obligationMapGraph(graphMessage{ID: "raised-1", Type: messageFinding, From: "check", To: []string{"api"}, Commit: commit(5)})
	binding := receiptTestBinding("raised-1", "check-1", "receipt-1", admittedExecutionReceipt{})
	review := obligationReview(graph, commit(5), obligationTestFrameFor(commit(5)))
	bindCarriedChecks(&review, commit(5), []executionBinding{binding})
	var asked []chronwarden.ReceiptRequest
	got, err := applyReceiptEvidence(context.Background(), disprovingValidator("disproven", &asked), review, []executionBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 0 || len(got.Executions) != 0 || len(got.Carried) != 0 || len(got.Claims) != 1 || got.Claims[0].Check != "" {
		t.Fatalf("a finding raised on the candidate took receipt evidence: asked %+v, %+v", asked, got)
	}
}

func slicesHasDisproof(review chronwarden.Review, lineage string) bool {
	for _, finding := range review.Findings {
		if finding.ID == lineage && finding.Origin == "host-gate" && finding.EvidenceKind == "execution" {
			return true
		}
	}
	return false
}

func hasFailedExecution(review chronwarden.Review, lineage string) bool {
	for _, execution := range review.Executions {
		if execution.ID == lineage && execution.Result == "failed" {
			return true
		}
	}
	return false
}

func TestExecutionBindingsPairEachExpectationWithOnlyItsOwnAdmittedReceipt(t *testing.T) {
	binding := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{})
	store := &agentRunStore{
		frozenExecutionExpectations:  map[string]frozenExecutionExpectation{"receipt-1": {ReceiptID: "receipt-1", FindingLineage: "carried-1", CheckID: "check-1", OracleDigest: binding.OracleDigest, Subject: binding.Subject}},
		independentExecutionReceipts: map[string]admittedExecutionReceipt{"receipt-1": *binding.Admitted},
		pendingExecutionExpectations: map[string]pendingExecutionExpectation{"receipt-2": {ReceiptID: "receipt-2", FindingLineage: "carried-1", CheckID: "check-2", OracleDigest: binding.OracleDigest, Subject: binding.Subject}},
	}
	bindings := store.executionBindings()
	if len(bindings) != 2 {
		t.Fatalf("bindings = %+v, want one frozen and one pending", bindings)
	}
	for _, got := range bindings {
		admitted := got.Admitted != nil
		if admitted != (got.ReceiptID == "receipt-1") {
			t.Fatalf("binding %s admitted = %t, want only the admitted receipt's expectation", got.ReceiptID, admitted)
		}
	}
	store.independentExecutionReceipts["receipt-1"] = admittedExecutionReceipt{ReceiptID: "receipt-1", FindingLineage: "carried-1", CheckID: "check-1",
		OracleDigest: strings.Repeat("4", 64), Subject: binding.Subject}
	for _, got := range store.executionBindings() {
		if got.Admitted != nil {
			t.Fatalf("a receipt for another oracle digest was paired with its expectation: %+v", got)
		}
	}
}

// A candidate-owned init can print a passing test2json stream that GoTestOutcomes admits as passed. The host can prove
// the stream is consistent, not that the candidate did not write it, so that passed outcome is diagnostic only: the
// receipt it produces must reach Chronwarden as a candidate-controlled execution, which clears nothing.
func TestForgedPassStreamMapsOnlyToACandidateControlledReceipt(t *testing.T) {
	forged := []byte(`{"Action":"run","Package":"example/zzforgeprobe","Test":"TestOracleRepro"}
{"Action":"pass","Package":"example/zzforgeprobe","Test":"TestOracleRepro"}
{"Action":"pass","Package":"example/zzforgeprobe"}
`)
	outcomes, err := workerapi.GoTestOutcomes(forged, []string{"TestOracleRepro"})
	if err != nil || len(outcomes) != 1 || outcomes[0].Status != workerapi.ExecutionPassed {
		t.Fatalf("outcomes = %v, %v; the forged stream must be consistent, which is why its pass is diagnostic only", outcomes, err)
	}
	binding := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{Outcome: "passed", Discovered: 1, Executed: 1})
	review := carriedReviewOn(t, binding)
	var asked []chronwarden.ReceiptRequest
	if _, err := applyReceiptEvidence(context.Background(), disprovingValidator("disproven", &asked), review, []executionBinding{binding}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Receipt.ExecutorClass != "candidate-controlled" {
		t.Fatalf("a worker receipt reached Chronwarden as %+v; it must be candidate-controlled until isolation exists", asked)
	}
}

// Two graphs can carry the same lineage string and the same subject; only the runs of this graph may bind its obligation.
func TestOnlyTheGraphsOwnRunsBindItsLineage(t *testing.T) {
	ours := receiptTestBinding("carried-1", "check-1", "receipt-1", admittedExecutionReceipt{})
	theirs := receiptTestBinding("carried-1", "check-1", "receipt-2", admittedExecutionReceipt{})
	ours.RunID, theirs.RunID = "run-ours", "run-theirs"
	bindings := bindingsOfRuns([]executionBinding{ours, theirs}, map[string]agentRun{"run-ours": {}})
	if len(bindings) != 1 || bindings[0].ReceiptID != "receipt-1" {
		t.Fatalf("bindings of this graph = %+v, want only receipt-1", bindings)
	}
	claim := chronwarden.Claim{ID: "carried-1", Commit: commit(5), Check: "check-1"}
	subject := chronwarden.Subject{Repository: "123", Target: "main", Head: commit(5), Base: commit(9), MergeBase: commit(8), Tree: commit(7)}
	if got, found := candidateBinding(bindings, subject, claim); !found || got.ReceiptID != "receipt-1" {
		t.Fatalf("candidateBinding = %+v, %t; this graph's receipt must bind", got, found)
	}
}
