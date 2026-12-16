package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// echo opens a fake core that prints output and exits with code, however the request reads.
func echo(t *testing.T, output string, code int) *Binary {
	t.Helper()
	path, binary := openFake(t)
	setFake(t, path, "behavior", "echo")
	setFake(t, path, "output", output)
	setFake(t, path, "exit", strconv.Itoa(code))
	return binary
}

func decideWith(t *testing.T, review Review, body string) (Decision, error) {
	t.Helper()
	binary := echo(t, "chronwarden/1\nrequest req-1\nstatus accepted\n"+decisionFor(review, body)+"end\n", 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return Decide(ctx, binary, review)
}

// Review of #1048, point 1: the encoder dropped fields the mode does not have, so the core never saw the contradiction.
func TestEncodeRefusesProvenanceTheModeDoesNotHave(t *testing.T) {
	delivery := standalone()
	delivery.Mode, delivery.PullRequest, delivery.Run, delivery.RunHead = "delivery", 0, "run-7", a
	retro := standalone()
	retro.Mode, retro.PullRequest = "retrospective", 0
	for name, subject := range map[string]Subject{
		"standalone with run":         func() Subject { s := standalone(); s.Run = "run-7"; return s }(),
		"standalone with run head":    func() Subject { s := standalone(); s.RunHead = a; return s }(),
		"delivery with pull request":  func() Subject { s := delivery; s.PullRequest = 142; return s }(),
		"retrospective with run":      func() Subject { s := retro; s.Run = "run-7"; return s }(),
		"retrospective with run head": func() Subject { s := retro; s.RunHead = a; return s }(),
		"retrospective with pull":     func() Subject { s := retro; s.PullRequest = 142; return s }(),
	} {
		if _, err := subject.Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}

// Review of #1048, point 2: a well-framed response must also agree with what the request allows.
func TestCheckSubjectRejectsApprovabilityTheModeForbids(t *testing.T) {
	retro := standalone()
	retro.Mode, retro.PullRequest = "retrospective", 0
	for name, test := range map[string]struct {
		subject    Subject
		approvable string
	}{
		"approvable retrospective":        {retro, "yes"},
		"unapprovable current standalone": {standalone(), "no"},
	} {
		binary := echo(t, "chronwarden/1\nrequest req-1\nstatus accepted\napprovable "+test.approvable+"\nend\n", 0)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		result, err := CheckSubject(ctx, binary, test.subject)
		cancel()
		if err == nil {
			t.Errorf("%s: accepted %+v", name, result)
		}
	}
}

// Review of #1049, point 2: Decide must reject a verdict the request makes impossible.
func TestDecideRejectsVerdictsTheRequestForbids(t *testing.T) {
	retro := review(nil, nil)
	retro.Subject = validFixtures()["retrospective-not-approvable"]
	missing := review(nil, nil)
	missing.CompletedRoles = []string{"code-reviewer"}
	race := []Finding{executedFinding("race", "refutation", "high", "confirmed", "r1", "race-repro")}
	carried := []Finding{{ID: "leak", Role: "code-reviewer", Severity: "high", Classification: "unverified"}}
	boundCarried := []Finding{executedFinding("leak", "refutation", "high", "confirmed", "h1", "leak-repro")}
	for name, test := range map[string]struct {
		review Review
		body   string
	}{
		"approved retrospective":           {retro, "verdict approve\n"},
		"comment on an approvable subject": {review(nil, nil), "verdict comment\n"},
		"approve with a role missing":      {missing, "verdict approve\n"},
		"wrong missing role":               {missing, "verdict inconclusive\nmissing-role specialist\n"},
		"missing role that completed":      {review(nil, nil), "verdict inconclusive\nmissing-role refutation\n"},
		"blocker the request never sent":   {review(race, nil), "verdict request-changes\nblocking ghost\n"},
		"contradiction never sent":         {review(race, nil), "verdict escalate\ncontradiction ghost\n"},
		"assumption never sent":            {retro, "verdict comment\nassumption ghost\n"},
		"carried blocker silently dropped": {review(nil, carried), "verdict approve\n"},
		"unbound carried blocker plus matching disproof": {review([]Finding{
			executedFinding("leak", "independent-test", "high", "disproven", "h2", "any-check"),
		}, carried), "verdict approve\n"},
		"contested disproof clears a carried obligation": {review([]Finding{
			executedFinding("leak", "refutation", "high", "confirmed", "h2a", "leak-repro"),
			executedFinding("leak", "independent-test", "high", "disproven", "h2b", "leak-repro"),
		}, boundCarried), "verdict escalate\ncontradiction leak\n"},
	} {
		if got, err := decideWith(t, test.review, test.body); err == nil {
			t.Errorf("%s: accepted %+v", name, got)
		}
	}
	wrongCheck := review([]Finding{executedFinding("leak", "independent-test", "high", "disproven", "h2", "unit-tests")},
		[]Finding{executedFinding("leak", "refutation", "high", "confirmed", "h1", "leak-repro")})
	if got, err := decideWith(t, wrongCheck, "verdict approve\n"); err == nil {
		t.Errorf("a disproof of another check cleared a carried obligation: %+v", got)
	}
	reverified := review([]Finding{executedFinding("leak", "independent-test", "high", "disproven", "h2", "leak-repro")}, boundCarried)
	reverified.Executions = []ExecutionEvidence{{"leak", a, "passed", "h2", "leak-repro"}}
	cleared := "verdict approve\nevidence execution leak " + a + " passed h2 leak-repro\nclass leak leak-repro disproven execution\n" +
		"cleared-obligation leak leak independent-test leak-repro h2\n"
	if got, err := decideWith(t, reverified, cleared); err != nil || got.Verdict != "approve" {
		t.Errorf("re-executed disproof: %+v, %v", got, err)
	}
	// The same clearance on a receipt the request never sent is refused.
	phantom := review([]Finding{executedFinding("leak", "independent-test", "high", "disproven", "h2", "leak-repro")}, boundCarried)
	if got, err := decideWith(t, phantom, cleared); err == nil {
		t.Errorf("a clearance on a receipt the request never sent was admitted: %+v", got)
	}
}

// Review of #1048, point 3: output past the bound is rejected even when the kept prefix is a valid response.
func TestStdoutOverflowIsRejectedEvenWhenThePrefixParses(t *testing.T) {
	retro := review(nil, nil)
	retro.Subject = validFixtures()["retrospective-not-approvable"]
	head, tail := "chronwarden/1\nrequest req-1\nstatus accepted\n"+decisionFor(retro, "verdict comment\n"), "end\n"
	// The request bound admits fewer findings than a full response lists, so
	// each long id is listed three times, and short assumption-only ids fill the rest.
	assumptionLine := len("assumption \n")
	perShared := len("blocking \ncontradiction \n") + assumptionLine + 3*maxTokenLength
	room := maxResponseBytes - len(head) - len(tail)
	var shared, extra []string
	for room >= perShared+assumptionLine+6 {
		shared = append(shared, fmt.Sprintf("a%05d", len(shared))+strings.Repeat("z", maxTokenLength-6))
		room -= perShared
	}
	for room > 0 {
		length := min(maxTokenLength, room-assumptionLine)
		if rest := room - assumptionLine - length; rest > 0 && rest < assumptionLine+6 {
			length -= assumptionLine + 6
		}
		extra = append(extra, fmt.Sprintf("b%05d", len(extra))+strings.Repeat("z", length-6))
		room -= assumptionLine + length
	}
	var body strings.Builder
	for _, key := range []string{"blocking", "contradiction"} {
		for _, id := range shared {
			body.WriteString(key + " " + id + "\n")
		}
	}
	for _, id := range slices.Concat(shared, extra) {
		body.WriteString("assumption " + id + "\n")
		retro.Findings = append(retro.Findings, Finding{ID: id, Role: "refutation", Severity: "low", Classification: "external-assumption", Origin: "review-role"})
	}
	exact := head + body.String() + tail
	if len(exact) != maxResponseBytes {
		t.Fatalf("built %d bytes", len(exact))
	}
	overflowing := echo(t, exact+"x", 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if got, err := Decide(ctx, overflowing, retro); err == nil {
		t.Fatalf("accepted a truncated response: verdict %s, %d assumptions", got.Verdict, len(got.Assumptions))
	}
	if got, err := Decide(ctx, echo(t, exact, 0), retro); err != nil || len(got.Assumptions) != len(retro.Findings) {
		t.Fatalf("exactly at the bound: %d assumptions, %v", len(got.Assumptions), err)
	}
}

// reviewOfSize builds a review whose request encodes to exactly size bytes, padding with findings.
func reviewOfSize(t *testing.T, size int) Review {
	t.Helper()
	sized := review(nil, nil)
	base, err := sized.Encode()
	if err != nil {
		t.Fatal(err)
	}
	finding := func(id string) Finding {
		return Finding{ID: id, Role: "refutation", Severity: "low", Classification: "no-counterexample-found", Origin: "review-role"}
	}
	tokens, err := finding("f00000").tokens(false)
	if err != nil {
		t.Fatal(err)
	}
	lineLength := len("finding " + strings.Join(tokens, " ") + "\n")
	count, pad := (size-len(base))/lineLength, (size-len(base))%lineLength
	for i := range count {
		sized.Findings = append(sized.Findings, finding(fmt.Sprintf("f%05d", i)))
	}
	sized.Findings[count-1].ID += strings.Repeat("p", pad)
	return sized
}

// Review of #1053, point 3: the core accepts at most 64 KiB, so a larger
// request is refused while encoding, before anything spawns.
func TestEncodeEnforcesTheRequestBound(t *testing.T) {
	exact, err := reviewOfSize(t, maxRequestBytes).Encode()
	if err != nil || len(exact) != maxRequestBytes {
		t.Fatalf("exactly at the bound: %d bytes, %v", len(exact), err)
	}
	over := reviewOfSize(t, maxRequestBytes+1)
	if data, err := over.Encode(); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("one byte past the bound: %d bytes, %v", len(data), err)
	}
	path, binary := openFake(t)
	setFake(t, path, "behavior", "accepted")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Decide(ctx, binary, over); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("Decide: %v", err)
	}
	if ran(path) {
		t.Fatal("an oversized request reached the core")
	}
}

// A carried obligation that names two protected checks stays blocking until both are re-executed and disproven, and a
// head finding that contests it keeps it blocking even when every check is re-run (the core escalates, listing it as both
// blocking and contradicted). The host refuses any decision that clears it sooner.
func TestDecideKeepsABoundObligationBlockingUntilEveryCheckIsReRunAndNothingContestsIt(t *testing.T) {
	carried := []Finding{
		executedFinding("leak", "refutation", "high", "confirmed", "h1", "leak-repro"),
		executedFinding("leak", "refutation", "high", "confirmed", "h1b", "leak-other"),
	}
	disproof := func(handle, check string) Finding {
		return executedFinding("leak", "independent-test", "high", "disproven", handle, check)
	}
	oneOfTwo := review([]Finding{disproof("h2", "leak-repro")}, carried)
	if got, err := decideWith(t, oneOfTwo, "verdict approve\n"); err == nil {
		t.Errorf("one re-run check of two cleared a carried obligation: %+v", got)
	}
	both := review([]Finding{disproof("h2", "leak-repro"), disproof("h3", "leak-other")}, carried)
	both.Executions = []ExecutionEvidence{{"leak", a, "passed", "h2", "leak-repro"}, {"leak", a, "passed", "h3", "leak-other"}}
	cleared := "verdict approve\nevidence execution leak " + a + " passed h2 leak-repro\nevidence execution leak " + a +
		" passed h3 leak-other\nclass leak leak-repro disproven execution\nclass leak leak-other disproven execution\n" +
		"cleared-obligation leak leak independent-test leak-repro h2\n"
	if got, err := decideWith(t, both, cleared); err != nil || got.Verdict != "approve" {
		t.Errorf("every bound check re-run and disproven must clear: %+v, %v", got, err)
	}
	failedRun := slices.Clone(both.Executions)
	failedRun[0].Result = "failed"
	both.Executions = failedRun
	failedBody := strings.Replace(cleared, "leak "+a+" passed h2 leak-repro", "leak "+a+" failed h2 leak-repro", 1)
	if got, err := decideWith(t, both, failedBody); err == nil {
		t.Errorf("a clearance on a failed execution was admitted: %+v", got)
	}
	contested := review([]Finding{disproof("h2", "leak-repro"), disproof("h3", "leak-other"),
		executedFinding("leak", "refutation", "high", "confirmed", "h4", "leak-repro")}, carried)
	if got, err := decideWith(t, contested, "verdict approve\n"); err == nil {
		t.Errorf("a contested obligation was cleared: %+v", got)
	}
	if got, err := decideWith(t, contested, "verdict escalate\nblocking leak\ncontradiction leak\n"); err != nil || got.Verdict != "escalate" {
		t.Errorf("the contested obligation must escalate while blocking: %+v, %v", got, err)
	}
}

// Review of #1156: the decision must echo the request's gaps and human decisions exactly, not merely as many of them.
func TestDecideRefusesAnEchoOfOtherGapsOrHumanDecisions(t *testing.T) {
	sent := review(nil, nil)
	sent.Gaps = []Gap{{"missing-test", "pkg/a.go"}}
	sent.HumanDecisions = []HumanDecision{{"d1", "alice", "defer"}}
	exact := "verdict inconclusive\ngap missing-test pkg/a.go\nhuman-decision d1 alice defer\n"
	if got, err := decideWith(t, sent, exact); err != nil || got.Verdict != "inconclusive" {
		t.Fatalf("the exact echo was refused: %+v, %v", got, err)
	}
	for name, body := range map[string]string{
		"a different gap":            "verdict inconclusive\ngap missing-test pkg/other.go\nhuman-decision d1 alice defer\n",
		"a different human decision": "verdict inconclusive\ngap missing-test pkg/a.go\nhuman-decision d2 alice defer\n",
		"another decision actor":     "verdict inconclusive\ngap missing-test pkg/a.go\nhuman-decision d1 bob defer\n",
	} {
		if got, err := decideWith(t, sent, body); err == nil {
			t.Errorf("%s: admitted %+v", name, got)
		}
	}
}
