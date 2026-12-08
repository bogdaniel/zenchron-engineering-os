package main

import (
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #794: a reviewer that cannot inspect the candidate reports it on its own unit. No finding reaches the producer; the
// review is retried once against the same candidate, and a second report fails the review unit with the reason.
func TestReviewerUnableToInspectFailsItsOwnUnitNotTheProducer(t *testing.T) {
	harness, _, first := reviewerRecoveryHarness(t)
	unable := `{"review":{"verdict":"unable","reason":"Sandbox: Invalid path '/Users': Operation not permitted"}}`
	harness.verdict(first, commit(1), unable)
	if unit := harness.unit("review-api"); !unit.RecoveryUsed || unit.Failure != "" || len(unit.RunIDs) != 2 {
		t.Fatalf("an unable review was not retried: %#v", unit)
	}
	harness.verdict(harness.claimUnit("review-api"), commit(1), unable)
	unit := harness.unit("review-api")
	if unit.State != unitFailed || unit.Verdict != "" || !strings.Contains(unit.Failure, "could not inspect the candidate") ||
		!strings.Contains(unit.Failure, "Operation not permitted") {
		t.Fatalf("unable review state = %#v", unit)
	}
	if findings := messagesOf(harness.graph(), messageFinding); len(findings) != 0 {
		t.Fatalf("an environment failure became findings against producers: %#v", findings)
	}
	if harness.unit("api").Candidate != commit(1) {
		t.Fatal("the producer's candidate was discarded")
	}
}

func TestUnableReviewNeedsAReasonAndNoFindings(t *testing.T) {
	for _, raw := range []string{
		`{"review":{"verdict":"unable"}}`,
		`{"review":{"verdict":"unable","reason":"x","findings":[{"title":"t"}]}}`,
		`{"review":{"verdict":"accept","reason":"x"}}`,
	} {
		if _, err := parseUnitResult(raw); err == nil {
			t.Fatalf("%s was admitted", raw)
		}
	}
}

// #794: a producer answers a finding that needs no change with reasoning instead of a manufactured commit. The
// candidate stays, and the reviewer judges the reasoning in a fresh round.
func TestProducerAnswersAFindingWithoutAChange(t *testing.T) {
	harness, _, review := reviewerRecoveryHarness(t)
	harness.verdict(review, commit(1), blockWith("Independent review and required checks remain unverified"))
	reasoning := `{"handoff":{"summary":"The finding reports the reviewer's sandbox, not a defect in api.","no_change":true}}`
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{BaseCommit: commit(9), Output: "Nothing to change.",
		Result: reasoning})
	if unit := harness.unit("api"); unit.Candidate != commit(1) || unit.Failure != "" {
		t.Fatalf("a no-change answer was not admitted: %#v", unit)
	}
	judged := harness.claimUnit("review-api")
	if !strings.Contains(judged.Prompt, "sandbox, not a defect") {
		t.Fatalf("the reviewer does not see the reasoning:\n%s", judged.Prompt)
	}
	harness.verdict(judged, commit(1), `{"review":{"verdict":"accept"}}`)
	if unit := harness.unit("review-api"); unit.Verdict != "accept" {
		t.Fatalf("the reviewer could not accept the reasoning: %#v", unit)
	}
}

// A no-change answer that committed something, or a first handoff without any candidate, is still rejected, as is a
// handoff that describes work it did not commit.
func TestNoChangeAnswersMustMatchTheCommit(t *testing.T) {
	harness, _, review := reviewerRecoveryHarness(t)
	harness.verdict(review, commit(1), blockWith("Escape output"))
	command := harness.claimUnit("api")
	harness.report(command, workerapi.AgentRunResult{CommitSHA: commit(2), BaseCommit: commit(9), Output: "Done.",
		Result: `{"handoff":{"summary":"Nothing needed.","no_change":true}}`})
	findings := messagesOf(harness.graph(), messageFinding)
	if last := findings[len(findings)-1]; !strings.Contains(last.Body, "but the attempt committed one") || harness.unit("api").Candidate != commit(1) {
		t.Fatalf("a no-change answer with a commit was admitted: %#v", last)
	}

	fresh := newGraphHarness(t)
	fresh.start(fresh.planBody(unitJSON("api", unitProduce, fresh.profile.ID),
		unitJSON("review-api", unitReview, fresh.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("review-integrate", unitReview, fresh.reviewer.ID, "integrate")))
	fresh.report(fresh.claimUnit("api"), workerapi.AgentRunResult{BaseCommit: commit(9), Output: "Done.",
		Result: `{"handoff":{"summary":"Nothing needed.","no_change":true}}`})
	fresh.report(fresh.claimUnit("api"), workerapi.AgentRunResult{BaseCommit: commit(9), Output: "Done.",
		Result: `{"handoff":{"summary":"Changed the handler."}}`})
	bodies := ""
	for _, finding := range messagesOf(fresh.graph(), messageFinding) {
		bodies += finding.Body + "\n"
	}
	if !strings.Contains(bodies, "no earlier candidate") || !strings.Contains(bodies, "committed no change") ||
		fresh.unit("api").Candidate != "" {
		t.Fatalf("unbacked handoffs were admitted: %s", bodies)
	}
}

// #794: a remediation pass on the same run reports the existing branch head; with no_change that is no change.
func TestNoChangeAnswerOnTheExistingHeadKeepsTheCandidate(t *testing.T) {
	harness, _, review := reviewerRecoveryHarness(t)
	harness.verdict(review, commit(1), blockWith("Checks remain unverified"))
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9),
		Output: "Nothing to change.", Result: `{"handoff":{"summary":"The checks pass; the finding is environmental.","no_change":true}}`})
	graph := harness.graph()
	handoffs := messagesOf(graph, messageHandoff)
	last := handoffs[len(handoffs)-1]
	if unit := harness.unit("api"); unit.Candidate != commit(1) || last.Commit != commit(1) || !strings.HasPrefix(last.Body, "No change:") {
		t.Fatalf("no-change on the existing head was not admitted as no change: %#v, %#v", unit, last)
	}
	harness.verdict(harness.claimUnit("review-api"), commit(1), `{"review":{"verdict":"accept"}}`)
	if unit := harness.unit("review-api"); unit.Verdict != "accept" {
		t.Fatalf("review after no-change = %#v", unit)
	}
}

// #794: the final review reporting twice that it cannot inspect the integrated candidate fails that unit, and the
// candidate is never published.
func TestUnableFinalReviewFailsItsUnitAndBlocksPublication(t *testing.T) {
	harness, _, review := reviewerRecoveryHarness(t)
	harness.verdict(review, commit(1), `{"review":{"verdict":"accept"}}`)
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: commit(4), BaseCommit: commit(9),
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	unable := `{"review":{"verdict":"unable","reason":"The diff was truncated."}}`
	harness.verdict(harness.claimUnit("review-integrate"), commit(4), unable)
	harness.verdict(harness.claimUnit("review-integrate"), commit(4), unable)
	unit := harness.unit("review-integrate")
	if unit.State != unitFailed || unit.Verdict != "" || !strings.Contains(unit.Failure, "diff was truncated") {
		t.Fatalf("final review state = %#v", unit)
	}
	if findings := messagesOf(harness.graph(), messageFinding); len(findings) != 0 {
		t.Fatalf("an unable final review filed findings: %#v", findings)
	}
	harness.nothingToClaim()
	if harness.graph().Status != graphFailed || harness.pullCreates != 0 {
		t.Fatalf("graph %s, %d pull requests", harness.graph().Status, harness.pullCreates)
	}
}
