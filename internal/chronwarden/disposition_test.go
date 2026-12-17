package chronwarden

import (
	"strings"
	"testing"
)

const (
	dispositionFixtureDir = "artifact-disposition"
	dispositionDigest     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	dispositionDefective  = "1111111111111111111111111111111111111111"
	dispositionFixed      = "2222222222222222222222222222222222222222"
	dispositionCheck      = "oracle-check"
)

// dispositionCheckCase pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type dispositionCheckCase struct {
	name    string
	request DispositionRequest
}

// validEvidence is the base request: a clean, independent-test artifact that fails on the defect and passes on the fix.
func validEvidence(proposed string) DispositionRequest {
	return DispositionRequest{Request: "ad-1", Kind: "independent-test", ArtifactDigest: dispositionDigest, Author: "alice",
		Actor: "bob", ActorAuthority: "granted", Proposed: proposed, Scan: "clean", Target: "present",
		DefectiveSubject: dispositionDefective, FixedSubject: dispositionFixed, IntegrationSubject: dispositionFixed,
		Check: dispositionCheck, ProductionPath: "yes", Receipts: []DispositionReceipt{
			{Kind: "independent-execution", Outcome: "fail", Subject: dispositionDefective, Digest: dispositionDigest, Check: dispositionCheck},
			{Kind: "independent-execution", Outcome: "pass", Subject: dispositionFixed, Digest: dispositionDigest, Check: dispositionCheck},
		}}
}

func sharedDispositions() []dispositionCheckCase {
	untested := validEvidence("invalid")
	untested.Receipts[0].Outcome = "not-tested"
	duplicate := validEvidence("duplicate")
	duplicate.DuplicateOf = strings.Repeat("b", 64)
	duplicate.Receipts = nil
	afterPromotion := validEvidence("invalid")
	afterPromotion.History = []string{"promoted"}
	return []dispositionCheckCase{
		{"promoted-with-valid-evidence", validEvidence("promoted")},
		{"invalid-when-test-not-tested", untested},
		{"duplicate-with-equivalence-fact", duplicate},
		{"promotion-refused-after-promotion", afterPromotion},
	}
}

func TestDispositionEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedDispositions() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := goldenFixture(t, dispositionFixtureDir, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEveryGoldenDispositionResponseParses(t *testing.T) {
	checkEveryGoldenResponse(t, dispositionFixtureDir, func(response []byte, id string) error {
		_, err := ParseDisposition(response, id)
		return err
	})
}

func TestDispositionAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedDispositions() {
		result, err := ParseDisposition(goldenFixture(t, dispositionFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if result.Status == "accepted" {
			if err := shared.request.admits(result); err != nil {
				t.Errorf("%s: not admitted: %v", shared.name, err)
			}
		}
	}
}

func TestDispositionRefusesBeforeExec(t *testing.T) {
	bad := func(edit func(*DispositionRequest)) DispositionRequest {
		request := validEvidence("promoted")
		edit(&request)
		return request
	}
	for name, request := range map[string]DispositionRequest{
		"unknown kind":          bad(func(r *DispositionRequest) { r.Kind = "fixture" }),
		"short digest":          bad(func(r *DispositionRequest) { r.ArtifactDigest = "abc" }),
		"unknown proposal":      bad(func(r *DispositionRequest) { r.Proposed = "merged" }),
		"missing scan":          bad(func(r *DispositionRequest) { r.Scan = "" }),
		"unknown receipt kind":  bad(func(r *DispositionRequest) { r.Receipts[0].Kind = "guess" }),
		"promotion not last":    bad(func(r *DispositionRequest) { r.History = []string{"promoted", "fixture-only"} }),
		"short receipt subject": bad(func(r *DispositionRequest) { r.Receipts[1].Subject = "abc" }),
	} {
		if _, err := request.Encode(); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
}

func TestDispositionDoesNotAdmitAnAcceptanceTheRequestDoesNotSupport(t *testing.T) {
	unproven := validEvidence("promoted")
	unproven.Receipts = unproven.Receipts[:1]
	flagged := validEvidence("promoted")
	flagged.Scan = "flagged"
	selfPromoted := validEvidence("promoted")
	selfPromoted.Actor = selfPromoted.Author
	for name, c := range map[string]struct {
		request  DispositionRequest
		response string
	}{
		"promotion without the fix receipt": {unproven, accepted("promoted", "")},
		"promotion of a flagged scan":       {flagged, accepted("promoted", "")},
		"promotion by the author":           {selfPromoted, accepted("promoted", "")},
		"invalid without its reason":        {untestedRequest(), accepted("invalid", "")},
		"duplicate without a digest":        {validEvidence("duplicate"), accepted("duplicate", "")},
	} {
		result, err := ParseDisposition([]byte(c.response), "ad-1")
		if err == nil {
			err = c.request.admits(result)
		}
		if err == nil {
			t.Errorf("%s was admitted", name)
		}
	}
}

func untestedRequest() DispositionRequest {
	request := validEvidence("invalid")
	request.Receipts[0].Outcome = "not-tested"
	return request
}

// accepted builds an accepted answer with the given disposition and reason line (empty for none).
func accepted(disposition, reason string) string {
	lines := "chronwarden/1\nrequest ad-1\nstatus accepted\ndisposition " + disposition + "\n"
	if reason != "" {
		lines += "reason " + reason + "\n"
	}
	return lines + "end\n"
}

func TestDispositionRejectsHostileFraming(t *testing.T) {
	good := accepted("invalid", "not-tested")
	for name, response := range map[string]string{
		"truncated before end":      strings.TrimSuffix(good, "end\n"),
		"wrong request id":          strings.Replace(good, "request ad-1", "request ad-2", 1),
		"unknown reason":            strings.Replace(good, "not-tested", "guessed", 1),
		"reason before disposition": "chronwarden/1\nrequest ad-1\nstatus accepted\nreason not-tested\ndisposition invalid\nend\n",
		"unknown rejection code":    "chronwarden/1\nrequest ad-1\nstatus rejected\ncode guessed\nend\n",
		"more than two relied":      strings.Replace(good, "end\n", strings.Repeat("relied pass "+dispositionFixed+"\n", 3)+"end\n", 1),
	} {
		if _, err := ParseDisposition([]byte(response), "ad-1"); err == nil {
			t.Errorf("%s was parsed", name)
		}
	}
}
