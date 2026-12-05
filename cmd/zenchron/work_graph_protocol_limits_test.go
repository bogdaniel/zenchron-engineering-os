package main

import (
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
