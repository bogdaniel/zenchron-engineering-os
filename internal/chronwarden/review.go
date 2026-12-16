package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Finding is one admitted finding. Role, Severity and Classification use the
// protocol's names (for example "refutation", "high", "confirmed").
// EvidenceKind is "execution", "static-proof" or empty with an empty Receipt.
// Check names the protected check (reproduction or oracle) that execution
// evidence re-ran; it is set exactly when EvidenceKind is "execution".
type Finding struct {
	ID             string
	Role           string
	Severity       string
	Classification string
	EvidenceKind   string
	Receipt        string
	Check          string
}

// Review is a review-decide request: a current subject plus admitted
// findings. Carried holds the blocking obligations of earlier decisions on the
// subject: exactly the findings an earlier decision listed as blocking.
type Review struct {
	Subject
	RequiredRoles   []string
	CompletedRoles  []string
	UnknownBlocksAt string
	// DefectBlocksAt is the severity at or above which a confirmed or proven defect blocks (host policy).
	DefectBlocksAt string
	Findings       []Finding
	Carried        []Finding
}

// Decision is a validated review-decide response. Verdict is set only when Status is "accepted".
type Decision struct {
	Status         string
	Code           string
	Verdict        string
	Blocking       []string
	Contradictions []string
	MissingRoles   []string
	Assumptions    []string
}

// Encode renders the request exactly as the protocol specifies.
func (review Review) Encode() ([]byte, error) {
	fields, err := review.Subject.fields()
	if err != nil {
		return nil, err
	}
	required, err := roleList(review.RequiredRoles)
	if err != nil {
		return nil, err
	}
	completed, err := roleList(review.CompletedRoles)
	if err != nil {
		return nil, err
	}
	fields = append(fields, [2]string{"required-roles", required}, [2]string{"completed-roles", completed},
		[2]string{"unknown-blocks-at", review.UnknownBlocksAt}, [2]string{"defect-blocks-at", review.DefectBlocksAt})
	var lines []string
	for _, group := range []struct {
		key      string
		findings []Finding
	}{{"finding", review.Findings}, {"carried", review.Carried}} {
		for _, finding := range group.findings {
			line, err := finding.line()
			if err != nil {
				return nil, err
			}
			lines = append(lines, group.key+" "+line)
		}
	}
	return encode(fields, lines)
}

// roles are the protocol's role names, in the core's order (which orders missing-role lines).
var roles = []string{"code-reviewer", "refutation", "independent-test", "specialist"}

// roleList joins known roles with commas; "-" is the empty list.
func roleList(list []string) (string, error) {
	for _, role := range list {
		if !slices.Contains(roles, role) {
			return "", fmt.Errorf("chronwarden: unknown role %q", role)
		}
	}
	if len(list) == 0 {
		return "-", nil
	}
	return strings.Join(list, ","), nil
}

func (finding Finding) line() (string, error) {
	kind, receipt := finding.EvidenceKind, finding.Receipt
	if finding.ID == "-" || !slices.Contains(roles, finding.Role) {
		return "", fmt.Errorf("chronwarden: finding %q has a reserved id or unknown role", finding.ID)
	}
	if (kind == "") != (receipt == "") {
		return "", fmt.Errorf("chronwarden: finding %q needs both an evidence kind and a receipt, or neither", finding.ID)
	}
	if (kind == "execution") != (finding.Check != "") {
		return "", fmt.Errorf("chronwarden: finding %q needs a check exactly when its evidence is execution", finding.ID)
	}
	check := finding.Check
	if kind == "" {
		kind, receipt = "-", "-"
	}
	if check == "" {
		check = "-"
	}
	tokens := []string{finding.ID, finding.Role, finding.Severity, finding.Classification, kind, receipt, check}
	if slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) {
		return "", fmt.Errorf("chronwarden: finding %q has an invalid token", finding.ID)
	}
	return strings.Join(tokens, " "), nil
}

var verdicts = []string{"approve", "request-changes", "comment", "inconclusive", "escalate"}

// decisionLists are the repeated response keys, in the order the core writes them.
var decisionLists = []string{"blocking", "contradiction", "missing-role", "assumption"}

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
	if len(body) == 0 {
		return Decision{}, errors.New("chronwarden: decision has no verdict")
	}
	verdict, ok := strings.CutPrefix(body[0], "verdict ")
	if !ok || !slices.Contains(verdicts, verdict) {
		return Decision{}, errors.New("chronwarden: malformed decision verdict")
	}
	decision := Decision{Status: status, Verdict: verdict}
	targets := []*[]string{&decision.Blocking, &decision.Contradictions, &decision.MissingRoles, &decision.Assumptions}
	group := 0
	for _, line := range body[1:] {
		key, value, ok := strings.Cut(line, " ")
		next := slices.Index(decisionLists, key)
		if !ok || next < group || !validToken(value) || key == "missing-role" && !slices.Contains(roles, value) {
			return Decision{}, fmt.Errorf("chronwarden: malformed decision line %q", line)
		}
		group = next
		*targets[group] = append(*targets[group], value)
	}
	if !decision.consistent() {
		return Decision{}, fmt.Errorf("chronwarden: decision %+v is not one the core can produce", decision)
	}
	return decision, nil
}

// consistent mirrors the core's verdict precedence and ordering, so a buggy or
// substituted binary cannot approve while listing blockers.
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
		return ordered && !blocking && !contradicted && !missing
	case "request-changes":
		return ordered && blocking && !contestedCarry
	case "escalate":
		return ordered && contradicted && (!blocking || contestedCarry)
	case "inconclusive":
		return ordered && !blocking && !contradicted && (missing || len(decision.Assumptions) > 0)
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

// Decide runs "binary review decide" once, under the same bounds and
// fail-closed rules as CheckSubject. Callers must require Status "accepted"
// and act on Verdict; only "approve" permits approval.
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

// admits checks an accepted decision against facts the request fixes, so a
// buggy or substituted binary cannot approve what the request forbids. It
// checks the contract, not the core's policy.
func (review Review) admits(decision Decision) error {
	if (decision.Verdict == "comment") != (review.Mode == "retrospective") {
		return fmt.Errorf("chronwarden: verdict %s contradicts a %s subject", decision.Verdict, review.Mode)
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
	sent := func(id string) bool {
		has := func(f Finding) bool { return f.ID == id }
		return slices.ContainsFunc(review.Findings, has) || slices.ContainsFunc(review.Carried, has)
	}
	for _, id := range slices.Concat(decision.Blocking, decision.Contradictions, decision.Assumptions) {
		if !sent(id) {
			return fmt.Errorf("chronwarden: decision names finding %q the request never sent", id)
		}
	}
	for _, obligation := range review.Carried {
		if !review.clears(obligation.ID) && !slices.Contains(decision.Blocking, obligation.ID) {
			return fmt.Errorf("chronwarden: carried obligation %q left blocking without an uncontested disproof", obligation.ID)
		}
	}
	return nil
}

// clears reports whether this head sent execution-backed disproofs of id that
// re-ran every protected check its carried records name (any, when they name
// none) and that no current finding contests: the only thing that may clear a
// carried obligation. A confirmed claim contests only with execution evidence
// and a proven one with any evidence, as in the core.
func (review Review) clears(id string) bool {
	var checks []string
	carriedCount := 0
	for _, obligation := range review.Carried {
		if obligation.ID != id {
			continue
		}
		carriedCount++
		if obligation.Check == "" {
			return false
		}
		checks = append(checks, obligation.Check)
	}
	if carriedCount == 0 {
		return false
	}
	disproves := func(check string) bool {
		return slices.ContainsFunc(review.Findings, func(f Finding) bool {
			return f.ID == id && f.Classification == "disproven" && f.EvidenceKind == "execution" && (check == "" || f.Check == check)
		})
	}
	for _, check := range checks {
		if !disproves(check) {
			return false
		}
	}
	contested := slices.ContainsFunc(review.Findings, func(f Finding) bool {
		return f.ID == id && (f.Classification == "confirmed" && f.EvidenceKind == "execution" ||
			f.Classification == "proven" && f.EvidenceKind != "")
	})
	return !contested
}
