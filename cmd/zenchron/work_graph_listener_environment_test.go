package main

import (
	"strings"
	"testing"
)

// #815: agent sandboxes refuse loopback listeners, so a reviewer whose test run fails only on that reports its
// environment. A block made only of such findings is handled like an unable review, never as findings for producers.
func TestReviewBlockedOnlyBySandboxListenersIsAnEnvironmentFailure(t *testing.T) {
	harness, _, first := reviewerRecoveryHarness(t)
	sandboxed := blockWith("go test fails: listen tcp 127.0.0.1:0: bind: operation not permitted")
	harness.verdict(first, commit(1), sandboxed)
	if unit := harness.unit("review-api"); !unit.RecoveryUsed || unit.Failure != "" || len(unit.RunIDs) != 2 {
		t.Fatalf("a sandbox listener block was not retried as an environment failure: %#v", unit)
	}
	harness.verdict(harness.claimUnit("review-api"), commit(1), sandboxed)
	unit := harness.unit("review-api")
	if unit.State != unitFailed || unit.Verdict != "" || !strings.Contains(unit.Failure, "refused loopback listeners") {
		t.Fatalf("sandbox listener review state = %#v", unit)
	}
	if findings := messagesOf(harness.graph(), messageFinding); len(findings) != 0 {
		t.Fatalf("an environment failure became findings against producers: %#v", findings)
	}
}

func TestReviewBlockWithARealDefectBesideTheSandboxStaysABlock(t *testing.T) {
	result, err := parseUnitResult(`{"review":{"verdict":"block","findings":[{"title":"listen tcp: bind: operation not permitted","severity":"low"},{"title":"The handler ignores the error from Save","severity":"high"}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if blockedOnSandboxListeners(result) {
		t.Fatal("a real finding was discarded as an environment failure")
	}
	for _, title := range []string{"bind: address already in use", "connect: operation not permitted"} {
		result.Review.Findings = []reviewFinding{{Title: title}}
		if blockedOnSandboxListeners(result) {
			t.Fatalf("%q was taken for a sandbox listener refusal", title)
		}
	}
}
