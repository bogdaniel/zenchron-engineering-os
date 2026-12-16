package chronwarden

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const decideFixtureDir = "testdata/fixtures/review-decide"

var allRoles = []string{"code-reviewer", "refutation", "independent-test"}

// policyDigest is the digest of the policy record (1, high, medium, the three roles, no independence, guard off).
const policyDigest = "d4a94ce69bf13855b08688b768c6de35911b1b0debf16700a11338c58f7707d2"

func defaultPolicy() Policy {
	return Policy{Schema: "1", MutationGuard: "off", SHA256: policyDigest, PinnedSHA256: policyDigest}
}

func defaultReviewers() []RoleIdentity {
	return []RoleIdentity{{"code-reviewer", Actor{ID: "code-reviewer-app", Kind: "agent"}},
		{"refutation", Actor{ID: "refutation-app", Kind: "agent"}},
		{"independent-test", Actor{ID: "independent-test-app", Kind: "agent"}}}
}

// review builds a standalone review with the default policy and identities. A finding without an origin is a
// review-role finding and a carried one is carried lineage, the shapes the shared fixtures use.
func review(findings, carried []Finding) Review {
	withOrigin := func(list []Finding, origin string) []Finding {
		out := slices.Clone(list)
		for i := range out {
			if out[i].Origin == "" {
				out[i].Origin = origin
			}
		}
		return out
	}
	return Review{Subject: standalone(), RequiredRoles: allRoles, CompletedRoles: allRoles,
		UnknownBlocksAt: "high", DefectBlocksAt: "medium", Policy: defaultPolicy(),
		Findings: withOrigin(findings, "review-role"), Carried: withOrigin(carried, "carried-lineage"),
		Producer: &Actor{ID: "producer-app", Kind: "agent", DelegatedBy: "owner"}, Reviewers: defaultReviewers()}
}

func executedFinding(id, role, severity, class, receipt, check string) Finding {
	return Finding{ID: id, Role: role, Severity: severity, Classification: class, EvidenceKind: "execution", Receipt: receipt,
		Check: check}
}

// echoLines are the subject, policy and identity lines every accepted decision echoes for this review.
func echoLines(review Review) string {
	lines := []string{"subject " + strings.Join([]string{review.Repository, review.Target, review.Head, review.Base,
		review.MergeBase, review.Tree}, " "), "policy " + review.Policy.Schema + " " + review.Policy.PinnedSHA256}
	if producer := review.Producer; producer != nil {
		lines = append(lines, "producer "+producer.ID+" "+producer.Kind+" "+dashIfEmpty(producer.DelegatedBy))
	}
	for _, reviewer := range review.Reviewers {
		lines = append(lines, "reviewer "+reviewer.Role+" "+reviewer.ID+" "+reviewer.Kind+" "+dashIfEmpty(reviewer.DelegatedBy))
	}
	return strings.Join(lines, "\n") + "\n"
}

// decisionFor wraps a decision body ("verdict …" first) with the echo lines the core writes after the verdict.
func decisionFor(review Review, body string) string {
	verdict, rest, _ := strings.Cut(body, "\n")
	return verdict + "\n" + echoLines(review) + rest
}

// parseReviewRequest reads a shared request fixture back into a Review, so the encoder is held to every fixture the
// core accepts, whatever order the fixture wrote its lines in. It fails on a shape the Go model cannot express.
func parseReviewRequest(text string) (Review, error) {
	var review Review
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n")[1:] {
		key, value, _ := strings.Cut(line, " ")
		t := strings.Fields(value)
		dash := emptyIfDash
		need := func(n int) bool { return len(t) == n }
		switch {
		case key == "end":
		case key == "request" && need(1):
			review.Request = t[0]
		case key == "repository" && need(1):
			review.Repository = t[0]
		case key == "target" && need(1):
			review.Target = t[0]
		case key == "mode" && need(1):
			review.Mode = t[0]
		case key == "pull-request" && need(1):
			review.PullRequest, _ = strconv.ParseUint(t[0], 10, 64)
		case key == "run" && need(1):
			review.Run = t[0]
		case key == "run-head" && need(1):
			review.RunHead = t[0]
		case key == "head" && need(1):
			review.Head = t[0]
		case key == "base" && need(1):
			review.Base = t[0]
		case key == "merge-base" && need(1):
			review.MergeBase = t[0]
		case key == "tree" && need(1):
			review.Tree = t[0]
		case key == "observed-repository" && need(1):
			review.ObservedRepository = t[0]
		case key == "observed-target" && need(1):
			review.ObservedTarget = t[0]
		case key == "observed-head" && need(1):
			review.ObservedHead = t[0]
		case key == "observed-base" && need(1):
			review.ObservedBase = t[0]
		case key == "observed-merge-base" && need(1):
			review.ObservedMergeBase = t[0]
		case key == "observed-tree" && need(1):
			review.ObservedTree = t[0]
		case key == "required-roles" && need(1):
			review.RequiredRoles = splitList(t[0])
		case key == "completed-roles" && need(1):
			review.CompletedRoles = splitList(t[0])
		case key == "unknown-blocks-at" && need(1):
			review.UnknownBlocksAt = t[0]
		case key == "defect-blocks-at" && need(1):
			review.DefectBlocksAt = t[0]
		case key == "as-of" && need(1):
			review.AsOf = t[0]
		case key == "assumption-blocks-at" && need(1):
			review.AssumptionBlocksAt = t[0]
		case key == "policy-schema" && need(1):
			review.Policy.Schema = t[0]
		case key == "policy-independence" && need(1):
			review.Policy.Independence = splitList(t[0])
		case key == "policy-mutation-guard" && need(1):
			review.Policy.MutationGuard = t[0]
		case key == "policy-sha256" && need(1):
			review.Policy.SHA256 = t[0]
		case key == "pinned-policy-sha256" && need(1):
			review.Policy.PinnedSHA256 = t[0]
		case key == "assumption" && need(9):
			text := make([]string, 4)
			for i, raw := range []string{t[5], t[6], t[7], t[8]} {
				decoded, err := url.PathUnescape(raw)
				if err != nil {
					return Review{}, err
				}
				text[i] = decoded
			}
			review.Assumptions = append(review.Assumptions, Assumption{t[0], t[1], t[2], t[3], t[4], text[0], text[1], text[2], text[3]})
		case (key == "finding" || key == "carried") && need(8):
			finding := Finding{t[0], t[1], t[2], t[3], dash(t[4]), dash(t[5]), dash(t[6]), t[7]}
			if key == "finding" {
				review.Findings = append(review.Findings, finding)
			} else {
				review.Carried = append(review.Carried, finding)
			}
		case key == "classify" && need(3):
			review.Claims = append(review.Claims, Claim{t[0], dash(t[1]), dash(t[2])})
		case key == "execution" && need(5):
			review.Executions = append(review.Executions, ExecutionEvidence{t[0], t[1], t[2], t[3], t[4]})
		case key == "proof" && need(3):
			review.Proofs = append(review.Proofs, ProofEvidence{t[0], t[1], t[2]})
		case key == "observation" && need(6):
			review.Observations = append(review.Observations, ObservationEvidence{t[0], t[1], t[2], t[3], t[4], t[5]})
		case key == "origin" && need(4):
			review.Origins = append(review.Origins, OriginEvidence{t[0], t[1], t[2], t[3]})
		case key == "gap" && need(2):
			review.Gaps = append(review.Gaps, Gap{t[0], dash(t[1])})
		case key == "human-decision" && need(3):
			review.HumanDecisions = append(review.HumanDecisions, HumanDecision{t[0], t[1], t[2]})
		case key == "producer" && need(3):
			review.Producer = &Actor{t[0], t[1], dash(t[2])}
		case key == "reviewer" && need(4):
			review.Reviewers = append(review.Reviewers, RoleIdentity{t[0], Actor{t[1], t[2], dash(t[3])}})
		default:
			return Review{}, os.ErrInvalid
		}
	}
	return review, nil
}

func splitList(value string) []string {
	if value == "-" {
		return nil
	}
	return strings.Split(value, ",")
}

func sortedLines(data string) []string {
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	slices.Sort(lines)
	return lines
}

// fixtures returns every request fixture with its parsed Review (nil when the Go model cannot express it) and the
// core's response.
type decideFixture struct {
	name, request, response string
	review                  *Review
}

func decideFixtures(t *testing.T) []decideFixture {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(decideFixtureDir, "*.request"))
	if err != nil || len(paths) < 100 {
		t.Fatalf("found %d request fixtures, %v", len(paths), err)
	}
	var out []decideFixture
	for _, path := range paths {
		request, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		response, err := os.ReadFile(strings.TrimSuffix(path, ".request") + ".response")
		if err != nil {
			t.Fatal(err)
		}
		fixture := decideFixture{name: strings.TrimSuffix(filepath.Base(path), ".request"), request: string(request), response: string(response)}
		if parsed, err := parseReviewRequest(fixture.request); err == nil {
			fixture.review = &parsed
		}
		out = append(out, fixture)
	}
	return out
}

func TestReviewEncodeReproducesEveryFixtureTheCoreAccepts(t *testing.T) {
	accepted := 0
	for _, fixture := range decideFixtures(t) {
		isAccepted := strings.Contains(fixture.response, "\nstatus accepted\n")
		if fixture.review == nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the Go model cannot express it", fixture.name)
			}
			continue
		}
		got, err := fixture.review.Encode()
		if err != nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the encoder refuses: %v", fixture.name, err)
			}
			continue // a request the host-side encoder refuses before the core does
		}
		if !slices.Equal(sortedLines(string(got)), sortedLines(fixture.request)) {
			t.Errorf("%s: encoded\n%s\nfixture\n%s", fixture.name, got, fixture.request)
		}
		if isAccepted {
			accepted++
		}
	}
	if accepted < 55 {
		t.Fatalf("only %d accepted fixtures were round-tripped", accepted)
	}
}

// The canonical order is pinned byte for byte by one fixture that is written in it.
func TestReviewEncodeCanonicalOrder(t *testing.T) {
	carried := []Finding{executedFinding("race", "refutation", "critical", "confirmed", "h1", "race-repro")}
	built := review([]Finding{{ID: "race", Role: "code-reviewer", Severity: "low", Classification: "disproven",
		EvidenceKind: "static-proof", Receipt: "p"}}, carried)
	built.Producer = &Actor{ID: "producer-app", Kind: "agent", DelegatedBy: "owner"}
	built.Reviewers = []RoleIdentity{{"code-reviewer", Actor{ID: "code-reviewer-app", Kind: "agent"}},
		{"refutation", Actor{ID: "refutation-app", Kind: "agent"}}, {"independent-test", Actor{ID: "independent-test-app", Kind: "agent"}}}
	built.ObservedMergeBase, built.ObservedTree = n, c
	got, err := built.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(decideFixtureDir, "carried-blocker-survives.request"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("encoded\n%s\nfixture\n%s\n%v", got, want, err)
	}
}

func TestEveryDecisionFixtureParsesAndIsAdmitted(t *testing.T) {
	admitted := 0
	for _, fixture := range decideFixtures(t) {
		decision, err := ParseDecision([]byte(fixture.response), strings.Fields(strings.Split(fixture.response, "\n")[1])[1])
		if err != nil {
			t.Errorf("%s: %v", fixture.name, err)
			continue
		}
		if decision.Status != "accepted" || fixture.review == nil {
			continue
		}
		if err := fixture.review.admits(decision); err != nil {
			t.Errorf("%s: %v", fixture.name, err)
			continue
		}
		admitted++
	}
	if admitted < 55 {
		t.Fatalf("only %d decisions were admitted against their requests", admitted)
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
		"carried lineage on a finding": {ID: "x", Role: "refutation", Severity: "high", Classification: "unverified",
			Origin: "carried-lineage"},
		"unknown origin": {ID: "x", Role: "refutation", Severity: "high", Classification: "unverified", Origin: "host-generated"},
	} {
		built := review(nil, nil)
		built.Findings = []Finding{finding}
		if finding.Origin == "" && name != "reserved id" {
			built.Findings[0].Origin = "review-role"
		}
		if _, err := built.Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	// No origin is ever inferred: a legacy seven-field finding or carried record is refused, not defaulted.
	for _, group := range []string{"finding", "carried"} {
		legacy := review(nil, nil)
		record := []Finding{{ID: "x", Role: "refutation", Severity: "high", Classification: "unverified"}}
		if group == "finding" {
			legacy.Findings = record
		} else {
			legacy.Carried = record
		}
		if _, err := legacy.Encode(); err == nil {
			t.Errorf("an origin-less %s encoded", group)
		}
	}
	carried := review(nil, []Finding{{ID: "x", Role: "refutation", Severity: "high", Classification: "unverified", Origin: "review-role"}})
	if _, err := carried.Encode(); err == nil {
		t.Error("a carried record with a role origin encoded")
	}
	for _, list := range [][]string{{"code-reviewer,specialist"}, {"-"}, {""}} {
		bad := review(nil, nil)
		bad.CompletedRoles = list
		if _, err := bad.Encode(); err == nil {
			t.Errorf("role list %q encoded", list)
		}
	}
}

func TestReviewEncodeRefusesMalformedContext(t *testing.T) {
	for name, change := range map[string]func(*Review){
		"no mutation guard":               func(r *Review) { r.Policy.MutationGuard = "" },
		"a policy digest with a space":    func(r *Review) { r.Policy.SHA256 = "a b" },
		"a duplicate human decision":      func(r *Review) { r.HumanDecisions = []HumanDecision{{"d", "h", "approve"}, {"d", "h", "reject"}} },
		"an unknown human decision":       func(r *Review) { r.HumanDecisions = []HumanDecision{{"d", "h", "waive"}} },
		"a producer delegating to itself": func(r *Review) { r.Producer = &Actor{ID: "p", Kind: "agent", DelegatedBy: "p"} },
		"an identity of unknown kind":     func(r *Review) { r.Producer = &Actor{ID: "p", Kind: "robot"} },
		"two reviewers for one role":      func(r *Review) { r.Reviewers = append(r.Reviewers, r.Reviewers[0]) },
		"a reviewer of an unknown role":   func(r *Review) { r.Reviewers = []RoleIdentity{{"oracle", Actor{ID: "o", Kind: "app"}}} },
		"an assumption without a date": func(r *Review) {
			r.Assumptions = []Assumption{{"a", "code-reviewer", "high", "1", "soon", "x", "y", "z", "w"}}
		},
		"an assumption with a multi-line source": func(r *Review) {
			r.Assumptions = []Assumption{{"a", "code-reviewer", "high", "1", "2027-06-01", "x", "y\nz", "r", "w"}}
		},
		"an assumption with no consequence": func(r *Review) {
			r.Assumptions = []Assumption{{"a", "code-reviewer", "high", "1", "2027-06-01", "x", "y", "r", ""}}
		},
		"a gap with a space in its path": func(r *Review) { r.Gaps = []Gap{{"diff_omitted", "a b"}} },
	} {
		built := review(nil, nil)
		built.AsOf, built.AssumptionBlocksAt = "2026-12-15", "none"
		change(&built)
		if _, err := built.Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	built := review(nil, nil)
	built.AsOf, built.AssumptionBlocksAt = "2026-12-15", "none"
	built.Assumptions = []Assumption{{"risk", "code-reviewer", "high", "1", "2027-06-01", "api/retry.go",
		"https://provider.example/retries v2", "v2", "A retried charge\nis billed twice."}}
	got, err := built.Encode()
	if err != nil || !strings.Contains(string(got), "https://provider.example/retries%20v2 v2 A%20retried%20charge%0Ais%20billed%20twice.") {
		t.Fatalf("assumption text is percent-encoded: %v\n%s", err, got)
	}
}

func TestParseDecisionFailsClosed(t *testing.T) {
	built := review(nil, nil)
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
		"approve with a gap":            "verdict approve\ngap diff_omitted -\n",
		"unknown missing role":          "verdict inconclusive\nmissing-role oracle\n",
		"unsorted ids":                  "verdict request-changes\nblocking b\nblocking a\n",
		"duplicate ids":                 "verdict request-changes\nblocking a\nblocking a\n",
		"roles out of core order":       "verdict inconclusive\nmissing-role independent-test\nmissing-role refutation\n",
		"inconclusive without a reason": "verdict inconclusive\n",
		"escalate without conflict":     "verdict escalate\n",
		"changes without blocker":       "verdict request-changes\n",
		"contested carry not escalated": "verdict request-changes\nblocking a\ncontradiction a\n",
		"escalate with plain blocker":   "verdict escalate\nblocking a\ncontradiction b\n",
		"reusable yes":                  "verdict inconclusive\nassumption a\nreusable yes\n",
		"a short class record":          "verdict comment\nclass a b c\n",
		"unknown evidence kind":         "verdict comment\nevidence telepathy a b\n",
		"a bad human decision":          "verdict comment\nhuman-decision d h waive\n",
		"a repeated policy":             "verdict comment\npolicy 1 " + policyDigest + "\n",
		"records before blocking":       "verdict request-changes\nclass a b c d\nblocking a\n",
	} {
		decision := decisionFor(built, body)
		if body == "" || strings.HasPrefix(body, "verdict merge") || strings.HasPrefix(body, "blocking") {
			decision = body
		}
		if got, err := ParseDecision([]byte(head+decision+"end\n"), "req-1"); err == nil {
			t.Errorf("%s: parsed %+v", name, got)
		}
	}
	for name, body := range map[string]string{
		"no subject echo":  "verdict approve\n" + strings.SplitN(echoLines(built), "\n", 2)[1],
		"no policy echo":   "verdict approve\nsubject 1 2 3 4 5 6\nproducer p agent -\n",
		"no producer echo": "verdict approve\n" + strings.Join(strings.SplitN(echoLines(built), "\n", 4)[:2], "\n") + "\n",
	} {
		if got, err := ParseDecision([]byte(head+body+"end\n"), "req-1"); err == nil {
			t.Errorf("%s: parsed %+v", name, got)
		}
	}
	assumed := decisionFor(built, "verdict inconclusive\nassumption external-api\nreusable no\n")
	if got, err := ParseDecision([]byte(head+assumed+"end\n"), "req-1"); err != nil || !slices.Equal(got.Assumptions, []string{"external-api"}) || !got.NotReusable {
		t.Errorf("assumption-only inconclusive: %+v, %v", got, err)
	}
	if got, err := ParseDecision([]byte(strings.Replace(head, "req-1", "-", 1)+decisionFor(built, "verdict approve\n")+"end\n"), "req-1"); err == nil {
		t.Errorf("unvalidated id accepted: %+v", got)
	}
}

// admits binds an accepted decision to the request: another subject or policy, an identity or obligation the request
// never sent, a dropped obligation and a dropped gap are each refused.
func TestAdmissionBindsTheDecisionToTheRequest(t *testing.T) {
	carried := []Finding{executedFinding("race", "refutation", "critical", "confirmed", "h1", "race-repro")}
	built := review(nil, carried)
	built.Gaps = []Gap{{"diff_omitted", "src/lib.rs"}}
	built.HumanDecisions = []HumanDecision{{"decision-1", "human-7", "approve"}}
	parse := func(text string) Decision {
		decision, err := ParseDecision([]byte("chronwarden/1\nrequest req-1\nstatus accepted\n"+text+"end\n"), "req-1")
		if err != nil {
			t.Fatalf("%v\n%s", err, text)
		}
		return decision
	}
	right := decisionFor(built, "verdict request-changes\nblocking race\ngap diff_omitted src/lib.rs\nhuman-decision decision-1 human-7 approve\n")
	if err := built.admits(parse(right)); err != nil {
		t.Fatalf("the matching decision was refused: %v", err)
	}
	for name, text := range map[string]string{
		"another head":                            strings.Replace(right, " "+a+" ", " "+e+" ", 1),
		"another policy digest":                   strings.Replace(right, "policy 1 "+policyDigest, "policy 1 "+strings.Repeat("0", 64), 1),
		"another policy schema":                   strings.Replace(right, "policy 1 ", "policy 2 ", 1),
		"another producer":                        strings.Replace(right, "producer producer-app", "producer someone-else", 1),
		"a reviewer never sent":                   strings.Replace(right, "reviewer refutation refutation-app", "reviewer refutation stranger", 1),
		"the obligation dropped":                  strings.Replace(right, "blocking race\n", "", 1),
		"the gap dropped":                         strings.Replace(right, "gap diff_omitted src/lib.rs\n", "", 1),
		"the human decision lost":                 strings.Replace(right, "human-decision decision-1 human-7 approve\n", "", 1),
		"an obligation both blocking and cleared": right + "cleared-obligation race race independent-test race-repro h2\n",
		"a clearance of an id never carried": strings.Replace(right, "blocking race\n", "blocking race\n", 1) +
			"cleared-obligation ghost g refutation c r\n",
	} {
		decision, err := ParseDecision([]byte("chronwarden/1\nrequest req-1\nstatus accepted\n"+text+"end\n"), "req-1")
		if err != nil {
			continue // refused earlier, by the parser
		}
		if err := built.admits(decision); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
	built.Findings = []Finding{{ID: "race", Role: "independent-test", Severity: "high", Classification: "disproven",
		EvidenceKind: "execution", Receipt: "h2", Check: "race-repro", Origin: "review-role"}}
	built.Executions = []ExecutionEvidence{{"race", a, "passed", "h2", "race-repro"}}
	cleared := decisionFor(built, "verdict inconclusive\ngap diff_omitted src/lib.rs\nhuman-decision decision-1 human-7 approve\n"+
		"evidence execution race "+a+" passed h2 race-repro\nclass race race-repro disproven execution\n"+
		"cleared-obligation race race independent-test race-repro h2\n")
	if err := built.admits(parse(cleared)); err != nil {
		t.Fatalf("a named clearance of a carried obligation was refused: %v", err)
	}
	// A decision that clears or cites evidence the host never sent is refused, so a substituted core cannot drop an
	// obligation by naming a receipt that does not exist.
	for name, text := range map[string]string{
		"a clearance on a phantom receipt":  strings.Replace(cleared, "independent-test race-repro h2", "independent-test race-repro h9", 1),
		"a clearance on another check":      strings.Replace(cleared, "independent-test race-repro h2", "independent-test other-check h2", 1),
		"a clearance by a finding not sent": strings.Replace(cleared, "cleared-obligation race race independent-test", "cleared-obligation race ghost independent-test", 1),
		"a clearance under another role":    strings.Replace(cleared, "cleared-obligation race race independent-test", "cleared-obligation race race refutation", 1),
		"phantom execution evidence":        strings.Replace(cleared, "passed h2 race-repro", "passed h9 race-repro", 1),
		"evidence of another result":        strings.Replace(cleared, "evidence execution race "+a+" passed", "evidence execution race "+a+" failed", 1),
	} {
		decision, err := ParseDecision([]byte("chronwarden/1\nrequest req-1\nstatus accepted\n"+text+"end\n"), "req-1")
		if err != nil {
			continue
		}
		if err := built.admits(decision); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
}
