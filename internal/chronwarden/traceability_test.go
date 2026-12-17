package chronwarden

import (
	"strings"
	"testing"
)

const (
	traceFixtureDir = "review-check-traceability"
	traceReqA       = "82779acac4ae5d5a70a08035cd8f5324f1f9790038bf80295c923ab209f2ec56"
	traceReqB       = "a8092f43118a6cd46747ed04bc83b3315148d77d95263a5257f1aaf081be0041"
	traceSrcChecks  = "b35f4595e64b492bae634e53ae6cedb73efa15709e66f4e6eeaaee7fc9418497"
	traceSrcOld     = "ebcf038fb622fa7f116765c91adb79f4cd49c03c5d0a17cc5eca8090d90f70c8"
	traceTestChecks = "1b4f0e9851971998e732078544c96b36c3d01cedf7caa332359d6f1d83567014"
	traceTestOther  = "60303ae22b998861bce3b28f33eec1be758a213c86c93c076dbe9f558c11c752"
)

// traceCheck pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type traceCheck struct {
	name    string
	request TraceRequest
}

func sharedTraces() []traceCheck {
	checksCode := TraceLink{"R1", traceReqA, "linked", "code", "src/checks.rs", traceSrcChecks, traceSrcChecks, "-"}
	checksTest := TraceLink{"R1", traceReqA, "linked", "test", "tests/checks.rs", traceTestChecks, traceTestChecks, "check-checks"}
	return []traceCheck{
		{"complete-when-every-requirement-is-traced", TraceRequest{Request: "trace-1",
			Requirements: []TraceRequirement{{"R1", traceReqA}, {"R2", traceReqB}},
			Links: []TraceLink{checksCode, checksTest,
				{"R2", traceReqB, "linked", "code", "src/other.rs", traceSrcOld, traceSrcOld, "-"},
				{"R2", traceReqB, "linked", "test", "tests/other.rs", traceTestOther, traceTestOther, "check-other"}},
			Evidence: []TraceEvidence{{"check-checks", "present"}, {"check-other", "present"}}}},
		{"stale-beats-traced", TraceRequest{Request: "trace-1",
			Requirements: []TraceRequirement{{"R1", traceReqA}},
			Links: []TraceLink{checksCode,
				{"R1", traceReqA, "linked", "code", "src/old.rs", traceSrcChecks, traceSrcOld, "-"}, checksTest},
			Evidence: []TraceEvidence{{"check-checks", "present"}}}},
		{"untested-without-evidence", TraceRequest{Request: "trace-1",
			Requirements: []TraceRequirement{{"R1", traceReqA}},
			Links:        []TraceLink{checksCode, checksTest},
			Evidence:     []TraceEvidence{{"check-checks", "absent"}}}},
		{"no-requirements-is-an-error", TraceRequest{Request: "trace-1"}},
		{"duplicate-requirement-is-refused", TraceRequest{Request: "trace-1",
			Requirements: []TraceRequirement{{"R1", traceReqA}, {"R1", traceReqA}}}},
		{"link-to-undeclared-requirement-is-refused", TraceRequest{Request: "trace-1",
			Requirements: []TraceRequirement{{"R1", traceReqA}},
			Links:        []TraceLink{{"R9", traceReqA, "linked", "code", "src/checks.rs", traceSrcChecks, traceSrcChecks, "-"}}}},
	}
}

func TestTraceEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedTraces() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := goldenFixture(t, traceFixtureDir, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEveryGoldenTraceResponseParses(t *testing.T) {
	checkEveryGoldenResponse(t, traceFixtureDir, func(response []byte, id string) error {
		_, err := ParseTraceability(response, id)
		return err
	})
}

func TestTraceAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedTraces() {
		result, err := ParseTraceability(goldenFixture(t, traceFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		switch result.Status {
		case "accepted":
			err = shared.request.admits(result)
		case "rejected":
			err = shared.request.admitsRefusal(result.Code)
		}
		if err != nil {
			t.Errorf("%s: %v", shared.name, err)
		}
	}
}

// hostileTrace is a well-framed accepted answer for request trace-1 with one requirement R1, which the cases then break.
func hostileTrace(body ...string) []byte {
	return []byte(strings.Join(append([]string{"chronwarden/1", "request trace-1", "status accepted"}, append(body, "end")...), "\n") + "\n")
}

func TestTraceRefusesHostileResponses(t *testing.T) {
	for name, response := range map[string][]byte{
		"truncated before end":          []byte("chronwarden/1\nrequest trace-1\nstatus accepted\nverdict complete\nrequirement R1 traced\n"),
		"extra line after end":          append(hostileTrace("verdict complete", "requirement R1 traced"), []byte("extra\n")...),
		"wrong request id":              []byte(strings.Replace(string(hostileTrace("verdict complete", "requirement R1 traced")), "request trace-1", "request other", 1)),
		"unknown status token":          []byte(strings.Replace(string(hostileTrace("verdict complete", "requirement R1 traced")), "status accepted", "status pending", 1)),
		"unknown requirement state":     hostileTrace("verdict complete", "requirement R1 passed"),
		"out of order requirements":     hostileTrace("verdict incomplete", "requirement R2 untraced", "requirement R1 traced"),
		"repeated requirement":          hostileTrace("verdict incomplete", "requirement R1 untraced", "requirement R1 untraced"),
		"complete with untraced":        hostileTrace("verdict complete", "requirement R1 untraced"),
		"verdict missing":               hostileTrace("requirement R1 traced"),
		"accepted with no requirements": hostileTrace("verdict complete"),
		"undocumented refusal code":     []byte("chronwarden/1\nrequest trace-1\nstatus error\ncode made-up\nend\n"),
		"rejected with error code":      []byte("chronwarden/1\nrequest trace-1\nstatus rejected\ncode invalid-field\nend\n"),
	} {
		if result, err := ParseTraceability(response, "trace-1"); err == nil {
			t.Errorf("%s: accepted %+v", name, result)
		}
	}
}

func TestTraceAdmitsOnlyTheRequestedRequirements(t *testing.T) {
	complete := sharedTraces()[0]
	result, err := ParseTraceability(goldenFixture(t, traceFixtureDir, complete.name, ".response"), complete.request.Request)
	if err != nil {
		t.Fatal(err)
	}
	dropped := complete.request
	dropped.Requirements = dropped.Requirements[:1]
	if err := dropped.admits(result); err == nil {
		t.Error("answer with an extra requirement admitted")
	}
	if err := complete.request.admitsRefusal("unknown-requirement"); err == nil {
		t.Errorf("unknown-requirement refusal admitted for a request that declares every link: %v", err)
	}
}
