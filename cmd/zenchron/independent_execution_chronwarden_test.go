package main

import (
	"fmt"
	"strings"
	"testing"
)

func admittedFor(t *testing.T, discovered, executed, failed, skipped int, class string) (admittedExecutionReceipt, agentRun) {
	t.Helper()
	run := maximalAgentRun(fmt.Sprintf("%032x", 910))
	run.Repository, run.BaseBranch, run.BaseCommit, run.CommitSHA, run.CommitTreeSHA = "github.com/acme/platform", "main",
		strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	outcome := "not_tested"
	return admittedExecutionReceipt{ReceiptID: fmt.Sprintf("%032x", 911), RunID: run.ID, Attempt: 1, Subject: runSubject(run),
		CheckID: "protected-suite", OracleDigest: strings.Repeat("a", 64), FindingLineage: "finding-17",
		ArtifactID: strings.Repeat("e", 64), OutputDigest: strings.Repeat("e", 64), ExecutorID: fmt.Sprintf("%032x", 912),
		ExecutorClass: class, Outcome: outcome, Discovered: discovered, Executed: executed, Failed: failed, Skipped: skipped}, run
}

func TestReceiptRequestSendsHostFactsAndNeverAClassTheHostDidNotEarn(t *testing.T) {
	receipt, run := admittedFor(t, 3, 3, 0, 0, executorClassProtectedWorker)
	request, err := chronwardenReceiptRequest("req-1", receipt, run)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := request.Encode()
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, want := range []string{"observed-head " + run.CommitSHA, "observed-tree " + run.CommitTreeSHA, "observed-merge-base " + run.BaseCommit,
		"finding finding-17", "check protected-suite", "frozen-oracle-sha256 " + receipt.OracleDigest,
		" protected-runner passed 3 3 0 0\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("request lacks %q:\n%s", want, text)
		}
	}
	for _, class := range []string{"independent_test_agent", "person-observation", "candidate-controlled", "protected-runner", ""} {
		bad, run := admittedFor(t, 3, 3, 0, 0, class)
		if _, err := chronwardenReceiptRequest("req-1", bad, run); err == nil {
			t.Errorf("class %q was sent to Chronwarden", class)
		}
	}
}

// The outcome is derived from host-computed counts, so a skipped or empty suite is described to Chronwarden exactly as
// it ran, and Chronwarden decides what it means.
func TestReceiptRequestDescribesTheRunByItsCounts(t *testing.T) {
	for name, test := range map[string]struct {
		discovered, executed, failed, skipped int
		outcome                               string
	}{
		"full pass":           {3, 3, 0, 0, "passed"},
		"failure":             {3, 3, 1, 0, "failed"},
		"failure with a skip": {3, 2, 1, 1, "failed"},
		"partial pass":        {3, 2, 0, 1, "passed"},
		"nothing executed":    {3, 0, 0, 3, "error"},
		"empty suite":         {0, 0, 0, 0, "error"},
	} {
		receipt, run := admittedFor(t, test.discovered, test.executed, test.failed, test.skipped, executorClassProtectedWorker)
		request, err := chronwardenReceiptRequest("req-1", receipt, run)
		if err != nil || request.Receipt.Outcome != test.outcome {
			t.Errorf("%s: outcome %q, %v; want %q", name, request.Receipt.Outcome, err, test.outcome)
		}
	}
}
