package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The Senior Code Reviewer result contract (#24, OS #1038). The host runs the reviewer and sends its typed result;
// Chronwarden validates it and returns the same result with the claims it cannot take as fact downgraded. A validated
// result is evidence for a decision, never an approval, an execution receipt or an authorization. This file encodes the
// result and checks that the answer is an answer to what was sent; it decides nothing about the review.

var (
	reviewerDimensions      = []string{"correctness", "security", "architecture-ownership", "persistence", "concurrency", "lifecycle", "retries-recovery", "test-quality", "performance", "dependencies", "frontend-accessibility", "maintainability", "regressions"}
	reviewerOutcomes        = []string{"accept", "block", "unable"}
	reviewerSeverities      = []string{"low", "medium", "high", "critical"}
	reviewerClassifications = []string{"confirmed", "proven", "unverified", "external-assumption", "disproven", "not-tested", "no-counterexample-found"}
	reviewerScopes          = []string{"introduced", "worsened", "depended-upon", "unrelated-debt"}
)

// Bounds of the core's grammar; the core refuses what is outside them, the encoder refuses it first.
const (
	maxReviewerFindings  = 10
	maxFindingID         = 200
	maxFindingTitle      = 200
	maxFindingDetail     = 2000
	maxFindingFile       = 300
	maxUnableReason      = 1000
	instructionDigestLen = 64
)

// DimensionStatus is the reviewer's coverage of one review dimension.
type DimensionStatus struct {
	Name                string
	Applicable, Covered bool
}

// ReviewerFinding is one finding of a reviewer result. Classification is the reviewer's claim.
type ReviewerFinding struct {
	ID, Title, Detail, File                      string
	Line                                         uint64
	Invariant, Trigger, Expected, Actual, Impact string
	Severity, Classification, BlockerScope       string
}

// ReviewerResult is a "review validate-result" request: the subject, the digest of the instruction the reviewer was
// invoked with, and its typed result. Dimensions must hold every dimension exactly once.
type ReviewerResult struct {
	Subject
	InstructionSHA256 string
	Outcome           string // accept, block or unable
	UnableReason      string // only for unable
	Dimensions        []DimensionStatus
	Findings          []ReviewerFinding
}

// ValidatedReviewerResult is a validated response. Obligations are the applicable dimensions the reviewer did not cover,
// in vocabulary order: the host carries them; an ACCEPT that has any is not an acceptance.
type ValidatedReviewerResult struct {
	Status, Code      string
	Outcome           string
	InstructionSHA256 string
	UnableReason      string
	Obligations       []string
	Findings          []ReviewerFinding
}

func isLowerHex(value string, length int) bool {
	return len(value) == length && !strings.ContainsFunc(value, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

func boundedText(text string, limit int) bool {
	return len(text) <= limit && validLineText(text)
}

func (finding ReviewerFinding) check() error {
	text := map[string]struct {
		value string
		limit int
	}{"title": {finding.Title, maxFindingTitle}, "detail": {finding.Detail, maxFindingDetail}, "file": {finding.File, maxFindingFile},
		"invariant": {finding.Invariant, maxFindingDetail}, "trigger": {finding.Trigger, maxFindingDetail},
		"expected": {finding.Expected, maxFindingDetail}, "actual": {finding.Actual, maxFindingDetail}, "impact": {finding.Impact, maxFindingDetail}}
	for name, field := range text {
		if !boundedText(field.value, field.limit) {
			return fmt.Errorf("chronwarden: finding %q field %s is empty, too long or has a control character", finding.ID, name)
		}
	}
	if !validTokenWithin(finding.ID, maxFindingID) || !slices.Contains(reviewerSeverities, finding.Severity) ||
		!slices.Contains(reviewerClassifications, finding.Classification) || !slices.Contains(reviewerScopes, finding.BlockerScope) {
		return fmt.Errorf("chronwarden: finding %q has an invalid id or vocabulary value", finding.ID)
	}
	return nil
}

// Encode renders the request in one canonical order: dimensions in vocabulary order, findings as given.
func (result ReviewerResult) Encode() ([]byte, error) {
	fields, err := result.Subject.fields()
	if err != nil {
		return nil, err
	}
	if !isLowerHex(result.InstructionSHA256, instructionDigestLen) || !slices.Contains(reviewerOutcomes, result.Outcome) {
		return nil, errors.New("chronwarden: invalid instruction digest or review outcome")
	}
	fields = append(fields, [2]string{"instruction-sha256", result.InstructionSHA256}, [2]string{"review-result", result.Outcome})
	var lines []string
	if (result.Outcome == "unable") != (result.UnableReason != "") || (result.Outcome == "unable" && !boundedText(result.UnableReason, maxUnableReason)) {
		return nil, errors.New("chronwarden: an unable result needs a bounded reason and no other result has one")
	}
	if result.Outcome == "unable" {
		lines = append(lines, "unable-reason "+result.UnableReason)
	}
	if len(result.Dimensions) != len(reviewerDimensions) {
		return nil, errors.New("chronwarden: every review dimension must appear exactly once")
	}
	for _, name := range reviewerDimensions {
		index := slices.IndexFunc(result.Dimensions, func(status DimensionStatus) bool { return status.Name == name })
		if index < 0 || slices.IndexFunc(result.Dimensions[index+1:], func(status DimensionStatus) bool { return status.Name == name }) >= 0 {
			return nil, fmt.Errorf("chronwarden: review dimension %q is missing or repeated", name)
		}
		status := result.Dimensions[index]
		applicable, covered := "not-applicable", "missing-coverage"
		if status.Applicable {
			applicable = "applicable"
		}
		if status.Covered {
			covered = "covered"
		}
		lines = append(lines, "dimension "+name+" "+applicable+" "+covered)
	}
	if len(result.Findings) > maxReviewerFindings {
		return nil, errors.New("chronwarden: too many findings")
	}
	seen := map[string]bool{}
	for _, finding := range result.Findings {
		if err := finding.check(); err != nil {
			return nil, err
		}
		if seen[finding.ID] {
			return nil, fmt.Errorf("chronwarden: repeated finding id %q", finding.ID)
		}
		seen[finding.ID] = true
		lines = append(lines, finding.lines()...)
	}
	return encode(fields, lines)
}

func (finding ReviewerFinding) lines() []string {
	return []string{"finding " + finding.ID, "title " + finding.Title, "detail " + finding.Detail, "file " + finding.File,
		"line " + strconv.FormatUint(finding.Line, 10), "invariant " + finding.Invariant, "trigger " + finding.Trigger,
		"expected " + finding.Expected, "actual " + finding.Actual, "impact " + finding.Impact, "severity " + finding.Severity,
		"classification " + finding.Classification, "blocker-scope " + finding.BlockerScope, "end-finding"}
}

// ParseReviewerResult validates a "review validate-result" response to the request with the given id.
func ParseReviewerResult(data []byte, request string) (ValidatedReviewerResult, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return ValidatedReviewerResult{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return ValidatedReviewerResult{Status: status, Code: code}, err
	}
	result := ValidatedReviewerResult{Status: status}
	next := func(key string) (string, bool) {
		if len(body) == 0 {
			return "", false
		}
		value, ok := strings.CutPrefix(body[0], key+" ")
		if ok {
			body = body[1:]
		}
		return value, ok
	}
	outcome, ok := next("review-result")
	digest, ok2 := next("instruction-sha256")
	if !ok || !ok2 || !slices.Contains(reviewerOutcomes, outcome) || !isLowerHex(digest, instructionDigestLen) {
		return ValidatedReviewerResult{}, errors.New("chronwarden: malformed reviewer result header")
	}
	result.Outcome, result.InstructionSHA256 = outcome, digest
	reason, hasReason := next("unable-reason")
	if hasReason != (outcome == "unable") || (hasReason && !boundedText(reason, maxUnableReason)) {
		return ValidatedReviewerResult{}, errors.New("chronwarden: an unable result carries a bounded reason, and no other one does")
	}
	if hasReason {
		result.UnableReason = reason
	}
	for {
		dimension, ok := next("coverage-obligation")
		if !ok {
			break
		}
		position := slices.Index(reviewerDimensions, dimension)
		last := -1
		if len(result.Obligations) != 0 {
			last = slices.Index(reviewerDimensions, result.Obligations[len(result.Obligations)-1])
		}
		if position <= last {
			return ValidatedReviewerResult{}, fmt.Errorf("chronwarden: unknown, repeated or misordered obligation %q", dimension)
		}
		result.Obligations = append(result.Obligations, dimension)
	}
	for len(body) != 0 {
		finding, rest, err := parseReviewerFinding(body)
		if err != nil {
			return ValidatedReviewerResult{}, err
		}
		if slices.ContainsFunc(result.Findings, func(seen ReviewerFinding) bool { return seen.ID == finding.ID }) {
			return ValidatedReviewerResult{}, fmt.Errorf("chronwarden: repeated finding id %q", finding.ID)
		}
		result.Findings, body = append(result.Findings, finding), rest
	}
	if len(result.Findings) > maxReviewerFindings {
		return ValidatedReviewerResult{}, errors.New("chronwarden: too many findings")
	}
	return result, nil
}

var findingKeys = []string{"title", "detail", "file", "line", "invariant", "trigger", "expected", "actual", "impact", "severity", "classification", "blocker-scope"}

// parseReviewerFinding reads one block in the order the core writes it.
func parseReviewerFinding(body []string) (ReviewerFinding, []string, error) {
	malformed := errors.New("chronwarden: malformed finding block")
	id, ok := strings.CutPrefix(body[0], "finding ")
	if !ok || !validTokenWithin(id, maxFindingID) || len(body) < len(findingKeys)+2 || body[len(findingKeys)+1] != "end-finding" {
		return ReviewerFinding{}, nil, malformed
	}
	values := make([]string, len(findingKeys))
	for i, key := range findingKeys {
		value, ok := strings.CutPrefix(body[i+1], key+" ")
		if !ok || !utf8.ValidString(value) {
			return ReviewerFinding{}, nil, malformed
		}
		values[i] = value
	}
	line, err := strconv.ParseUint(values[3], 10, 64)
	if err != nil || strconv.FormatUint(line, 10) != values[3] {
		return ReviewerFinding{}, nil, malformed
	}
	finding := ReviewerFinding{ID: id, Title: values[0], Detail: values[1], File: values[2], Line: line, Invariant: values[4],
		Trigger: values[5], Expected: values[6], Actual: values[7], Impact: values[8], Severity: values[9], Classification: values[10], BlockerScope: values[11]}
	if err := finding.check(); err != nil {
		return ReviewerFinding{}, nil, err
	}
	return finding, body[len(findingKeys)+2:], nil
}

// ValidateReviewerResult runs "binary review validate-result" once, under the same bounds and fail-closed rules as
// CheckSubject, and admits an accepted answer only as far as the request fixes it. The answer is evidence for a
// decision: it is not an approval, an execution receipt or an authorization, and an ACCEPT that carries obligations is
// not an acceptance.
func ValidateReviewerResult(ctx context.Context, binary *Binary, result ReviewerResult) (ValidatedReviewerResult, error) {
	request, err := result.Encode()
	if err != nil {
		return ValidatedReviewerResult{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "validate-result"}, request)
	if err != nil {
		return ValidatedReviewerResult{}, err
	}
	validated, err := ParseReviewerResult(stdout, result.Request)
	if err != nil {
		return ValidatedReviewerResult{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[validated.Status] != exitCode {
		return ValidatedReviewerResult{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, validated.Status)
	}
	if validated.Status == "accepted" {
		if err := result.admits(validated); err != nil {
			return ValidatedReviewerResult{}, err
		}
	}
	return validated, nil
}

// admits binds an accepted answer to the request. It is the same result: the outcome, the digest, the reason and every
// finding as sent, the obligations exactly the applicable dimensions left uncovered, and only one change allowed: a
// claimed confirmed or proven finding comes back unverified. A reviewer's claim therefore never reaches the host as a
// verified fact, and a substituted binary cannot launder one.
func (result ReviewerResult) admits(validated ValidatedReviewerResult) error {
	if validated.Outcome != result.Outcome || validated.InstructionSHA256 != result.InstructionSHA256 || validated.UnableReason != result.UnableReason {
		return errors.New("chronwarden: the answer is not about the result that was sent")
	}
	var want []string
	for _, name := range reviewerDimensions {
		if i := slices.IndexFunc(result.Dimensions, func(status DimensionStatus) bool { return status.Name == name }); result.Dimensions[i].Applicable && !result.Dimensions[i].Covered {
			want = append(want, name)
		}
	}
	if !slices.Equal(validated.Obligations, want) {
		return fmt.Errorf("chronwarden: obligations %v are not the uncovered applicable dimensions %v", validated.Obligations, want)
	}
	if len(validated.Findings) != len(result.Findings) {
		return errors.New("chronwarden: the answer has other findings than were sent")
	}
	for i, sent := range result.Findings {
		if sent.Classification == "disproven" {
			return fmt.Errorf("chronwarden: finding %q claims disproven, which a reviewer result can never carry", sent.ID)
		}
		expected := sent
		if sent.Classification == "confirmed" || sent.Classification == "proven" {
			expected.Classification = "unverified"
		}
		if validated.Findings[i] != expected {
			return fmt.Errorf("chronwarden: finding %q was changed beyond the downgrade of an unverifiable claim", sent.ID)
		}
	}
	return nil
}
