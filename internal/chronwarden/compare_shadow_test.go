package chronwarden

import (
	"strings"
	"testing"
)

const shadowFixtureDir = "evaluation-compare-shadow"

// shadowCheck pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type shadowCheck struct {
	name    string
	request ShadowRequest
}

// shadowBase is a comparison of sha-1 with the reviewers and a precommitted external review; the cases add findings and adjudications.
func shadowBase(request string) ShadowRequest {
	return ShadowRequest{Request: request, Subject: "sha-1", ExternalSubject: "sha-1", ChronwardenReviewer: "cw-reviewer",
		ExternalReviewer: "ext-reviewer", ExternalPrecommitted: true}
}

func sharedShadows() []shadowCheck {
	agree := shadowBase("shadow-agree")
	agree.ChronwardenFindings = []ShadowFinding{{"cw-1", "src/lib.rs", "high", "12"}}
	agree.ExternalFindings = []ShadowFinding{{"ext-1", "src/lib.rs", "high", "12"}}

	cwRejected := shadowBase("shadow-cw-rejected")
	cwRejected.ChronwardenFindings = []ShadowFinding{{"cw-1", "src/app.rs", "low", "-"}}
	cwRejected.Adjudications = []ShadowAdjudication{{"cw-1", "rejected", "adjudicator-1"}}

	cwOnly := shadowBase("shadow-cw-only")
	cwOnly.ChronwardenFindings = []ShadowFinding{{"cw-1", "src/lib.rs", "high", "12"}, {"cw-2", "src/app.rs", "medium", "-"}}
	cwOnly.ExternalFindings = []ShadowFinding{{"ext-1", "src/lib.rs", "high", "12"}}

	extConfirmed := shadowBase("shadow-ext-confirmed")
	extConfirmed.ExternalFindings = []ShadowFinding{{"ext-1", "src/db.rs", "critical", "7"}}
	extConfirmed.Adjudications = []ShadowAdjudication{{"ext-1", "confirmed", "adjudicator-1"}}

	lines := shadowBase("shadow-lines")
	lines.ChronwardenFindings = []ShadowFinding{{"cw-1", "src/lib.rs", "high", "12"}}
	lines.ExternalFindings = []ShadowFinding{{"ext-1", "src/lib.rs", "high", "40"}}

	noLine := shadowBase("shadow-no-line")
	noLine.ChronwardenFindings = []ShadowFinding{{"cw-1", "src/lib.rs", "high", "-"}}
	noLine.ExternalFindings = []ShadowFinding{{"ext-1", "src/lib.rs", "low", "40"}}

	subject := shadowBase("shadow-subject")
	subject.ExternalSubject = "sha-2"
	subject.ChronwardenFindings = []ShadowFinding{{"cw-1", "src/lib.rs", "high", "12"}}

	precommit := shadowBase("shadow-precommit")
	precommit.ExternalPrecommitted = false
	precommit.ChronwardenFindings = []ShadowFinding{{"cw-1", "src/lib.rs", "high", "12"}}

	reviewer := shadowBase("shadow-adjudicator")
	reviewer.ExternalFindings = []ShadowFinding{{"ext-1", "src/db.rs", "high", "7"}}
	reviewer.Adjudications = []ShadowAdjudication{{"ext-1", "confirmed", "ext-reviewer"}}

	caseVariant := shadowBase("shadow-adjudicator-case")
	caseVariant.ExternalFindings = []ShadowFinding{{"ext-1", "src/db.rs", "high", "7"}}
	caseVariant.Adjudications = []ShadowAdjudication{{"ext-1", "confirmed", "EXT-Reviewer"}}

	return []shadowCheck{
		{"empty-comparison-is-accepted", shadowBase("shadow-empty")},
		{"agreement-on-the-same-defect", agree},
		{"chronwarden-only-rejected-by-a-human", cwRejected},
		{"chronwarden-only-stays-unadjudicated", cwOnly},
		{"external-only-confirmed-by-a-human", extConfirmed},
		{"different-lines-do-not-agree", lines},
		{"missing-line-agrees-on-the-path", noLine},
		{"subject-mismatch-is-refused", subject},
		{"external-not-precommitted-is-refused", precommit},
		{"adjudicator-who-reviewed-is-refused", reviewer},
		{"adjudicator-case-variant-is-refused", caseVariant},
	}
}

func TestShadowEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedShadows() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := goldenFixture(t, shadowFixtureDir, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEveryGoldenShadowResponseParses(t *testing.T) {
	checkEveryGoldenResponse(t, shadowFixtureDir, func(response []byte, id string) error {
		_, err := ParseComparison(response, id)
		return err
	})
}

func TestShadowAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedShadows() {
		result, err := ParseComparison(goldenFixture(t, shadowFixtureDir, shared.name, ".response"), shared.request.Request)
		if err == nil {
			switch result.Status {
			case "accepted":
				err = shared.request.admits(result)
			case "rejected":
				err = shared.request.admitsRefusal(result.Code)
			}
		}
		if err != nil {
			t.Errorf("%s: %v", shared.name, err)
		}
	}
}

// shadowTrace frames an accepted, not-measured answer for s-1 around body, which the cases break one line of.
func shadowTrace(body ...string) []byte {
	lines := append([]string{"chronwarden/1", "request s-1", "status accepted", "subject sha-1", "measured no",
		"not-measured public-fixture", "agreed 0", "chronwarden-only 1", "external-only 0", "unadjudicated 1", "confirmed 0",
		"rejected 0"}, body...)
	lines = append(lines, shadowNote)
	return []byte(strings.Join(append(lines, "end"), "\n") + "\n")
}

func TestShadowRefusesHostileResponses(t *testing.T) {
	valid := []string{"disagreement chronwarden-only cw-1 src/app.rs unadjudicated"}
	if _, err := ParseComparison(shadowTrace(valid...), "s-1"); err != nil {
		t.Fatalf("the valid base answer is refused: %v", err)
	}
	for name, response := range map[string][]byte{
		"truncated before end":                  []byte("chronwarden/1\nrequest s-1\nstatus accepted\nsubject sha-1\n"),
		"extra line after end":                  append(shadowTrace(valid...), []byte("extra\n")...),
		"wrong request id":                      []byte(strings.Replace(string(shadowTrace(valid...)), "request s-1", "request other", 1)),
		"claims to be measured":                 []byte(strings.Replace(string(shadowTrace(valid...)), "measured no", "measured yes", 1)),
		"count contradicts its lines":           []byte(strings.Replace(string(shadowTrace(valid...)), "chronwarden-only 1", "chronwarden-only 2", 1)),
		"unknown side token":                    shadowTrace("disagreement mystery-only cw-1 src/app.rs unadjudicated"),
		"unknown verdict token":                 shadowTrace("disagreement chronwarden-only cw-1 src/app.rs pending"),
		"external-only before chronwarden-only": shadowTrace("disagreement external-only ext-1 src/db.rs unadjudicated", "disagreement chronwarden-only cw-1 src/app.rs unadjudicated"),
		"note altered":                          []byte(strings.Replace(string(shadowTrace(valid...)), "note no ground truth", "note ground truth", 1)),
		"undocumented refusal code":             []byte("chronwarden/1\nrequest s-1\nstatus rejected\ncode made-up\nend\n"),
		"pending status":                        []byte("chronwarden/1\nrequest s-1\nstatus pending\nend\n"),
	} {
		if result, err := ParseComparison(response, "s-1"); err == nil {
			t.Errorf("%s: accepted %+v", name, result)
		}
	}
}

func TestShadowAdmitsOnlyTheRequestedFindingsAndAdjudications(t *testing.T) {
	shared := sharedShadows()[2] // chronwarden-only: cw-1 rejected by a human
	result, err := ParseComparison(goldenFixture(t, shadowFixtureDir, shared.name, ".response"), shared.request.Request)
	if err != nil {
		t.Fatal(err)
	}
	if err := shared.request.admits(result); err != nil {
		t.Fatalf("the shared answer is refused: %v", err)
	}
	unadjudicated := shared.request
	unadjudicated.Adjudications = nil
	if err := unadjudicated.admits(result); err == nil {
		t.Error("a rejection the request never sent was admitted")
	}
	unsent := shared.request
	unsent.ChronwardenFindings = nil
	if err := unsent.admits(result); err == nil {
		t.Error("a disagreement on a finding the request did not send was admitted")
	}
	notPrecommitted := shared.request
	notPrecommitted.ExternalPrecommitted = false
	if err := notPrecommitted.admits(result); err == nil {
		t.Error("an answer for an external review not committed first was admitted")
	}
}
