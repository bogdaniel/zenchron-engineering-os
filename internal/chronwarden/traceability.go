package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review check-traceability wire contract (#55). Chronwarden classifies each host-supplied requirement by the code and
// test links the host mapped to it. A traced requirement is the host's reported coverage: it is not approval, not protected
// evidence and not an input to review decide. This file encodes the request, runs the command and admits only a shape-valid
// answer that covers exactly the requested requirements. It does not re-derive the statuses.

const traceSchema = "1"

var (
	traceStatuses  = []string{"traced", "untraced", "untested", "stale", "unknown"}
	traceRefusals  = []string{"duplicate-requirement", "unknown-requirement"}
	traceErrors    = []string{"invalid-field", "missing-field", "unknown-field", "duplicate-field", "no-requirements", "too-large", "too-many-requirements", "malformed", "missing-end", "trailing-data", "not-utf8", "unsupported-version"}
	traceLinkKinds = []string{"code", "test"}
)

// TraceRequirement is one requirement: ID names it and Digest is the lowercase SHA-256 of its current text, or "-".
type TraceRequirement struct{ ID, Digest string }

// TraceLink maps a requirement to an artifact. Status is "linked" or "inferred"; Kind is "code" or "test". RecordedDigest is the
// artifact digest the host recorded; CurrentDigest is its digest now, or "-" when the path is absent. EvidenceID is the evidence
// the host holds for it, or "-". RequirementDigest is the digest the link was recorded against.
type TraceLink struct {
	Requirement, RequirementDigest, Status, Kind, Path, RecordedDigest, CurrentDigest, EvidenceID string
}

// TraceEvidence states whether a declared evidence id is present; State is "present" or "absent".
type TraceEvidence struct{ ID, State string }

// TraceRequest is one traceability question. Malformed digests, statuses and kinds are not refused here: the core answers them
// as unknown requirements, so they pass through unchanged.
type TraceRequest struct {
	Request      string
	Requirements []TraceRequirement
	Links        []TraceLink
	Evidence     []TraceEvidence
}

// TraceRequirementStatus is one requirement's status in the response.
type TraceRequirementStatus struct{ ID, Status string }

// TraceVerdict is a validated response. Status is "accepted", "rejected" or "error"; Code is set unless accepted. Verdict is
// "complete" or "incomplete" and Requirements are set only when accepted, sorted by id.
type TraceVerdict struct {
	Status       string
	Code         string
	Verdict      string
	Requirements []TraceRequirementStatus
}

// Encode renders the request exactly as the protocol specifies. Only token shape is checked here; semantic refusals come from the core.
func (request TraceRequest) Encode() ([]byte, error) {
	if request.Request == "-" || !validToken(request.Request) {
		return nil, errors.New("chronwarden: check-traceability needs a request id other than \"-\"")
	}
	lines := make([]string, 0, len(request.Requirements)+len(request.Links)+len(request.Evidence)+1)
	lines = append(lines, "trace-schema "+traceSchema)
	for _, requirement := range request.Requirements {
		line, err := traceLine("requirement", requirement.ID, requirement.Digest)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, link := range request.Links {
		line, err := traceLine("link", link.Requirement, link.RequirementDigest, link.Status, link.Kind, link.Path,
			link.RecordedDigest, link.CurrentDigest, link.EvidenceID)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, evidence := range request.Evidence {
		line, err := traceLine("evidence", evidence.ID, evidence.State)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return encode([][2]string{{"request", request.Request}}, lines)
}

// traceLine joins a keyword and its tokens, refusing any token the core would treat as a framing error.
func traceLine(keyword string, tokens ...string) (string, error) {
	for _, token := range tokens {
		if !validToken(token) {
			return "", fmt.Errorf("chronwarden: %s token %q must be 1-200 visible ASCII characters", keyword, token)
		}
	}
	return strings.Join(append([]string{keyword}, tokens...), " "), nil
}

// ParseTraceability validates a check-traceability response to the request with the given id.
func ParseTraceability(data []byte, request string) (TraceVerdict, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return TraceVerdict{}, err
	}
	switch status {
	case "accepted":
		verdict, err := parseTraceBody(body)
		verdict.Status = status
		return verdict, err
	case "rejected":
		code, err := failureCodeIn(body, traceRefusals)
		return TraceVerdict{Status: status, Code: code}, err
	case "error":
		code, err := failureCodeIn(body, traceErrors)
		return TraceVerdict{Status: status, Code: code}, err
	}
	return TraceVerdict{}, fmt.Errorf("chronwarden: check-traceability cannot answer status %q", status)
}

// parseTraceBody reads "verdict complete|incomplete" then one "requirement <id> <status>" line per requirement, strictly sorted
// by id. The verdict must be complete exactly when every requirement is traced.
func parseTraceBody(body []string) (TraceVerdict, error) {
	if len(body) < 2 {
		return TraceVerdict{}, errors.New("chronwarden: check-traceability has no requirement lines")
	}
	verdict, ok := strings.CutPrefix(body[0], "verdict ")
	if !ok || (verdict != "complete" && verdict != "incomplete") {
		return TraceVerdict{}, fmt.Errorf("chronwarden: malformed check-traceability verdict %q", body)
	}
	result := TraceVerdict{Verdict: verdict}
	allTraced := true
	for index, text := range body[1:] {
		requirement, err := parseTraceRequirement(text)
		if err != nil {
			return TraceVerdict{}, err
		}
		if index > 0 && requirement.ID <= result.Requirements[index-1].ID {
			return TraceVerdict{}, fmt.Errorf("chronwarden: requirement %q is out of order or repeated", requirement.ID)
		}
		allTraced = allTraced && requirement.Status == "traced"
		result.Requirements = append(result.Requirements, requirement)
	}
	if (verdict == "complete") != allTraced {
		return TraceVerdict{}, fmt.Errorf("chronwarden: verdict %s contradicts the requirement statuses", verdict)
	}
	return result, nil
}

func parseTraceRequirement(text string) (TraceRequirementStatus, error) {
	fields := strings.Split(text, " ")
	if len(fields) != 3 || fields[0] != "requirement" || !validToken(fields[1]) || !slices.Contains(traceStatuses, fields[2]) {
		return TraceRequirementStatus{}, fmt.Errorf("chronwarden: malformed requirement line %q", text)
	}
	return TraceRequirementStatus{ID: fields[1], Status: fields[2]}, nil
}

// admits requires exactly one status for each requested requirement, so no requirement can go unanswered or be invented.
// ponytail: shape-and-coverage admission only; the core's classification rules are not re-derived here, so re-derive them before a host acts on the status.
func (request TraceRequest) admits(verdict TraceVerdict) error {
	want := make([]string, 0, len(request.Requirements))
	for _, requirement := range request.Requirements {
		want = append(want, requirement.ID)
	}
	slices.Sort(want)
	got := make([]string, 0, len(verdict.Requirements))
	for _, requirement := range verdict.Requirements {
		got = append(got, requirement.ID)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("chronwarden: traceability answers %v, the request names %v", got, want)
	}
	return nil
}

// admitsRefusal requires a refusal the request actually supports.
func (request TraceRequest) admitsRefusal(code string) error {
	declared := map[string]bool{}
	repeated := false
	for _, requirement := range request.Requirements {
		repeated = repeated || declared[requirement.ID]
		declared[requirement.ID] = true
	}
	undeclared := slices.ContainsFunc(request.Links, func(link TraceLink) bool { return !declared[link.Requirement] })
	supported := map[string]bool{"duplicate-requirement": repeated, "unknown-requirement": undeclared}
	if !supported[code] {
		return fmt.Errorf("chronwarden: refusal %q is not supported by the request", code)
	}
	return nil
}

// CheckTraceability runs "binary review check-traceability" once, under the shared bounds and fail-closed rules. A nil error does
// not make a requirement traced: a traced status is the host's reported coverage only.
func CheckTraceability(ctx context.Context, binary *Binary, request TraceRequest) (TraceVerdict, error) {
	encoded, err := request.Encode()
	if err != nil {
		return TraceVerdict{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "check-traceability"}, encoded)
	if err != nil {
		return TraceVerdict{}, err
	}
	result, err := ParseTraceability(stdout, request.Request)
	if err != nil {
		return TraceVerdict{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return TraceVerdict{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	switch result.Status {
	case "accepted":
		err = request.admits(result)
	case "rejected":
		err = request.admitsRefusal(result.Code)
	}
	if err != nil {
		return TraceVerdict{}, err
	}
	return result, nil
}
