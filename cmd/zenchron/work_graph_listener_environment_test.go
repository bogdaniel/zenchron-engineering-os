package main

import (
	"strings"
	"testing"
)

// #815: agent sandboxes refuse loopback listeners. The reviewer is told to report that as "unable", never as a block,
// and producers are told never to weaken a listener test to avoid it.
func TestContractsSendSandboxListenerRefusalsToUnable(t *testing.T) {
	for _, want := range []string{"If that is\nyour only obstacle, report \"unable\"", "never \"block\" for it"} {
		if !strings.Contains(reviewerContract, want) {
			t.Fatalf("reviewer contract lacks %q", want)
		}
	}
	if !strings.Contains(producerContract, "Never rewrite, skip or weaken such a test to avoid a listener") {
		t.Fatal("producer contract lacks the listener-test guidance")
	}
}

// A block is the reviewer's judgement: the control plane never reclassifies it from its text, so a real defect whose
// detail mentions a bind error still reaches the producers.
func TestReviewBlockMentioningABindErrorStaysABlock(t *testing.T) {
	harness, _, first := reviewerRecoveryHarness(t)
	harness.verdict(first, commit(1), blockWith("Server ignores listen tcp: bind: operation not permitted from Serve"))
	if unit := harness.unit("review-api"); unit.RecoveryUsed || unit.Failure != "" || unit.Verdict != "block" {
		t.Fatalf("a block mentioning bind was not kept as a block: %#v", unit)
	}
	if findings := messagesOf(harness.graph(), messageFinding); len(findings) != 1 {
		t.Fatalf("the block's finding did not reach the producers: %#v", findings)
	}
}
