package chronwarden

import (
	"fmt"
	"strings"
	"testing"
)

const (
	regressionFixtureDir = "review-derive-regression-obligations"
	regressionCandidate  = "1111111111111111111111111111111111111111"
	regressionFailure    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// regressionCheck pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type regressionCheck struct {
	name    string
	request RegressionRequest
}

// clampFailure is a confirmed defect bound to the regress.clamp check, the shape the shared fixtures use.
func clampFailure(id string, scope ...string) FailureRecord {
	return FailureRecord{ID: id, Head: regressionFailure, Outcome: "confirmed-defect", Status: "active",
		Evidence: "independent-execution", Check: "regress.clamp", Scope: scope}
}

func sharedRegressions() []regressionCheck {
	return []regressionCheck{
		{"confirmed-defect-bound-check-applies-on-overlap", RegressionRequest{Request: "derive-1", Candidate: regressionCandidate,
			ChangeStatus: "complete", Changed: []string{"src/style.css", "docs/README.md"},
			Failures: []FailureRecord{clampFailure("f-clamp", "src/style.css")}}},
		{"unknown-scope-always-applies", RegressionRequest{Request: "derive-1", Candidate: regressionCandidate,
			ChangeStatus: "complete", Changed: []string{"docs/README.md"}, Failures: []FailureRecord{clampFailure("u1")}}},
		{"over-bound-change-applies", RegressionRequest{Request: "derive-1", Candidate: regressionCandidate,
			ChangeStatus: "over-bound", Failures: []FailureRecord{clampFailure("u3", "src/style.css")}}},
	}
}

func TestRegressionEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedRegressions() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := goldenFixture(t, regressionFixtureDir, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEveryGoldenRegressionResponseParses(t *testing.T) {
	checkEveryGoldenResponse(t, regressionFixtureDir, func(response []byte, id string) error {
		_, err := ParseRegressionObligations(response, id)
		return err
	})
}

func TestRegressionAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedRegressions() {
		derivation, err := ParseRegressionObligations(goldenFixture(t, regressionFixtureDir, shared.name, ".response"),
			shared.request.Request)
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if err := shared.request.admits(derivation); err != nil {
			t.Errorf("%s: not admitted: %v", shared.name, err)
		}
	}
}

func TestRegressionRefusesBeforeExec(t *testing.T) {
	bad := func(edit func(*RegressionRequest)) RegressionRequest {
		request := sharedRegressions()[0].request
		edit(&request)
		return request
	}
	tooMany := make([]FailureRecord, maxFailureRecords+1)
	for index := range tooMany {
		tooMany[index] = clampFailure(fmt.Sprintf("r%d", index), "src/style.css")
	}
	for name, request := range map[string]RegressionRequest{
		"short candidate":                    bad(func(r *RegressionRequest) { r.Candidate = "abc" }),
		"unknown change status":              bad(func(r *RegressionRequest) { r.ChangeStatus = "partial" }),
		"unreadable change that names paths": bad(func(r *RegressionRequest) { r.ChangeStatus = "unreadable" }),
		"absolute changed path":              bad(func(r *RegressionRequest) { r.Changed = []string{"/etc/passwd"} }),
		"escaping changed path":              bad(func(r *RegressionRequest) { r.Changed = []string{"src/../x"} }),
		"repeated changed path":              bad(func(r *RegressionRequest) { r.Changed = []string{"a.go", "a.go"} }),
		"too many records":                   bad(func(r *RegressionRequest) { r.Failures = tooMany }),
		"repeated record id":                 bad(func(r *RegressionRequest) { r.Failures = []FailureRecord{clampFailure("x"), clampFailure("x")} }),
		"person observation naming a check":  bad(func(r *RegressionRequest) { r.Failures[0].Evidence = "person-observation" }),
		"unknown outcome":                    bad(func(r *RegressionRequest) { r.Failures[0].Outcome = "maybe" }),
		"comma inside a scope entry":         bad(func(r *RegressionRequest) { r.Failures[0].Scope = []string{"a,b"} }),
	} {
		if _, err := request.Encode(); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
}

func TestRegressionDoesNotAdmitAnAnswerTheRequestDoesNotSupport(t *testing.T) {
	request := sharedRegressions()[0].request
	head := "chronwarden/1\nrequest derive-1\nstatus accepted\ncandidate " + regressionCandidate + "\n"
	obligation := "obligation f-clamp confirmed-defect " + regressionFailure + " regress.clamp overlap src/style.css\n"
	extra := "obligation zz confirmed-defect " + regressionFailure + " regress.clamp unknown-scope\n"
	for name, response := range map[string]string{
		"a dropped obligation": head + "end\n",
		"an extra obligation":  head + obligation + extra + "end\n",
		"another candidate":    strings.Replace(head+obligation+"end\n", regressionCandidate, strings.Repeat("2", 40), 1),
	} {
		derivation, err := ParseRegressionObligations([]byte(response), "derive-1")
		if err == nil {
			err = request.admits(derivation)
		}
		if err == nil {
			t.Errorf("%s was admitted", name)
		}
	}
}

func TestRegressionRejectsHostileFraming(t *testing.T) {
	accepted := "chronwarden/1\nrequest derive-1\nstatus accepted\ncandidate " + regressionCandidate + "\n" +
		"obligation f-clamp confirmed-defect " + regressionFailure + " regress.clamp overlap src/style.css\nend\n"
	for name, response := range map[string]string{
		"truncated before end":      strings.TrimSuffix(accepted, "end\n"),
		"trailing data":             accepted + "junk\n",
		"wrong request id":          strings.Replace(accepted, "request derive-1", "request derive-2", 1),
		"unknown reason token":      strings.Replace(accepted, "overlap src/style.css", "maybe", 1),
		"unknown outcome token":     strings.Replace(accepted, "confirmed-defect", "fixed", 1),
		"rejected is not an answer": "chronwarden/1\nrequest derive-1\nstatus rejected\ncode invalid-field\nend\n",
		"undocumented error code":   "chronwarden/1\nrequest derive-1\nstatus error\ncode banana\nend\n",
	} {
		if _, err := ParseRegressionObligations([]byte(response), "derive-1"); err == nil {
			t.Errorf("%s was parsed", name)
		}
	}
}
