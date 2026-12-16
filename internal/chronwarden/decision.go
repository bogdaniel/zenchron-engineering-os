package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review-decide response: parsing, consistency with the core's verdict precedence, and admission against the request.

// Record is one echoed evidence, classification or clearance line: Key is evidence, class, history or cleared-obligation
// and Fields are its tokens after the key.
type Record struct {
	Key    string
	Fields []string
}

// Decision is a validated review-decide response. Verdict is set only when Status is "accepted".
type Decision struct {
	Status         string
	Code           string
	Verdict        string
	Subject        [6]string
	PolicySchema   string
	PolicySHA256   string
	Producer       *Actor
	Reviewers      []RoleIdentity
	Blocking       []string
	Contradictions []string
	MissingRoles   []string
	Assumptions    []string
	Revalidate     []string
	NotReusable    bool
	Gaps           []Gap
	HumanDecisions []HumanDecision
	Records        []Record
}

var verdicts = []string{"approve", "request-changes", "comment", "inconclusive", "escalate"}

// decisionOrder is the order the core writes a decision's keys; a key may repeat but never moves back.
var decisionOrder = []string{"subject", "policy", "producer", "reviewer", "blocking", "contradiction", "missing-role",
	"assumption", "revalidate", "reusable", "gap", "human-decision", "evidence", "class", "class", "cleared-obligation"}

// recordFields is the token count after the key (after the kind for evidence) of each echoed record.
var recordFields = map[string]int{"class": 4, "history": 5, "cleared-obligation": 5}

// ParseDecision validates a review-decide response to the request with the given id.
func ParseDecision(data []byte, request string) (Decision, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return Decision{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return Decision{Status: status, Code: code}, err
	}
	return decisionFromBody(status, body)
}

// decisionFromBody validates the lines of an accepted decision, from its verdict line to the last echoed record.
func decisionFromBody(status string, body []string) (Decision, error) {
	if len(body) == 0 {
		return Decision{}, errors.New("chronwarden: decision has no verdict")
	}
	verdict, ok := strings.CutPrefix(body[0], "verdict ")
	if !ok || !slices.Contains(verdicts, verdict) {
		return Decision{}, errors.New("chronwarden: malformed decision verdict")
	}
	decision := Decision{Status: status, Verdict: verdict}
	position := 0
	for _, line := range body[1:] {
		key, value, ok := strings.Cut(line, " ")
		next := slices.Index(decisionOrder, key)
		if key == "history" {
			next = slices.Index(decisionOrder, "class") // class and history rows interleave per id
		}
		if !ok || next < position || next < 0 && key != "history" {
			return Decision{}, fmt.Errorf("chronwarden: malformed decision line %q", line)
		}
		position = next
		if err := decision.take(key, strings.Fields(value), value); err != nil {
			return Decision{}, fmt.Errorf("chronwarden: malformed decision line %q: %w", line, err)
		}
	}
	if decision.Subject[0] == "" || decision.PolicySHA256 == "" || decision.Producer == nil {
		return Decision{}, errors.New("chronwarden: decision does not echo its subject, policy and producer")
	}
	if !decision.consistent() {
		return Decision{}, fmt.Errorf("chronwarden: decision %+v is not one the core can produce", decision)
	}
	return decision, nil
}

// take records one decision line, refusing a token that is not a token or a line of the wrong shape.
func (decision *Decision) take(key string, tokens []string, raw string) error {
	if len(tokens) == 0 || slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) || strings.Join(tokens, " ") != raw {
		return errors.New("invalid token")
	}
	count := func(want int) error {
		if len(tokens) != want {
			return fmt.Errorf("want %d tokens, got %d", want, len(tokens))
		}
		return nil
	}
	one := func(target *[]string) error { *target = append(*target, tokens[0]); return count(1) }
	switch key {
	case "subject":
		if err := count(6); err != nil || decision.Subject[0] != "" {
			return errors.Join(err, errors.New("repeated or short subject"))
		}
		copy(decision.Subject[:], tokens)
	case "policy":
		if err := count(2); err != nil || decision.PolicySHA256 != "" {
			return errors.Join(err, errors.New("repeated or short policy"))
		}
		decision.PolicySchema, decision.PolicySHA256 = tokens[0], tokens[1]
	case "producer":
		identity, err := parseIdentity(tokens)
		if err != nil || decision.Producer != nil {
			return errors.Join(err, errors.New("repeated or malformed producer"))
		}
		decision.Producer = &identity
	case "reviewer":
		if len(tokens) != 4 || !slices.Contains(roles, tokens[0]) {
			return errors.New("malformed reviewer")
		}
		identity, err := parseIdentity(tokens[1:])
		if err != nil {
			return err
		}
		decision.Reviewers = append(decision.Reviewers, RoleIdentity{tokens[0], identity})
	case "blocking":
		return one(&decision.Blocking)
	case "contradiction":
		return one(&decision.Contradictions)
	case "assumption":
		return one(&decision.Assumptions)
	case "revalidate":
		return one(&decision.Revalidate)
	case "missing-role":
		if !slices.Contains(roles, tokens[0]) {
			return errors.New("unknown role")
		}
		return one(&decision.MissingRoles)
	case "reusable":
		if raw != "no" || decision.NotReusable {
			return errors.New("reusable is only ever no, once")
		}
		decision.NotReusable = true
	case "gap":
		if err := count(2); err != nil {
			return err
		}
		decision.Gaps = append(decision.Gaps, Gap{tokens[0], emptyIfDash(tokens[1])})
	case "human-decision":
		if err := count(3); err != nil || !slices.Contains(humanDecisionKind, tokens[2]) {
			return errors.Join(err, errors.New("malformed human decision"))
		}
		decision.HumanDecisions = append(decision.HumanDecisions, HumanDecision{tokens[0], tokens[1], tokens[2]})
	case "evidence":
		return decision.takeEvidence(tokens)
	default:
		if err := count(recordFields[key]); err != nil {
			return err
		}
		decision.Records = append(decision.Records, Record{key, tokens})
	}
	return nil
}

func (decision *Decision) takeEvidence(tokens []string) error {
	want := map[string]int{"execution": 6, "person-observation": 7}[tokens[0]]
	if want == 0 || len(tokens) != want {
		return errors.New("malformed evidence record")
	}
	decision.Records = append(decision.Records, Record{"evidence", tokens})
	return nil
}

func emptyIfDash(token string) string {
	if token == "-" {
		return ""
	}
	return token
}

func parseIdentity(tokens []string) (Actor, error) {
	if len(tokens) != 3 || !slices.Contains(identityKinds, tokens[1]) || tokens[0] == "-" {
		return Actor{}, errors.New("malformed identity")
	}
	return Actor{ID: tokens[0], Kind: tokens[1], DelegatedBy: emptyIfDash(tokens[2])}, nil
}

// consistent mirrors the core's verdict precedence and ordering, so a buggy or substituted binary cannot approve while
// listing blockers, gaps or missing roles. It checks the contract's invariants, not the core's policy.
func (decision Decision) consistent() bool {
	roleOrder := func(a, b string) int { return slices.Index(roles, a) - slices.Index(roles, b) }
	ordered := isStrictlyIncreasing(decision.Blocking, strings.Compare) &&
		isStrictlyIncreasing(decision.Contradictions, strings.Compare) &&
		isStrictlyIncreasing(decision.MissingRoles, roleOrder) &&
		isStrictlyIncreasing(decision.Assumptions, strings.Compare)
	blocking, contradicted, missing := len(decision.Blocking) > 0, len(decision.Contradictions) > 0, len(decision.MissingRoles) > 0
	// A contested carried obligation is listed as both blocking and contradiction, and escalates.
	contestedCarry := slices.ContainsFunc(decision.Contradictions, func(id string) bool { return slices.Contains(decision.Blocking, id) })
	switch decision.Verdict {
	case "approve":
		return ordered && !blocking && !contradicted && !missing && len(decision.Gaps) == 0
	case "request-changes":
		return ordered && blocking && !contestedCarry
	case "escalate":
		return ordered && contradicted && (!blocking || contestedCarry)
	case "inconclusive":
		return ordered && !blocking && !contradicted && (missing || len(decision.Assumptions) > 0 || len(decision.Gaps) > 0)
	}
	return ordered // comment: a merged revision may list anything
}

func isStrictlyIncreasing(values []string, compare func(a, b string) int) bool {
	for i := 1; i < len(values); i++ {
		if compare(values[i-1], values[i]) >= 0 {
			return false
		}
	}
	return true
}

// Decide runs "binary review decide" once, under the same bounds and fail-closed rules as CheckSubject. Callers must
// require Status "accepted" and act on Verdict; only "approve" permits approval.
func Decide(ctx context.Context, binary *Binary, review Review) (Decision, error) {
	request, err := review.Encode()
	if err != nil {
		return Decision{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "decide"}, request)
	if err != nil {
		return Decision{}, err
	}
	decision, err := ParseDecision(stdout, review.Request)
	if err != nil {
		return Decision{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[decision.Status] != exitCode {
		return Decision{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, decision.Status)
	}
	if decision.Status == "accepted" {
		if err := review.admits(decision); err != nil {
			return Decision{}, err
		}
	}
	return decision, nil
}

// admits binds an accepted decision to the facts the request fixes, so a buggy or substituted binary cannot answer
// another subject or policy, name what the request never sent, drop an obligation, or approve what the request forbids.
func (review Review) admits(decision Decision) error {
	if want := [6]string{review.Repository, review.Target, review.Head, review.Base, review.MergeBase, review.Tree}; decision.Subject != want {
		return fmt.Errorf("chronwarden: decision is for subject %v, the request sent %v", decision.Subject, want)
	}
	if decision.PolicySchema != review.Policy.Schema || decision.PolicySHA256 != review.Policy.PinnedSHA256 {
		return errors.New("chronwarden: decision echoes another policy than the request pinned")
	}
	if (decision.Verdict == "comment") != (review.Mode == "retrospective") {
		return fmt.Errorf("chronwarden: verdict %s contradicts a %s subject", decision.Verdict, review.Mode)
	}
	if err := review.admitsIdentities(decision); err != nil {
		return err
	}
	var missing []string
	for _, role := range roles {
		if slices.Contains(review.RequiredRoles, role) && !slices.Contains(review.CompletedRoles, role) {
			missing = append(missing, role)
		}
	}
	if !slices.Equal(missing, decision.MissingRoles) {
		return fmt.Errorf("chronwarden: decision lists missing roles %v, want %v", decision.MissingRoles, missing)
	}
	return review.admitsObligations(decision)
}

func (review Review) admitsIdentities(decision Decision) error {
	if review.Producer == nil || *decision.Producer != *review.Producer {
		return errors.New("chronwarden: decision names a producer the request did not send")
	}
	for _, echoed := range decision.Reviewers {
		if !slices.Contains(review.Reviewers, echoed) {
			return fmt.Errorf("chronwarden: decision names reviewer %q the request did not send", echoed.ID)
		}
	}
	return nil
}

// admitsObligations checks what the decision names against what the request sent, and that no carried obligation
// disappeared: each is either still blocking or named in a cleared-obligation line. Whether a clearance is deserved is
// Chronwarden's decision, not re-derived here.
func (review Review) admitsObligations(decision Decision) error {
	sent := func(id string) bool {
		has := func(f Finding) bool { return f.ID == id }
		return slices.ContainsFunc(review.Findings, has) || slices.ContainsFunc(review.Carried, has) ||
			slices.ContainsFunc(review.Assumptions, func(a Assumption) bool { return a.ID == id })
	}
	for _, id := range slices.Concat(decision.Blocking, decision.Contradictions, decision.Assumptions, decision.Revalidate) {
		if !sent(id) {
			return fmt.Errorf("chronwarden: decision names finding %q the request never sent", id)
		}
	}
	cleared := map[string]bool{}
	for _, record := range decision.Records {
		if record.Key == "cleared-obligation" {
			cleared[record.Fields[0]] = true
		}
	}
	for id := range cleared {
		if !slices.ContainsFunc(review.Carried, func(f Finding) bool { return f.ID == id }) || slices.Contains(decision.Blocking, id) {
			return fmt.Errorf("chronwarden: obligation %q is cleared but was not carried or is still blocking", id)
		}
	}
	for _, obligation := range review.Carried {
		if !cleared[obligation.ID] && !slices.Contains(decision.Blocking, obligation.ID) {
			return fmt.Errorf("chronwarden: carried obligation %q was dropped without a clearance", obligation.ID)
		}
	}
	if !sameElements(decision.Gaps, review.Gaps) || !sameElements(decision.HumanDecisions, review.HumanDecisions) {
		return errors.New("chronwarden: decision does not echo the request's gaps and human decisions")
	}
	return review.admitsEvidence(decision)
}

// sameElements reports whether both slices hold the same values the same number of times, in any order.
func sameElements[T comparable](got, want []T) bool {
	if len(got) != len(want) {
		return false
	}
	counts := map[T]int{}
	for _, value := range want {
		counts[value]++
	}
	for _, value := range got {
		if counts[value]--; counts[value] < 0 {
			return false
		}
	}
	return true
}

// admitsEvidence binds every piece of evidence the decision cites to evidence the request sent. A decision that drops an
// obligation by naming a receipt or observation the host never admitted is refused here, whatever the core says about it.
func (review Review) admitsEvidence(decision Decision) error {
	sent := map[string]bool{}
	for _, e := range review.Executions {
		sent[strings.Join([]string{"execution", e.ID, e.Commit, e.Result, e.Receipt, e.Check}, " ")] = true
	}
	for _, o := range review.Observations {
		sent[strings.Join([]string{"person-observation", o.ID, o.Commit, o.Result, o.Record, o.Observer, o.Method}, " ")] = true
	}
	for _, record := range decision.Records {
		switch record.Key {
		case "evidence":
			if !sent[strings.Join(record.Fields, " ")] {
				return fmt.Errorf("chronwarden: decision cites evidence %q the request never sent", strings.Join(record.Fields, " "))
			}
		case "cleared-obligation":
			// Fields: obligation, clearing finding, its role, the check it re-ran and the receipt that proves it.
			clearing, role, check, receipt := record.Fields[1], record.Fields[2], record.Fields[3], record.Fields[4]
			// A clearance needs a disproof: a passed execution of the check, cited by a finding classified disproven.
			if !slices.ContainsFunc(review.Executions, func(e ExecutionEvidence) bool {
				return e.ID == clearing && e.Check == check && e.Receipt == receipt && e.Result == "passed"
			}) || !slices.ContainsFunc(review.Findings, func(f Finding) bool {
				return f.ID == clearing && f.Role == role && f.Classification == "disproven"
			}) {
				return fmt.Errorf("chronwarden: obligation %q is cleared by %q on a receipt or finding the request never sent", record.Fields[0], clearing)
			}
		}
	}
	return nil
}
