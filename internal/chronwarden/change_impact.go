package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// The review-change-impact wire contract (#30). Chronwarden classifies the files a host reports into risk domains; the host
// reads the change and owns whether its file list is the real change. This file encodes those facts, runs the command and
// checks the answer is well formed and cannot lower the risk. The classification rules stay Chronwarden's.

// GoLine is a changed line of the Go file at 1-based position File among the request's files.
type GoLine struct {
	File int
	Text string
}

// ChangeImpact is a review-change-impact request. Status is "complete", "unreadable" or "over-bound"; only "complete"
// carries files.
type ChangeImpact struct {
	Request string
	Status  string
	Files   []string
	GoLines []GoLine
}

// DomainHit is one domain a change falls in and the first sorted path that put it there (empty when not reported).
type DomainHit struct{ Domain, Path string }

// Impact is a validated review-change-impact response. No hits with status "accepted" means documentation only.
type Impact struct {
	Status string
	Code   string
	Hits   []DomainHit
}

// Domains is the risk the host must act on. Any answer that is not an accepted classification, including a refusal,
// a request over the protocol bound or a failed run, is unknown risk and never low risk or documentation only.
func (impact Impact) Domains() []string {
	if impact.Status != "accepted" {
		return []string{"unknown"}
	}
	domains := make([]string, len(impact.Hits))
	for index, hit := range impact.Hits {
		domains[index] = hit.Domain
	}
	return domains
}

const (
	maxImpactFiles    = 1000
	maxImpactLineText = 4096
)

var changeStatuses = []string{"complete", "unreadable", "over-bound"}

// Encode renders the request exactly as the protocol specifies.
func (request ChangeImpact) Encode() ([]byte, error) {
	if !slices.Contains(changeStatuses, request.Status) {
		return nil, fmt.Errorf("chronwarden: unknown change status %q", request.Status)
	}
	if request.Status != "complete" && (len(request.Files) != 0 || len(request.GoLines) != 0) {
		return nil, errors.New("chronwarden: an unreadable or over-bound change carries no files")
	}
	if len(request.Files) > maxImpactFiles {
		return nil, errors.New("chronwarden: more files than the change-impact bound; report the change as over-bound")
	}
	var lines []string
	for _, file := range request.Files {
		if !validToken(file) {
			return nil, fmt.Errorf("chronwarden: invalid change path %q", file)
		}
		lines = append(lines, "file "+file)
	}
	for _, line := range request.GoLines {
		if line.File < 1 || line.File > len(request.Files) || line.Text == "" || len(line.Text) > maxImpactLineText ||
			strings.ContainsFunc(line.Text, func(r rune) bool { return unicode.IsControl(r) }) {
			return nil, fmt.Errorf("chronwarden: invalid go-line for file %d", line.File)
		}
		lines = append(lines, fmt.Sprintf("go-line %d %s", line.File, line.Text))
	}
	return encode([][2]string{{"request", request.Request}, {"change-status", request.Status}}, lines)
}

var impactOrder = []string{"security", "persistence", "concurrency", "ci_policy", "unknown"}

// ParseImpact validates a review-change-impact response to the request with the given id.
func ParseImpact(data []byte, request string) (Impact, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return Impact{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return Impact{Status: status, Code: code}, err
	}
	impact := Impact{Status: status}
	last := -1
	for _, line := range body {
		tokens := strings.Fields(line)
		if len(tokens) != 3 || tokens[0] != "domain" || strings.Join(tokens, " ") != line || !validToken(tokens[2]) {
			return Impact{}, fmt.Errorf("chronwarden: malformed impact line %q", line)
		}
		position := slices.Index(impactOrder, tokens[1])
		if position <= last {
			return Impact{}, fmt.Errorf("chronwarden: unknown or out-of-order impact domain %q", line)
		}
		last = position
		path := tokens[2]
		if path == "-" {
			path = ""
		}
		impact.Hits = append(impact.Hits, DomainHit{Domain: tokens[1], Path: path})
	}
	return impact, nil
}

// Classify runs "binary review change-impact" once, under the same bounds and fail-closed rules as Decide. It returns
// an error only for a run it cannot trust; a refusal is a result whose Domains() is unknown risk.
func Classify(ctx context.Context, binary *Binary, request ChangeImpact) (Impact, error) {
	encoded, err := request.Encode()
	if err != nil {
		return Impact{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "change-impact"}, encoded)
	if err != nil {
		return Impact{}, err
	}
	impact, err := ParseImpact(stdout, request.Request)
	if err != nil {
		return Impact{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[impact.Status] != exitCode {
		return Impact{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, impact.Status)
	}
	if impact.Status == "accepted" {
		if err := request.admits(impact); err != nil {
			return Impact{}, err
		}
	}
	return impact, nil
}

// admits checks what the host can know without re-classifying: a change that was not read whole is unknown risk, and a
// path the answer names is one the request sent.
func (request ChangeImpact) admits(impact Impact) error {
	if request.Status != "complete" && !slices.Equal(impact.Hits, []DomainHit{{Domain: "unknown"}}) {
		return fmt.Errorf("chronwarden: a %s change must classify as unknown risk, got %v", request.Status, impact.Hits)
	}
	for _, hit := range impact.Hits {
		if hit.Path != "" && !slices.Contains(request.Files, hit.Path) {
			return fmt.Errorf("chronwarden: impact names path %q the request did not send", hit.Path)
		}
	}
	return nil
}
