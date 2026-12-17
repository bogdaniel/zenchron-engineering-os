package chronwarden

import (
	"strings"
	"testing"
)

const (
	matchFixtureDir = "review-match-findings"
	matchA          = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	matchB          = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// matchCheck pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type matchCheck struct {
	name    string
	request MatchRequest
}

func sharedMatches() []matchCheck {
	lineageA := LineageRecord{"l1", "open", "0", "check-a", "src/a.rs", matchA}
	finding := FindingRecord{"f1", "check-a", "src/a.rs", "10-12", "high", matchA}
	return []matchCheck{
		{"same-at-shifted-lines", MatchRequest{Request: "same-at-shifted-lines", FingerprintVersion: "1",
			Lineages: []LineageRecord{lineageA}, Findings: []FindingRecord{finding}}},
		{"changed-fingerprint-is-ambiguous", MatchRequest{Request: "changed-fingerprint-is-ambiguous", FingerprintVersion: "1",
			Lineages: []LineageRecord{lineageA},
			Findings: []FindingRecord{{"f1", "check-a", "src/a.rs", "10-12", "high", matchB}}}},
		{"resolved-reappears-with-recurrence-count", MatchRequest{Request: "resolved-reappears-with-recurrence-count",
			FingerprintVersion: "1", Lineages: []LineageRecord{{"l1", "resolved", "2", "check-a", "src/a.rs", matchA}},
			Findings: []FindingRecord{{"f1", "check-a", "src/a.rs", "10-12", "critical", matchA}}}},
		{"false-positive-annotates-and-keeps-blocking", MatchRequest{Request: "false-positive-annotates-and-keeps-blocking",
			FingerprintVersion: "1", Lineages: []LineageRecord{{"l1", "false-positive", "0", "check-a", "src/a.rs", matchA}},
			Findings: []FindingRecord{{"f1", "check-a", "src/a.rs", "10-12", "critical", matchA}}}},
		{"different-invariant-same-line-is-new", MatchRequest{Request: "different-invariant-same-line-is-new",
			FingerprintVersion: "1", Lineages: []LineageRecord{lineageA},
			Findings: []FindingRecord{{"f1", "check-b", "src/a.rs", "10-12", "high", matchA}}}},
		{"empty-history-and-findings-are-accepted", MatchRequest{Request: "empty-history-and-findings-are-accepted",
			FingerprintVersion: "1"}},
	}
}

func TestMatchEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedMatches() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := goldenFixture(t, matchFixtureDir, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEveryGoldenMatchResponseParses(t *testing.T) {
	checkEveryGoldenResponse(t, matchFixtureDir, func(response []byte, id string) error {
		_, err := ParseMatches(response, id)
		return err
	})
}

func TestMatchAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedMatches() {
		result, err := ParseMatches(goldenFixture(t, matchFixtureDir, shared.name, ".response"), shared.request.Request)
		if err == nil {
			err = shared.request.admits(result)
		}
		if err != nil {
			t.Errorf("%s: %v", shared.name, err)
		}
	}
}

// matchTrace is a well-framed accepted answer for request m-1 with one finding f1 at severity high.
func matchTrace(body ...string) []byte {
	return []byte(strings.Join(append([]string{"chronwarden/1", "request m-1", "status accepted"}, append(body, "end")...), "\n") + "\n")
}

func TestMatchRefusesHostileResponses(t *testing.T) {
	for name, response := range map[string][]byte{
		"truncated before end":    []byte("chronwarden/1\nrequest m-1\nstatus accepted\nmatch f1 new - 0 high\n"),
		"extra line after end":    append(matchTrace("match f1 new - 0 high"), []byte("extra\n")...),
		"wrong request id":        []byte(strings.Replace(string(matchTrace("match f1 new - 0 high")), "request m-1", "request other", 1)),
		"unknown outcome":         matchTrace("match f1 pending - 0 high"),
		"unknown severity":        matchTrace("match f1 new - 0 blocker"),
		"new names a lineage":     matchTrace("match f1 new l1 0 high"),
		"same without lineage":    matchTrace("match f1 same - 0 high"),
		"non-digit recurrence":    matchTrace("match f1 same l1 -1 high"),
		"out of order findings":   matchTrace("match f2 new - 0 high", "match f1 new - 0 high"),
		"repeated finding":        matchTrace("match f1 new - 0 high", "match f1 new - 0 high"),
		"candidate after same":    matchTrace("match f1 same l1 0 high", "candidate f1 l1"),
		"ambiguous without cands": matchTrace("match f1 ambiguous - 0 high"),
		"candidates out of order": matchTrace("match f1 ambiguous - 0 high", "candidate f1 l2", "candidate f1 l1"),
		"undocumented error code": []byte("chronwarden/1\nrequest m-1\nstatus error\ncode made-up\nend\n"),
		"rejected status":         []byte("chronwarden/1\nrequest m-1\nstatus rejected\ncode invalid-field\nend\n"),
	} {
		if result, err := ParseMatches(response, "m-1"); err == nil {
			t.Errorf("%s: accepted %+v", name, result)
		}
	}
}

func TestMatchAdmitsOnlyRequestedFindingsAndLineages(t *testing.T) {
	request := sharedMatches()[1].request // changed fingerprint: f1 is ambiguous against l1
	lost := MatchVerdict{Status: "accepted", Matches: []FindingMatch{{Finding: "f2", Outcome: "new", Lineage: "-", Recurrences: "0", Severity: "high"}}}
	if err := request.admits(lost); err == nil {
		t.Error("answer for a finding the request did not send admitted")
	}
	ghost := MatchVerdict{Status: "accepted", Matches: []FindingMatch{{Finding: "f1", Outcome: "ambiguous", Lineage: "-",
		Recurrences: "0", Severity: "high", Candidates: []string{"l9"}}}}
	if err := request.admits(ghost); err == nil {
		t.Error("candidate lineage the request did not send admitted")
	}
	reseverity := MatchVerdict{Status: "accepted", Matches: []FindingMatch{{Finding: "f1", Outcome: "new", Lineage: "-", Recurrences: "0", Severity: "low"}}}
	if err := request.admits(reseverity); err == nil {
		t.Error("answer that lowers a finding's severity admitted")
	}
}
