package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// parityFixture is the cross-pass contradiction fixture shared with Chronwarden (#731, #785), pinned in
// internal/chronwarden/testdata/SOURCE. The Rust core runs the same scenarios; docs/parity.md there records where the
// two differ. Changing an expectation here needs the same reviewed fixture change there.
const parityFixture = "../../internal/chronwarden/testdata/fixtures/parity/cross-pass-contradictions.txt"

// parityFinding reads "<from> <file or -> <line> <text>".
func parityFinding(t *testing.T, fields string) graphMessage {
	t.Helper()
	parts := strings.SplitN(fields, " ", 4)
	if len(parts) != 4 {
		t.Fatalf("malformed finding %q", fields)
	}
	line, err := strconv.Atoi(parts[2])
	if err != nil {
		t.Fatalf("line in %q: %v", fields, err)
	}
	file := parts[1]
	if file == "-" {
		file = ""
	}
	sender := parts[0]
	if sender == "zenchron" {
		sender = zenchronSender
	}
	return graphMessage{Type: messageFinding, From: sender, File: file, Line: line, Title: parts[3]}
}

func TestCrossPassContradictionsMatchTheSharedFixture(t *testing.T) {
	data, err := os.ReadFile(parityFixture)
	if err != nil {
		t.Fatal(err)
	}
	var graph workGraph
	var name string
	var finding graphMessage
	scenarios := 0
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, rest, _ := strings.Cut(line, " ")
		switch key {
		case "scenario":
			name = rest
			graph = workGraph{ID: strings.Repeat("a", 32), Units: []workUnit{{planUnit: planUnit{Key: "api", Kind: unitProduce}}}}
		case "earlier":
			earlier := parityFinding(t, rest)
			earlier.To = []string{"api"}
			graph.add(earlier)
		case "new":
			graph.Units[0].HandoffAt = graph.add(graphMessage{Type: messageHandoff, From: "api"})
			finding = parityFinding(t, rest)
		case "go":
			_, conflicting := graph.conflictingFinding("api", finding)
			if got := map[bool]string{true: "escalate", false: "remediate"}[conflicting]; got != rest {
				t.Errorf("%s: Go %s, fixture says %s", name, got, rest)
			}
			scenarios++
		case "core":
		default:
			t.Fatalf("unknown fixture line %q", line)
		}
	}
	if scenarios != 9 {
		t.Fatalf("%d scenarios, want 9", scenarios)
	}
}
