package chronwarden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func addFixtureResponses(f *testing.F) {
	for _, dir := range []string{fixtureDir, decideFixtureDir} {
		paths, err := filepath.Glob(filepath.Join(dir, "*.response"))
		if err != nil || len(paths) == 0 {
			f.Fatalf("no fixture responses in %s: %v", dir, err)
		}
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(data)
		}
	}
}

// Anything ParseResponse accepts is exactly the response the core would write for it: one encoding, no slack.
func FuzzParseResponse(f *testing.F) {
	addFixtureResponses(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		result, err := ParseResponse(data, "req-1")
		if err != nil {
			return
		}
		want := "chronwarden/1\nrequest "
		if strings.HasPrefix(string(data), want+"-\n") {
			want += "-\n"
		} else {
			want += "req-1\n"
		}
		want += "status " + result.Status + "\n"
		switch {
		case result.Status != "accepted":
			want += "code " + result.Code + "\n"
		case result.Approvable:
			want += "approvable yes\n"
		default:
			want += "approvable no\n"
		}
		if string(data) != want+"end\n" {
			t.Fatalf("accepted %q as %+v, which re-encodes as %q", data, result, want+"end\n")
		}
	})
}

func FuzzParseDecision(f *testing.F) {
	addFixtureResponses(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		decision, err := ParseDecision(data, "req-1")
		if err != nil {
			return
		}
		id := "req-1"
		if strings.HasPrefix(string(data), "chronwarden/1\nrequest -\n") {
			id = "-"
		}
		want := "chronwarden/1\nrequest " + id + "\nstatus " + decision.Status + "\n"
		if decision.Status != "accepted" {
			want += "code " + decision.Code + "\n"
		} else {
			want += "verdict " + decision.Verdict + "\n"
			for index, list := range [][]string{decision.Blocking, decision.Contradictions, decision.MissingRoles, decision.Assumptions} {
				for _, value := range list {
					want += decisionLists[index] + " " + value + "\n"
				}
			}
		}
		if string(data) != want+"end\n" {
			t.Fatalf("accepted %q as %+v, which re-encodes as %q", data, decision, want+"end\n")
		}
	})
}
