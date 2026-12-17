package chronwarden

import (
	"strings"
	"testing"
)

const revalidateFixtureDir = "review-revalidate-assumptions"

// revalidateCheck pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type revalidateCheck struct {
	name    string
	request AssumptionRequest
}

func sharedRevalidations() []revalidateCheck {
	return []revalidateCheck{
		{"applicability-and-contradiction-block", AssumptionRequest{Request: "reval-1", AsOf: "2026-06-01", BlocksAt: "high",
			Assumptions: []AssumptionRecord{{ID: "A1", Severity: "high", VerifiedAt: "2026-01-01", Expires: "2026-12-31",
				CurrentSeverity: "high", Changes: []string{"applicability", "contradicted"}}}}},
		{"expiry-day-is-expired-high-blocks", AssumptionRequest{Request: "reval-1", AsOf: "2026-12-17", BlocksAt: "high",
			Assumptions: []AssumptionRecord{{ID: "A1", Severity: "high", VerifiedAt: "2026-01-01", Expires: "2026-12-17",
				CurrentSeverity: "high"}}}},
		{"no-assumptions-accepts-empty", AssumptionRequest{Request: "reval-1", AsOf: "2026-12-17", BlocksAt: "high"}},
		{"as-of-before-verified-refused", AssumptionRequest{Request: "reval-1", AsOf: "2026-01-01", BlocksAt: "high",
			Assumptions: []AssumptionRecord{{ID: "A1", Severity: "high", VerifiedAt: "2026-02-01", Expires: "2026-12-31",
				CurrentSeverity: "high"}}}},
		{"severity-downgrade-keeps_blocking", AssumptionRequest{Request: "reval-1", AsOf: "2026-06-01", BlocksAt: "high",
			Assumptions: []AssumptionRecord{{ID: "A1", Severity: "high", VerifiedAt: "2026-01-01", Expires: "2026-12-31",
				CurrentSeverity: "low"}}}},
	}
}

func TestRevalidateEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedRevalidations() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := goldenFixture(t, revalidateFixtureDir, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEveryGoldenRevalidateResponseParses(t *testing.T) {
	checkEveryGoldenResponse(t, revalidateFixtureDir, func(response []byte, id string) error {
		_, err := ParseAssumptions(response, id)
		return err
	})
}

func TestRevalidateAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedRevalidations() {
		result, err := ParseAssumptions(goldenFixture(t, revalidateFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		switch result.Status {
		case "accepted":
			err = shared.request.admits(result)
		case "rejected":
			err = shared.request.admitsRefusal(result.Code)
		default:
			t.Fatalf("%s: unexpected status %s", shared.name, result.Status)
		}
		if err != nil {
			t.Errorf("%s: not admitted: %v", shared.name, err)
		}
	}
}

func TestRevalidateRefusesBeforeExec(t *testing.T) {
	base := sharedRevalidations()[0].request
	bad := func(edit func(*AssumptionRequest)) AssumptionRequest {
		request := base
		request.Assumptions = []AssumptionRecord{base.Assumptions[0]}
		edit(&request)
		return request
	}
	for name, request := range map[string]AssumptionRequest{
		"malformed as-of date":       bad(func(r *AssumptionRequest) { r.AsOf = "2026-02-30" }),
		"unknown threshold":          bad(func(r *AssumptionRequest) { r.BlocksAt = "severe" }),
		"unknown severity":           bad(func(r *AssumptionRequest) { r.Assumptions[0].Severity = "maybe" }),
		"non-digit observed version": bad(func(r *AssumptionRequest) { r.Assumptions[0].ObservedVersion = "x" }),
		"unknown change":             bad(func(r *AssumptionRequest) { r.Assumptions[0].Changes = []string{"wording"} }),
		"repeated assumption id":     bad(func(r *AssumptionRequest) { r.Assumptions = append(r.Assumptions, r.Assumptions[0]) }),
		"missing expiry":             bad(func(r *AssumptionRequest) { r.Assumptions[0].Expires = "" }),
	} {
		if _, err := request.Encode(); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
}

func TestRevalidateDoesNotAdmitAnAnswerTheRequestDoesNotSupport(t *testing.T) {
	request := sharedRevalidations()[0].request
	head := "chronwarden/1\nrequest reval-1\nstatus accepted\n"
	for name, response := range map[string]string{
		"a trigger the request does not show": head + "revalidate A1 expired blocking\nend\n",
		"a non-blocking answer for a high assumption": head +
			"revalidate A1 applicability-changed,contradicted non-blocking\nend\n",
		"a current answer for a changed assumption": head + "current A1\nend\n",
		"a missing answer":                          head + "end\n",
	} {
		result, err := ParseAssumptions([]byte(response), "reval-1")
		if err == nil {
			err = request.admits(result)
		}
		if err == nil {
			t.Errorf("%s was admitted", name)
		}
	}
	refusal := "chronwarden/1\nrequest reval-1\nstatus rejected\ncode as-of-before-verified\nend\n"
	result, err := ParseAssumptions([]byte(refusal), "reval-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := request.admitsRefusal(result.Code); err == nil {
		t.Errorf("an unsupported refusal was admitted")
	}
}

func TestRevalidateRejectsHostileFraming(t *testing.T) {
	accepted := "chronwarden/1\nrequest reval-1\nstatus accepted\nrevalidate A1 expired blocking\nend\n"
	for name, response := range map[string]string{
		"truncated before end":    strings.TrimSuffix(accepted, "end\n"),
		"wrong request id":        strings.Replace(accepted, "request reval-1", "request reval-2", 1),
		"unknown trigger":         strings.Replace(accepted, "expired", "stale", 1),
		"triggers out of order":   strings.Replace(accepted, "revalidate A1 expired", "revalidate A1 contradicted,expired", 1),
		"unknown error code":      "chronwarden/1\nrequest reval-1\nstatus error\ncode banana\nend\n",
		"refusal outside its set": "chronwarden/1\nrequest reval-1\nstatus rejected\ncode invalid-field\nend\n",
	} {
		if _, err := ParseAssumptions([]byte(response), "reval-1"); err == nil {
			t.Errorf("%s was parsed", name)
		}
	}
}
