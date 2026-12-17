package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review match-findings wire contract (#58). Chronwarden matches one revision's findings against the lineages the host recorded
// for earlier revisions, so a finding that is carried, re-raised or regressed keeps its history. The host stores the history and
// decides what each outcome means; a match never suppresses or downgrades a finding. This file encodes the request, runs the
// command and admits only an answer that covers each request finding once, names only requested lineages and echoes each severity.
// The fingerprint rules stay Chronwarden's: this client compares no fingerprints.

const fingerprintVersion = "1"

var (
	matchOutcomes = []string{"new", "same", "recurrence", "annotated", "ambiguous"}
	matchSeverity = []string{"low", "medium", "high", "critical"}
	matchErrors   = []string{"duplicate-field", "duplicate-finding", "duplicate-lineage", "invalid-field", "invalid-path",
		"missing-field", "unknown-field", "unsupported-fingerprint-version", "too-large", "too-many-findings",
		"too-many-lineages", "malformed", "missing-end", "trailing-data", "not-utf8"}
)

// FindingRecord is one finding of the revision under review. Lines is "-" or "start-end"; the core validates it and it never
// decides identity. Fingerprint is the host's 64-digit lowercase SHA-256 of the defect identity.
type FindingRecord struct{ ID, Check, Path, Lines, Severity, Fingerprint string }

// LineageRecord is one lineage the host recorded earlier. State is "open", "resolved", "disproven" or "false-positive"; Recurrences
// is the host's count of earlier reappearances, sent as the host holds it.
type LineageRecord struct{ ID, State, Recurrences, Check, Path, Fingerprint string }

// MatchRequest is one revision's findings against the recorded lineages. FingerprintVersion is sent as the host computed it; only
// "1" is accepted by the core.
type MatchRequest struct {
	Request            string
	FingerprintVersion string
	Findings           []FindingRecord
	Lineages           []LineageRecord
}

// FindingMatch is one finding's outcome. Lineage is "-" when there is none. Candidates are set only for an ambiguous outcome,
// in lineage-id order.
type FindingMatch struct {
	Finding, Outcome, Lineage, Recurrences, Severity string
	Candidates                                       []string
}

// MatchVerdict is a validated response. Status is "accepted" or "error"; Code is set unless accepted, and Matches are set only
// when accepted, one per finding, sorted by finding id.
type MatchVerdict struct {
	Status  string
	Code    string
	Matches []FindingMatch
}

// Encode renders the request exactly as the protocol specifies. Only token shape is checked here; the core refuses the rest.
func (request MatchRequest) Encode() ([]byte, error) {
	if request.Request == "-" || !validToken(request.Request) {
		return nil, errors.New("chronwarden: match-findings needs a request id other than \"-\"")
	}
	lines := []string{"fingerprint-version " + request.FingerprintVersion}
	for _, lineage := range request.Lineages {
		line, err := traceLine("lineage", lineage.ID, lineage.State, lineage.Recurrences, lineage.Check, lineage.Path, lineage.Fingerprint)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, finding := range request.Findings {
		line, err := traceLine("finding", finding.ID, finding.Check, finding.Path, finding.Lines, finding.Severity, finding.Fingerprint)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return encode([][2]string{{"request", request.Request}}, lines)
}

// ParseMatches validates a match-findings response to the request with the given id.
func ParseMatches(data []byte, request string) (MatchVerdict, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return MatchVerdict{}, err
	}
	switch status {
	case "accepted":
		matches, err := parseMatchBody(body)
		return MatchVerdict{Status: status, Matches: matches}, err
	case "error":
		code, err := failureCodeIn(body, matchErrors)
		return MatchVerdict{Status: status, Code: code}, err
	}
	return MatchVerdict{}, fmt.Errorf("chronwarden: match-findings cannot answer status %q", status)
}

// parseMatchBody reads one "match" line per finding, strictly sorted by finding id, each ambiguous match followed by its
// "candidate" lines in strictly increasing lineage order. Any other line is refused.
func parseMatchBody(body []string) ([]FindingMatch, error) {
	var matches []FindingMatch
	for _, text := range body {
		fields := strings.Split(text, " ")
		switch fields[0] {
		case "match":
			match, err := parseMatchLine(fields)
			if err != nil {
				return nil, err
			}
			if len(matches) > 0 && match.Finding <= matches[len(matches)-1].Finding {
				return nil, fmt.Errorf("chronwarden: match for %q is out of order or repeated", match.Finding)
			}
			matches = append(matches, match)
		case "candidate":
			if err := addCandidate(matches, fields); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("chronwarden: unexpected match-findings line %q", text)
		}
	}
	for _, match := range matches {
		if (match.Outcome == "ambiguous") != (len(match.Candidates) > 0) {
			return nil, fmt.Errorf("chronwarden: finding %q has candidates for outcome %s", match.Finding, match.Outcome)
		}
	}
	return matches, nil
}

// parseMatchLine reads "match <finding> <outcome> <lineage|-> <recurrences> <severity>".
func parseMatchLine(fields []string) (FindingMatch, error) {
	if len(fields) != 6 || !validToken(fields[1]) || !slices.Contains(matchOutcomes, fields[2]) || !slices.Contains(matchSeverity, fields[5]) {
		return FindingMatch{}, fmt.Errorf("chronwarden: malformed match line %q", strings.Join(fields, " "))
	}
	outcome, lineage, count := fields[2], fields[3], fields[4]
	if (outcome == "new" || outcome == "ambiguous") != (lineage == "-") || (lineage != "-" && !validToken(lineage)) {
		return FindingMatch{}, fmt.Errorf("chronwarden: outcome %s names lineage %q", outcome, lineage)
	}
	if !isDigits(count) || (outcome == "new" && count != "0") {
		return FindingMatch{}, fmt.Errorf("chronwarden: malformed recurrence count %q", count)
	}
	return FindingMatch{Finding: fields[1], Outcome: outcome, Lineage: lineage, Recurrences: count, Severity: fields[5]}, nil
}

// addCandidate reads "candidate <finding> <lineage>" for the last match, which must be an ambiguous one for the same finding.
func addCandidate(matches []FindingMatch, fields []string) error {
	if len(fields) != 3 || len(matches) == 0 || !validToken(fields[2]) {
		return errors.New("chronwarden: malformed candidate line")
	}
	last := &matches[len(matches)-1]
	if last.Finding != fields[1] || last.Outcome != "ambiguous" {
		return fmt.Errorf("chronwarden: candidate %q does not follow an ambiguous match", fields[2])
	}
	if n := len(last.Candidates); n > 0 && fields[2] <= last.Candidates[n-1] {
		return fmt.Errorf("chronwarden: candidate %q is out of order or repeated", fields[2])
	}
	last.Candidates = append(last.Candidates, fields[2])
	return nil
}

// admits requires one match per request finding, each echoing its severity, and every lineage it names to be one the request sent.
// ponytail: shape-and-coverage admission only; the core's classification rules are not re-derived here, so re-derive them before a host acts on the status.
func (request MatchRequest) admits(verdict MatchVerdict) error {
	severity := map[string]string{}
	lineages := map[string]bool{}
	for _, finding := range request.Findings {
		severity[finding.ID] = finding.Severity
	}
	for _, lineage := range request.Lineages {
		lineages[lineage.ID] = true
	}
	if len(verdict.Matches) != len(severity) {
		return fmt.Errorf("chronwarden: %d matches for %d findings", len(verdict.Matches), len(severity))
	}
	for _, match := range verdict.Matches {
		want, ok := severity[match.Finding]
		if !ok || want != match.Severity {
			return fmt.Errorf("chronwarden: match %q is not a requested finding or changes its severity", match.Finding)
		}
		for _, lineage := range append([]string{match.Lineage}, match.Candidates...) {
			if lineage != "-" && !lineages[lineage] {
				return fmt.Errorf("chronwarden: match %q names lineage %q the request did not send", match.Finding, lineage)
			}
		}
	}
	return nil
}

// MatchFindings runs "binary review match-findings" once, under the shared bounds and fail-closed rules. An accepted answer only
// names how findings relate to history; the host decides what each outcome means.
func MatchFindings(ctx context.Context, binary *Binary, request MatchRequest) (MatchVerdict, error) {
	encoded, err := request.Encode()
	if err != nil {
		return MatchVerdict{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "match-findings"}, encoded)
	if err != nil {
		return MatchVerdict{}, err
	}
	result, err := ParseMatches(stdout, request.Request)
	if err != nil {
		return MatchVerdict{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return MatchVerdict{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := request.admits(result); err != nil {
			return MatchVerdict{}, err
		}
	}
	return result, nil
}
