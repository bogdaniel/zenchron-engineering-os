package main

import (
	"fmt"
	"strings"
	"testing"
)

// Typed protocol documents from agents are untrusted: unknown members and oversized fields are refused, not truncated.
func TestUnitResultRefusesOversizedOrUnknownProtocolDocuments(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	refused := map[string]string{
		"unknown member":         `{"handoff":{"summary":"ok"},"grant_admin":true}`,
		"not json":               `{"handoff":`,
		"empty handoff summary":  `{"handoff":{"summary":" "}}`,
		"long handoff summary":   `{"handoff":{"summary":"` + long(2001) + `"}}`,
		"too many notes":         `{"handoff":{"summary":"ok","notes":["1","2","3","4","5","6","7","8","9"]}}`,
		"long decision question": `{"decision_request":{"question":"` + long(1001) + `"}}`,
		"too many options":       `{"decision_request":{"question":"q","options":["1","2","3","4","5","6","7"]}}`,
		"long collaboration":     `{"collaboration_requests":[{"request":"` + long(1001) + `"}]}`,
		"too many state updates": `{"state_updates":["1","2","3","4","5"]}`,
		"block without findings": `{"review":{"verdict":"block","findings":[]}}`,
		"unknown review verdict": `{"review":{"verdict":"approve"}}`,
	}
	for name, raw := range refused {
		if _, err := parseUnitResult(raw); err == nil {
			t.Errorf("%s: accepted %.80s", name, raw)
		}
	}
	if _, err := parseUnitResult(`{"handoff":{"summary":"Done","notes":["n"]}}`); err != nil {
		t.Fatalf("valid handoff refused: %v", err)
	}
}

// #677: the producer contract states the decision_request limits parseUnitResult enforces, so an agent's first
// request fits instead of being rejected and spending an attempt.
func TestProducerContractStatesTheDecisionRequestLimits(t *testing.T) {
	for _, limit := range []string{"at most 1000 bytes", "at most 6 options of at most 200 bytes", "at most 2000 bytes"} {
		if !strings.Contains(producerContract, limit) {
			t.Fatalf("producer contract does not state %q", limit)
		}
	}
	atLimit := fmt.Sprintf(`{"decision_request":{"question":%q,"options":[%q,%q,%q,%q,%q,%q]}}`, strings.Repeat("q", 1000),
		strings.Repeat("o", 200), "b", "c", "d", "e", "f")
	if _, err := parseUnitResult(atLimit); err != nil {
		t.Fatalf("a request at the stated limits was rejected: %v", err)
	}
	if _, err := parseUnitResult(strings.Replace(atLimit, strings.Repeat("q", 1000), strings.Repeat("q", 1001), 1)); err == nil {
		t.Fatal("a question over the stated limit was accepted")
	}
}

// #678: a decision resolved for a producer reaches the review unit that judges it, and the planner is told that
// produce and review acceptance must be checkable inside the sandbox.
func TestReviewerSeesTheDecisionGivenToTheWorkItReviews(t *testing.T) {
	graph := &workGraph{Units: []workUnit{{Key: "fix", Kind: unitProduce}, {Key: "check", Kind: unitReview, DependsOn: []string{"fix"}},
		{Key: "docs", Kind: unitProduce}, {Key: "other", Kind: unitReview, DependsOn: []string{"docs"}}}}
	graph.Messages = []graphMessage{{Type: messageDecisionResolution, From: "operator", To: []string{"fix"}, By: "owner",
		Body: "verify the end-to-end check in CI"}}
	if inbox := graph.inbox(graph.unit("check"), true); !strings.Contains(inbox, "verify the end-to-end check in CI") {
		t.Fatalf("reviewer inbox lacks the decision: %q", inbox)
	}
	if inbox := graph.inbox(graph.unit("other"), true); strings.Contains(inbox, "verify the end-to-end check in CI") {
		t.Fatalf("an unrelated reviewer saw the decision: %q", inbox)
	}
	if !strings.Contains(plannerContract, "never as a produce or review criterion") {
		t.Fatal("planner contract does not keep sandbox-unrunnable checks out of produce acceptance")
	}
}

func TestIntegratedReviewerSeesDecisionsForCombinedWork(t *testing.T) {
	graph := &workGraph{Units: []workUnit{{Key: "fix", Kind: unitProduce}, {Key: "docs", Kind: unitProduce},
		{Key: "check", Kind: unitReview, DependsOn: []string{"fix"}},
		{Key: "merge", Kind: unitIntegrate, DependsOn: []string{"check", "docs"}},
		{Key: "final", Kind: unitReview, DependsOn: []string{"merge"}},
		{Key: "extra", Kind: unitProduce}, {Key: "other", Kind: unitReview, DependsOn: []string{"extra"}}}}
	graph.Messages = []graphMessage{{Type: messageDecisionResolution, From: "operator", To: []string{"fix"}, By: "owner",
		Body: "keep the legacy flag"}}
	if inbox := graph.inbox(graph.unit("final"), true); !strings.Contains(inbox, "keep the legacy flag") {
		t.Fatalf("integrated reviewer inbox lacks the decision: %q", inbox)
	}
	if inbox := graph.inbox(graph.unit("other"), true); strings.Contains(inbox, "keep the legacy flag") {
		t.Fatalf("an unrelated reviewer saw the decision: %q", inbox)
	}
}
