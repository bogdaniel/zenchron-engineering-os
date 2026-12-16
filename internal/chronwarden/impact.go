package chronwarden

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The change-impact wire contract (#30). Chronwarden classifies the files a host reports into risk domains; the host reads
// the change, so whether the list is the real change is its fact, not Chronwarden's. This file encodes the list and checks
// that the answer is well formed and answers this request. It does not classify: the Go classifier of OS #1096 stays the
// source of its own behaviour until an accepted Chronwarden release can replace it.

// ChangeImpact is a change-impact request. Status is "complete", "unreadable" or "over-bound"; the last two carry no files.
// GoLines are the changed lines of a Go file, with File the 1-based position among Files.
type ChangeImpact struct {
	Request string
	Status  string
	Files   []string
	GoLines []GoLine
}

// GoLine is one changed line of a Go file, used for the concurrency rule.
type GoLine struct {
	File int
	Text string
}

// Domain is one risk domain and the first path, in sorted path order, that put the change in it ("" when the path is too
// long or not representable). A path may be longer than an identifier and may be non-ASCII.
type Domain struct{ Name, Path string }

// ImpactResult is a validated change-impact response.
type ImpactResult struct {
	Status, Code string
	Domains      []Domain
}

var (
	// impactDomains are the domains in the order the core writes them; unknown means a changed file no rule covers.
	impactDomains = []string{"security", "persistence", "concurrency", "ci_policy", "unknown"}
	impactStatus  = []string{"complete", "unreadable", "over-bound"}
)

// Encode renders the request in one canonical order.
func (impact ChangeImpact) Encode() ([]byte, error) {
	if !slices.Contains(impactStatus, impact.Status) {
		return nil, fmt.Errorf("chronwarden: unknown change status %q", impact.Status)
	}
	if impact.Status != "complete" && (len(impact.Files) != 0 || len(impact.GoLines) != 0) {
		return nil, fmt.Errorf("chronwarden: a %s change carries no files", impact.Status)
	}
	var lines []string
	for _, path := range impact.Files {
		if !validLineText(path) {
			return nil, fmt.Errorf("chronwarden: invalid changed path %q", path)
		}
		lines = append(lines, "file "+path)
	}
	for _, line := range impact.GoLines {
		if line.File < 1 || line.File > len(impact.Files) || !validLineText(line.Text) {
			return nil, fmt.Errorf("chronwarden: invalid go-line for file %d", line.File)
		}
		lines = append(lines, "go-line "+strconv.Itoa(line.File)+" "+line.Text)
	}
	return encode([][2]string{{"request", impact.Request}, {"change-status", impact.Status}}, lines)
}

// validLineText admits one line of UTF-8 text without control characters; the core decides what it means.
func validLineText(text string) bool {
	return text != "" && utf8.ValidString(text) && !strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r == 0x7f })
}

// ParseImpact validates a change-impact response to the request with the given id.
func ParseImpact(data []byte, request string) (ImpactResult, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return ImpactResult{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return ImpactResult{Status: status, Code: code}, err
	}
	result := ImpactResult{Status: status}
	last := -1
	for _, line := range body {
		parts := strings.SplitN(line, " ", 3)
		if len(parts) != 3 || parts[0] != "domain" || !validLineText(parts[2]) {
			return ImpactResult{}, fmt.Errorf("chronwarden: malformed domain line %q", line)
		}
		position := slices.Index(impactDomains, parts[1])
		if position <= last {
			return ImpactResult{}, fmt.Errorf("chronwarden: unknown or misordered domain line %q", line)
		}
		last = position
		result.Domains = append(result.Domains, Domain{parts[1], emptyIfDash(parts[2])})
	}
	return result, nil
}

// ClassifyImpact runs "binary review change-impact" once, under the same bounds and fail-closed rules as CheckSubject.
func ClassifyImpact(ctx context.Context, binary *Binary, impact ChangeImpact) (ImpactResult, error) {
	request, err := impact.Encode()
	if err != nil {
		return ImpactResult{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "change-impact"}, request)
	if err != nil {
		return ImpactResult{}, err
	}
	result, err := ParseImpact(stdout, impact.Request)
	if err != nil {
		return ImpactResult{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return ImpactResult{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := impact.admits(result); err != nil {
			return ImpactResult{}, err
		}
	}
	return result, nil
}

// admits binds an accepted answer to the request: a change the host could not read or bound is unknown risk and nothing
// else, and a named path is one the request sent. Which domain a path belongs to is Chronwarden's decision.
func (impact ChangeImpact) admits(result ImpactResult) error {
	if impact.Status != "complete" {
		if !slices.Equal(result.Domains, []Domain{{"unknown", ""}}) {
			return fmt.Errorf("chronwarden: a %s change is unknown risk, got %v", impact.Status, result.Domains)
		}
		return nil
	}
	for _, domain := range result.Domains {
		if domain.Path != "" && !slices.Contains(impact.Files, domain.Path) {
			return fmt.Errorf("chronwarden: domain %s names path %q the request never sent", domain.Name, domain.Path)
		}
	}
	return nil
}
