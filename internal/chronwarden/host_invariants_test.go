package chronwarden

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// echo makes the fake core print output and exit with code, however the request reads.
func echo(t *testing.T, output string, code int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "response")
	if err := os.WriteFile(path, []byte(output), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHRONWARDEN_FAKE", "echo")
	t.Setenv("CHRONWARDEN_FAKE_OUTPUT", path)
	t.Setenv("CHRONWARDEN_FAKE_EXIT", strconv.Itoa(code))
}

func decideWith(t *testing.T, review Review, body string) (Decision, error) {
	t.Helper()
	echo(t, "chronwarden/1\nrequest req-1\nstatus accepted\n"+body+"end\n", 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return Decide(ctx, os.Args[0], review)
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
		echo(t, "chronwarden/1\nrequest req-1\nstatus accepted\napprovable "+test.approvable+"\nend\n", 0)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		result, err := CheckSubject(ctx, os.Args[0], test.subject)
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
		"contested disproof clears a carried obligation": {review([]Finding{
			executedFinding("leak", "refutation", "high", "confirmed", "h2a", "leak-repro"),
			executedFinding("leak", "independent-test", "high", "disproven", "h2b", "leak-repro"),
		}, carried), "verdict escalate\ncontradiction leak\n"},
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
	reverified := review([]Finding{executedFinding("leak", "independent-test", "high", "disproven", "h2", "leak-repro")}, carried)
	if got, err := decideWith(t, reverified, "verdict approve\n"); err != nil || got.Verdict != "approve" {
		t.Errorf("re-executed disproof: %+v, %v", got, err)
	}
}

// Review of #1048, point 3: output past the bound is rejected even when the kept prefix is a valid response.
func TestStdoutOverflowIsRejectedEvenWhenThePrefixParses(t *testing.T) {
	retro := review(nil, nil)
	retro.Subject = validFixtures()["retrospective-not-approvable"]
	head, tail := "chronwarden/1\nrequest req-1\nstatus accepted\nverdict comment\n", "end\n"
	var body strings.Builder
	var ids []string
	for i := 0; len(head)+body.Len()+len(tail)+len("assumption a00000\n") <= maxResponseBytes; i++ {
		id := fmt.Sprintf("a%05d", i)
		ids = append(ids, id)
		body.WriteString("assumption " + id + "\n")
	}
	pad := maxResponseBytes - len(head) - body.Len() - len(tail)
	last := ids[len(ids)-1]
	ids[len(ids)-1] = last + strings.Repeat("z", pad)
	assumptions := strings.TrimSuffix(body.String(), last+"\n") + ids[len(ids)-1] + "\n"
	for _, id := range ids {
		retro.Findings = append(retro.Findings, Finding{ID: id, Role: "refutation", Severity: "low", Classification: "external-assumption"})
	}
	exact := head + assumptions + tail
	if len(exact) != maxResponseBytes {
		t.Fatalf("built %d bytes", len(exact))
	}
	echo(t, exact+"x", 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if got, err := Decide(ctx, os.Args[0], retro); err == nil {
		t.Fatalf("accepted a truncated response: verdict %s, %d assumptions", got.Verdict, len(got.Assumptions))
	}
	echo(t, exact, 0)
	if got, err := Decide(ctx, os.Args[0], retro); err != nil || len(got.Assumptions) != len(ids) {
		t.Fatalf("exactly at the bound: %d assumptions, %v", len(got.Assumptions), err)
	}
}
