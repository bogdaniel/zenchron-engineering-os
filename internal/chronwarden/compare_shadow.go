package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The evaluation compare-shadow wire contract (#45). Chronwarden compares its review of one subject with an external review of the
// same subject. The external review is never ground truth and never approval: a finding only one side reports is a disagreement that
// counts as nothing until a human adjudicates it, and no rate is computed. A shadow comparison is never measured. This file encodes the
// request, runs the command and admits only an answer that covers each finding exactly once, is internally consistent and matches the
// adjudications sent. The matching rules stay Chronwarden's.

const shadowNote = "note no ground truth: disagreements are not counted as misses or false positives"

var (
	shadowSeverities = []string{"low", "medium", "high", "critical"}
	shadowSides      = []string{"chronwarden-only", "external-only"}
	shadowVerdicts   = []string{"unadjudicated", "confirmed", "rejected"}
	shadowRefusals   = []string{"subject-mismatch", "external-not-precommitted", "adjudicator-not-independent"}
	shadowErrors     = []string{"duplicate-id", "too-many-findings", "invalid-request-id", "invalid-field", "missing-field", "duplicate-field", "unknown-field", "unsupported-version", "too-large", "malformed", "missing-end", "trailing-data", "not-utf8"}
	shadowCountKeys  = []string{"agreed", "chronwarden-only", "external-only", "unadjudicated", "confirmed", "rejected"}
)

// ShadowFinding is one located finding of one side. Line is "-" when the finding has none.
type ShadowFinding struct{ ID, Path, Severity, Line string }

// ShadowAdjudication is a human verdict on a disagreement. Adjudicator is "-" when the verdict is unadjudicated.
type ShadowAdjudication struct{ Finding, Verdict, Adjudicator string }

// ShadowRequest is one Chronwarden review and one external review of the same subject. ExternalPrecommitted is true only when the host
// recorded the external commitment before the Chronwarden decision was visible to it.
type ShadowRequest struct {
	Request, Subject, ExternalSubject, ChronwardenReviewer, ExternalReviewer string
	ExternalPrecommitted                                                     bool
	ChronwardenFindings, ExternalFindings                                    []ShadowFinding
	Adjudications                                                            []ShadowAdjudication
}

// ShadowPair is an agreement between one finding of each side.
type ShadowPair struct{ Chronwarden, External string }

// ShadowDisagreement is a finding one side reported alone, with its adjudication verdict.
type ShadowDisagreement struct{ Side, Finding, Path, Verdict string }

// ShadowCounts are the response's totals; none of them is a rate.
type ShadowCounts struct {
	Agreed, ChronwardenOnly, ExternalOnly, Unadjudicated, Confirmed, Rejected int
}

// ShadowComparison is a validated response. Status is "accepted", "rejected" or "error"; Code is set unless accepted. An accepted answer
// always says it is not measured and sets Subject, Counts, Agreements and Disagreements.
type ShadowComparison struct {
	Status, Code, Subject string
	Counts                ShadowCounts
	Agreements            []ShadowPair
	Disagreements         []ShadowDisagreement
}

// Encode renders the request exactly as the protocol specifies. Only token shape is checked here; semantic refusals come from the core.
func (request ShadowRequest) Encode() ([]byte, error) {
	if request.Request == "-" || !validToken(request.Request) {
		return nil, errors.New("chronwarden: compare-shadow needs a request id other than \"-\"")
	}
	fields := [][2]string{{"request", request.Request}, {"subject", request.Subject}, {"external-subject", request.ExternalSubject},
		{"chronwarden-reviewer", request.ChronwardenReviewer}, {"external-reviewer", request.ExternalReviewer},
		{"external-precommitted", yesNo(request.ExternalPrecommitted)}}
	var lines []string
	for _, finding := range request.ChronwardenFindings {
		line, err := traceLine("chronwarden-finding", finding.ID, finding.Path, finding.Severity, finding.Line)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, finding := range request.ExternalFindings {
		line, err := traceLine("external-finding", finding.ID, finding.Path, finding.Severity, finding.Line)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, adjudication := range request.Adjudications {
		line, err := traceLine("adjudicate", adjudication.Finding, adjudication.Verdict, adjudication.Adjudicator)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return encode(fields, lines)
}

// ParseComparison validates a compare-shadow response to the request with the given id.
func ParseComparison(data []byte, request string) (ShadowComparison, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return ShadowComparison{}, err
	}
	switch status {
	case "accepted":
		comparison, err := parseComparisonBody(body)
		comparison.Status = status
		return comparison, err
	case "rejected":
		code, err := failureCodeIn(body, shadowRefusals)
		return ShadowComparison{Status: status, Code: code}, err
	case "error":
		code, err := failureCodeIn(body, shadowErrors)
		return ShadowComparison{Status: status, Code: code}, err
	}
	return ShadowComparison{}, fmt.Errorf("chronwarden: compare-shadow cannot answer status %q", status)
}

// parseComparisonBody reads the fixed header, the six counts, the agreements, the disagreements (Chronwarden-only before external-only)
// and the note, and requires the counts to add up to the lines.
func parseComparisonBody(body []string) (ShadowComparison, error) {
	cursor := &lineCursor{lines: body}
	var result ShadowComparison
	var err error
	if result.Subject, err = cursor.required("subject "); err != nil || !validToken(result.Subject) {
		return ShadowComparison{}, fmt.Errorf("chronwarden: compare-shadow subject %q", result.Subject)
	}
	if measured, err := cursor.required("measured "); err != nil || measured != "no" {
		return ShadowComparison{}, errors.New("chronwarden: compare-shadow must say it is not measured")
	}
	if basis, err := cursor.required("not-measured "); err != nil || basis != "public-fixture" {
		return ShadowComparison{}, errors.New("chronwarden: compare-shadow names no non-measured basis")
	}
	counts := map[string]*int{"agreed": &result.Counts.Agreed, "chronwarden-only": &result.Counts.ChronwardenOnly,
		"external-only": &result.Counts.ExternalOnly, "unadjudicated": &result.Counts.Unadjudicated,
		"confirmed": &result.Counts.Confirmed, "rejected": &result.Counts.Rejected}
	for _, key := range shadowCountKeys {
		if *counts[key], err = parseShadowCount(cursor, key); err != nil {
			return ShadowComparison{}, err
		}
	}
	for _, text := range cursor.all("agreement ") {
		pair := strings.Split(text, " ")
		if len(pair) != 2 || !validToken(pair[0]) || !validToken(pair[1]) {
			return ShadowComparison{}, fmt.Errorf("chronwarden: malformed agreement %q", text)
		}
		result.Agreements = append(result.Agreements, ShadowPair{Chronwarden: pair[0], External: pair[1]})
	}
	for _, text := range cursor.all("disagreement ") {
		disagreement, err := parseDisagreement(text)
		if err != nil {
			return ShadowComparison{}, err
		}
		if n := len(result.Disagreements); n > 0 && disagreement.Side == "chronwarden-only" && result.Disagreements[n-1].Side == "external-only" {
			return ShadowComparison{}, errors.New("chronwarden: disagreements list external-only before chronwarden-only")
		}
		result.Disagreements = append(result.Disagreements, disagreement)
	}
	if note, ok := cursor.take("note "); !ok || "note "+note != shadowNote || len(cursor.lines) != 0 {
		return ShadowComparison{}, errors.New("chronwarden: compare-shadow note missing or trailing lines")
	}
	return result, checkComparisonCounts(result)
}

// parseShadowCount reads "<key> <n>" with a canonical decimal count.
func parseShadowCount(cursor *lineCursor, key string) (int, error) {
	text, err := cursor.required(key + " ")
	if err != nil || !isCanonicalDecimal(text) {
		return 0, fmt.Errorf("chronwarden: compare-shadow %s count %q", key, text)
	}
	return strconv.Atoi(text)
}

// parseDisagreement reads "<side> <finding> <path> <verdict>".
func parseDisagreement(text string) (ShadowDisagreement, error) {
	fields := strings.Split(text, " ")
	if len(fields) != 4 || !slices.Contains(shadowSides, fields[0]) || !validToken(fields[1]) || !validToken(fields[2]) ||
		!slices.Contains(shadowVerdicts, fields[3]) {
		return ShadowDisagreement{}, fmt.Errorf("chronwarden: malformed disagreement %q", text)
	}
	return ShadowDisagreement{Side: fields[0], Finding: fields[1], Path: fields[2], Verdict: fields[3]}, nil
}

// checkComparisonCounts requires every total to match the lines it counts.
func checkComparisonCounts(result ShadowComparison) error {
	byVerdict := map[string]int{}
	bySide := map[string]int{}
	for _, disagreement := range result.Disagreements {
		byVerdict[disagreement.Verdict]++
		bySide[disagreement.Side]++
	}
	counts := result.Counts
	if counts.Agreed != len(result.Agreements) || counts.ChronwardenOnly != bySide["chronwarden-only"] ||
		counts.ExternalOnly != bySide["external-only"] || counts.Unadjudicated != byVerdict["unadjudicated"] ||
		counts.Confirmed != byVerdict["confirmed"] || counts.Rejected != byVerdict["rejected"] {
		return fmt.Errorf("chronwarden: compare-shadow counts %+v contradict its lines", counts)
	}
	return nil
}

// admits requires the answer to cover each side's findings exactly once, to name the adjudications sent, and to be for the subject sent.
// ponytail: shape-and-coverage admission only; the core's classification rules are not re-derived here, so re-derive them before a host acts on the status.
func (request ShadowRequest) admits(result ShadowComparison) error {
	if result.Subject != request.Subject || !request.ExternalPrecommitted {
		return errors.New("chronwarden: compare-shadow answers another subject or an external review not committed first")
	}
	side := map[string]map[string]string{"chronwarden": {}, "external": {}}
	for _, finding := range request.ChronwardenFindings {
		side["chronwarden"][finding.ID] = finding.Path
	}
	for _, finding := range request.ExternalFindings {
		side["external"][finding.ID] = finding.Path
	}
	verdict := map[string]string{}
	for _, adjudication := range request.Adjudications {
		verdict[adjudication.Finding] = adjudication.Verdict
	}
	covered := map[string]int{}
	for _, pair := range result.Agreements {
		covered["chronwarden:"+pair.Chronwarden]++
		covered["external:"+pair.External]++
	}
	for _, disagreement := range result.Disagreements {
		key := "chronwarden:"
		if disagreement.Side == "external-only" {
			key = "external:"
		}
		covered[key+disagreement.Finding]++
		want := "unadjudicated"
		if adjudicated, ok := verdict[disagreement.Finding]; ok {
			want = adjudicated
		}
		if disagreement.Verdict != want {
			return fmt.Errorf("chronwarden: %s is %s but the request sent %s", disagreement.Finding, disagreement.Verdict, want)
		}
	}
	return requireCoverage(side, covered)
}

// requireCoverage requires every finding of each side to appear exactly once across agreements and disagreements.
func requireCoverage(side map[string]map[string]string, covered map[string]int) error {
	for name, findings := range side {
		for id := range findings {
			if covered[name+":"+id] != 1 {
				return fmt.Errorf("chronwarden: %s finding %q is answered %d times", name, id, covered[name+":"+id])
			}
		}
	}
	if len(covered) != len(side["chronwarden"])+len(side["external"]) {
		return errors.New("chronwarden: compare-shadow answers a finding the request did not send")
	}
	return nil
}

// admitsRefusal requires a refusal the request actually produces.
func (request ShadowRequest) admitsRefusal(code string) error {
	supported := map[string]bool{
		"subject-mismatch":          request.Subject != request.ExternalSubject,
		"external-not-precommitted": !request.ExternalPrecommitted,
		"adjudicator-not-independent": slices.ContainsFunc(request.Adjudications, func(adjudication ShadowAdjudication) bool {
			return strings.EqualFold(adjudication.Adjudicator, request.ChronwardenReviewer) ||
				strings.EqualFold(adjudication.Adjudicator, request.ExternalReviewer)
		}),
	}
	if !supported[code] {
		return fmt.Errorf("chronwarden: refusal %q is not supported by the request", code)
	}
	return nil
}

// CompareShadow runs "binary evaluation compare-shadow" once, under the shared bounds and fail-closed rules. The external review is
// never ground truth, and a nil error is not a measurement: the answer is always not measured.
func CompareShadow(ctx context.Context, binary *Binary, request ShadowRequest) (ShadowComparison, error) {
	encoded, err := request.Encode()
	if err != nil {
		return ShadowComparison{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"evaluation", "compare-shadow"}, encoded)
	if err != nil {
		return ShadowComparison{}, err
	}
	result, err := ParseComparison(stdout, request.Request)
	if err != nil {
		return ShadowComparison{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return ShadowComparison{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	switch result.Status {
	case "accepted":
		err = request.admits(result)
	case "rejected":
		err = request.admitsRefusal(result.Code)
	}
	if err != nil {
		return ShadowComparison{}, err
	}
	return result, nil
}
