package chronwarden

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const decideFixtureDir = "testdata/fixtures/review-decide"

var allRoles = []string{"code-reviewer", "refutation", "independent-test"}

func review(findings, carried []Finding) Review {
	return Review{Subject: standalone(), RequiredRoles: allRoles, CompletedRoles: allRoles,
		UnknownBlocksAt: "high", DefectBlocksAt: "medium", Findings: findings, Carried: carried}
}

func executedFinding(id, role, severity, class, receipt, check string) Finding {
	return Finding{ID: id, Role: role, Severity: severity, Classification: class, EvidenceKind: "execution", Receipt: receipt,
		Check: check}
}

// validReviews are the shared review-decide fixtures the Go encoder can produce.
func validReviews() map[string]Review {
	retro := review([]Finding{
		executedFinding("race", "refutation", "high", "confirmed", "r", "race-repro"),
		{ID: "api", Role: "refutation", Severity: "medium", Classification: "external-assumption"},
	}, nil)
	retro.Subject = validFixtures()["retrospective-not-approvable"]
	missing := review(nil, nil)
	missing.CompletedRoles = []string{"code-reviewer"}
	none := review(nil, nil)
	none.RequiredRoles, none.CompletedRoles = nil, nil
	stale := review(nil, nil)
	stale.Subject = validFixtures()["stale-head"]
	carried := []Finding{executedFinding("race", "refutation", "critical", "confirmed", "h1", "race-repro")}
	twoChecks := []Finding{
		executedFinding("race", "refutation", "critical", "confirmed", "h1a", "race-repro"),
		executedFinding("race", "code-reviewer", "high", "confirmed", "h1b", "lease-test"),
	}
	raised := review(nil, []Finding{{ID: "leak", Role: "code-reviewer", Severity: "high", Classification: "unverified"}})
	raised.UnknownBlocksAt = "critical"
	lowDefect := review([]Finding{executedFinding("typo", "refutation", "low", "confirmed", "r1", "typo-repro")}, nil)
	lowDefect.DefectBlocksAt = "low"
	return map[string]Review{
		"clean-approve": review([]Finding{{ID: "n1", Role: "refutation", Severity: "low",
			Classification: "no-counterexample-found"}}, nil),
		"confirmed-race-blocks": review([]Finding{
			executedFinding("race", "refutation", "high", "confirmed", "r1", "race-repro"),
			{ID: "race", Role: "code-reviewer", Severity: "high", Classification: "unverified"},
		}, nil),
		"carried-blocker-survives": review([]Finding{{ID: "race", Role: "code-reviewer", Severity: "low",
			Classification: "disproven", EvidenceKind: "static-proof", Receipt: "p"}}, carried),
		"carried-blocker-reverified": review([]Finding{
			executedFinding("race", "independent-test", "high", "disproven", "h2", "race-repro")}, carried),
		"contradiction-escalates": review([]Finding{
			executedFinding("clamp", "code-reviewer", "medium", "confirmed", "a", "clamp-repro"),
			executedFinding("clamp", "refutation", "medium", "disproven", "b", "clamp-repro"),
		}, nil),
		"missing-role-inconclusive":                    missing,
		"carried-obligation-survives-raised-threshold": raised,
		"carried-stale-disproof-still-blocks": review(nil, []Finding{
			executedFinding("race", "independent-test", "high", "disproven", "h2b", "race-repro")}),
		"carried-contradiction-still-blocks": review([]Finding{
			executedFinding("race", "refutation", "high", "confirmed", "h2a", "race-repro"),
			executedFinding("race", "independent-test", "high", "disproven", "h2b", "race-repro"),
		}, carried),
		"carried-cleared-by-optional-specialist": review([]Finding{
			executedFinding("race", "specialist", "high", "disproven", "s1", "race-repro")}, carried),
		"carried-wrong-check-still-blocks": review([]Finding{
			executedFinding("race", "independent-test", "high", "disproven", "h2", "unit-tests")}, carried),
		"carried-disproof-binds-no-check": review([]Finding{
			executedFinding("leak", "independent-test", "high", "disproven", "h3", "any-check")}, []Finding{
			{ID: "leak", Role: "code-reviewer", Severity: "high", Classification: "unverified"},
			executedFinding("leak", "independent-test", "high", "disproven", "h2", "any-check"),
		}),
		"carried-every-check-disproven-clears": review([]Finding{
			executedFinding("race", "independent-test", "high", "disproven", "h2a", "race-repro"),
			executedFinding("race", "specialist", "high", "disproven", "h2b", "lease-test"),
		}, twoChecks),
		"carried-one-check-of-two-still-blocks": review([]Finding{
			executedFinding("race", "independent-test", "high", "disproven", "h2", "race-repro")}, twoChecks),
		"carried-partial-contradiction-escalates": review([]Finding{
			executedFinding("race", "refutation", "high", "confirmed", "h2a", "race-repro"),
			executedFinding("race", "independent-test", "high", "disproven", "h2b", "race-repro"),
		}, twoChecks),
		"carried-unbound-obligation-still-blocks": review([]Finding{
			executedFinding("leak", "independent-test", "high", "disproven", "h2", "any-check")}, []Finding{
			{ID: "leak", Role: "code-reviewer", Severity: "high", Classification: "unverified"}}),
		"carried-unrelated-disproof-not-contested": review([]Finding{
			{ID: "race", Role: "code-reviewer", Severity: "high", Classification: "proven", EvidenceKind: "static-proof",
				Receipt: "p"},
			executedFinding("race", "specialist", "high", "disproven", "h2", "unit-tests"),
		}, carried),
		"confirmed-low-blocks-at-low": lowDefect,
		"retrospective-comments":      retro,
		"no-required-roles":           none,
		"stale-subject-rejected":      stale,
	}
}

func TestReviewEncodeProducesTheSharedFixtureRequests(t *testing.T) {
	for name, review := range validReviews() {
		got, err := review.Encode()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want, err := os.ReadFile(filepath.Join(decideFixtureDir, name+".request"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nfixture\n%s", name, got, want)
		}
	}
}

func TestReviewEncodeRefusesMalformedFindings(t *testing.T) {
	for name, finding := range map[string]Finding{
		"kind without receipt": {ID: "x", Role: "refutation", Severity: "high", Classification: "confirmed", EvidenceKind: "execution"},
		"receipt without kind": {ID: "x", Role: "refutation", Severity: "high", Classification: "confirmed", Receipt: "r"},
		"injected id":          {ID: "x high\nfinding y", Role: "refutation", Severity: "high", Classification: "confirmed"},
		"missing role":         {ID: "x", Severity: "high", Classification: "confirmed"},
		"unknown role":         {ID: "x", Role: "oracle", Severity: "high", Classification: "confirmed"},
		"reserved id":          {ID: "-", Role: "refutation", Severity: "high", Classification: "confirmed"},
		"execution without check": {ID: "x", Role: "refutation", Severity: "high", Classification: "confirmed",
			EvidenceKind: "execution", Receipt: "r1"},
		"static proof with check": {ID: "x", Role: "refutation", Severity: "high", Classification: "proven",
			EvidenceKind: "static-proof", Receipt: "p1", Check: "race-repro"},
		"check without evidence": {ID: "x", Role: "refutation", Severity: "high", Classification: "unverified", Check: "c"},
	} {
		if _, err := review([]Finding{finding}, nil).Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	for _, list := range [][]string{{"code-reviewer,specialist"}, {"-"}, {""}} {
		bad := review(nil, nil)
		bad.CompletedRoles = list
		if _, err := bad.Encode(); err == nil {
			t.Errorf("role list %q encoded", list)
		}
	}
}

func TestEveryDecisionFixtureParses(t *testing.T) {
	responses, err := filepath.Glob(filepath.Join(decideFixtureDir, "*.response"))
	if err != nil {
		t.Fatal(err)
	}
	if len(responses) < 30 {
		t.Fatalf("found %d fixture responses", len(responses))
	}
	for _, path := range responses {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseDecision(data, "req-1"); err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
		}
	}
	data, err := os.ReadFile(filepath.Join(decideFixtureDir, "retrospective-comments.response"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDecision(data, "req-1")
	if err != nil || got.Verdict != "comment" || !slices.Equal(got.Blocking, []string{"race"}) ||
		!slices.Equal(got.Assumptions, []string{"api"}) {
		t.Errorf("retrospective: %+v, %v", got, err)
	}
}

func TestParseDecisionFailsClosed(t *testing.T) {
	head := "chronwarden/1\nrequest req-1\nstatus accepted\n"
	for name, body := range map[string]string{
		"no verdict":                    "",
		"unknown verdict":               "verdict merge\n",
		"verdict not first":             "blocking a\nverdict approve\n",
		"groups out of order":           "verdict request-changes\nassumption a\nblocking b\n",
		"unknown key":                   "verdict approve\napprovable yes\n",
		"blank value":                   "verdict approve\nblocking \n",
		"code on accept":                "verdict approve\ncode x\n",
		"approve with blocker":          "verdict approve\nblocking x\n",
		"approve with contradiction":    "verdict approve\ncontradiction x\n",
		"approve with missing role":     "verdict approve\nmissing-role refutation\n",
		"unknown missing role":          "verdict inconclusive\nmissing-role oracle\n",
		"unsorted ids":                  "verdict request-changes\nblocking b\nblocking a\n",
		"duplicate ids":                 "verdict request-changes\nblocking a\nblocking a\n",
		"roles out of core order":       "verdict inconclusive\nmissing-role independent-test\nmissing-role refutation\n",
		"inconclusive without role":     "verdict inconclusive\n",
		"escalate without conflict":     "verdict escalate\n",
		"changes without blocker":       "verdict request-changes\n",
		"contested carry not escalated": "verdict request-changes\nblocking a\ncontradiction a\n",
		"escalate with plain blocker":   "verdict escalate\nblocking a\ncontradiction b\n",
	} {
		if got, err := ParseDecision([]byte(head+body+"end\n"), "req-1"); err == nil {
			t.Errorf("%s: parsed %+v", name, got)
		}
	}
	if got, err := ParseDecision([]byte(head+"verdict inconclusive\nassumption external-api\nend\n"), "req-1"); err != nil || !slices.Equal(got.Assumptions, []string{"external-api"}) {
		t.Errorf("assumption-only inconclusive: %+v, %v", got, err)
	}
	if got, err := ParseDecision([]byte(strings.Replace(head, "req-1", "-", 1)+"verdict approve\nend\n"), "req-1"); err == nil {
		t.Errorf("unvalidated id accepted: %+v", got)
	}
}
