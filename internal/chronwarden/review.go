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
type Finding struct {
	ID             string
	Role           string
	Severity       string
	Classification string
	EvidenceKind   string
	Receipt        string
}

// Review is a review-decide request: a current subject plus admitted
// findings. Carried holds unresolved findings from earlier heads.
type Review struct {
	Subject
	RequiredRoles   []string
	CompletedRoles  []string
	UnknownBlocksAt string
	Findings        []Finding
	Carried         []Finding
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
	fields = append(fields,
		[2]string{"required-roles", roleList(review.RequiredRoles)},
		[2]string{"completed-roles", roleList(review.CompletedRoles)},
		[2]string{"unknown-blocks-at", review.UnknownBlocksAt})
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

// roleList joins roles with commas; "-" is the empty list. An empty or
// comma-bearing role makes the joined token invalid for the core.
func roleList(roles []string) string {
	if len(roles) == 0 {
		return "-"
	}
	return strings.Join(roles, ",")
}

func (finding Finding) line() (string, error) {
	kind, receipt := finding.EvidenceKind, finding.Receipt
	if (kind == "") != (receipt == "") {
		return "", fmt.Errorf("chronwarden: finding %q needs both an evidence kind and a receipt, or neither", finding.ID)
	}
	if kind == "" {
		kind, receipt = "-", "-"
	}
	tokens := []string{finding.ID, finding.Role, finding.Severity, finding.Classification, kind, receipt}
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
		if !ok || next < group || !validToken(value) {
			return Decision{}, fmt.Errorf("chronwarden: malformed decision line %q", line)
		}
		group = next
		*targets[group] = append(*targets[group], value)
	}
	return decision, nil
}

// Decide runs "binary review decide" once, under the same bounds and
// fail-closed rules as CheckSubject. Callers must require Status "accepted"
// and act on Verdict; only "approve" permits approval.
func Decide(ctx context.Context, binary string, review Review) (Decision, error) {
	request, err := review.Encode()
	if err != nil {
		return Decision{}, err
	}
	stdout, exitCode, stderr, err := run(ctx, binary, []string{"review", "decide"}, request)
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
	return decision, nil
}
