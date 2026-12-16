package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review-independence wire contract (#25). Chronwarden evaluates one reviewer against every author of the candidate's
// lineage from host-attested identities and provider facts. This file encodes those facts, runs the command and checks the
// answer is well formed and answers this request. It does not evaluate independence: what each dimension means is
// Chronwarden's rule, and a standing is evidence for the host, never an authorization.

// IndependenceRequest is a review-independence request: Required names the dimensions the policy requires (profile,
// provider, vendor-family; empty for none), Reviewer the one reviewer and Authors every lineage author.
type IndependenceRequest struct {
	Request  string
	Required []string
	Reviewer struct {
		Actor
		Fact
	}
	Authors []IndependenceAuthor
}

// Problem is one dimension in which the reviewer is not independent of one author ("identity" is an actor conflict).
type Problem struct{ Dimension, Author string }

// IndependenceResult is a validated review-independence response. Standing is "independent", "identity-conflict",
// "same-profile-review" or "not-independent".
type IndependenceResult struct {
	Status    string
	Code      string
	Standing  string
	Reviewer  string
	Satisfied []string
	Problems  []Problem
}

// IsIndependent is true only for an accepted answer whose standing is independent. Every other answer, including a
// refusal or a failed run, is not independent.
func (result IndependenceResult) IsIndependent() bool {
	return result.Status == "accepted" && result.Standing == "independent"
}

var (
	independenceDimensions = []string{"profile", "provider", "vendor-family"}
	independenceStandings  = []string{"independent", "identity-conflict", "same-profile-review", "not-independent"}
)

// Encode renders the request exactly as the protocol specifies.
func (request IndependenceRequest) Encode() ([]byte, error) {
	required := "-"
	if len(request.Required) != 0 {
		for _, dimension := range request.Required {
			if !slices.Contains(independenceDimensions, dimension) {
				return nil, fmt.Errorf("chronwarden: unknown independence dimension %q", dimension)
			}
		}
		required = strings.Join(request.Required, ",")
	}
	if len(request.Authors) == 0 {
		return nil, errors.New("chronwarden: independence needs at least one author")
	}
	reviewer, err := identityTokens(request.Reviewer.Actor, request.Reviewer.Fact)
	if err != nil {
		return nil, err
	}
	lines := []string{"reviewer " + strings.Join(reviewer, " ")}
	for _, author := range request.Authors {
		tokens, err := identityTokens(author.Actor, author.Fact)
		if err != nil {
			return nil, err
		}
		lines = append(lines, "author "+strings.Join(append([]string{author.Lineage}, tokens...), " "))
	}
	for _, line := range lines {
		if slices.ContainsFunc(strings.Fields(line), func(token string) bool { return !validToken(token) }) {
			return nil, fmt.Errorf("chronwarden: invalid independence line %q", line)
		}
	}
	return encode([][2]string{{"request", request.Request}, {"required-dimensions", required}}, lines)
}

// ParseIndependence validates a review-independence response to the request with the given id.
func ParseIndependence(data []byte, request string) (IndependenceResult, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return IndependenceResult{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return IndependenceResult{Status: status, Code: code}, err
	}
	result := IndependenceResult{Status: status}
	if len(body) < 2 {
		return IndependenceResult{}, errors.New("chronwarden: independence answer has no standing or reviewer")
	}
	standing, ok := strings.CutPrefix(body[0], "independence ")
	reviewer, ok2 := strings.CutPrefix(body[1], "reviewer ")
	if !ok || !ok2 || !slices.Contains(independenceStandings, standing) || !validToken(reviewer) {
		return IndependenceResult{}, errors.New("chronwarden: malformed independence standing or reviewer")
	}
	result.Standing, result.Reviewer = standing, reviewer
	for _, line := range body[2:] {
		tokens := strings.Fields(line)
		switch {
		case len(tokens) == 2 && tokens[0] == "satisfied" && slices.Contains(independenceDimensions, tokens[1]) &&
			len(result.Problems) == 0 && !slices.Contains(result.Satisfied, tokens[1]):
			result.Satisfied = append(result.Satisfied, tokens[1])
		case len(tokens) == 3 && tokens[0] == "problem" && validToken(tokens[2]) &&
			(tokens[1] == "identity" || slices.Contains(independenceDimensions, tokens[1])):
			result.Problems = append(result.Problems, Problem{Dimension: tokens[1], Author: tokens[2]})
		default:
			return IndependenceResult{}, fmt.Errorf("chronwarden: malformed independence line %q", line)
		}
		if strings.Join(tokens, " ") != line {
			return IndependenceResult{}, fmt.Errorf("chronwarden: malformed independence line %q", line)
		}
	}
	if (standing == "independent") != (len(result.Problems) == 0) {
		return IndependenceResult{}, errors.New("chronwarden: independence standing contradicts its problems")
	}
	return result, nil
}

// Independence runs "binary review independence" once, under the same bounds and fail-closed rules as Decide. A nil error
// does not make the reviewer independent: callers must require IsIndependent.
func Independence(ctx context.Context, binary *Binary, request IndependenceRequest) (IndependenceResult, error) {
	encoded, err := request.Encode()
	if err != nil {
		return IndependenceResult{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "independence"}, encoded)
	if err != nil {
		return IndependenceResult{}, err
	}
	result, err := ParseIndependence(stdout, request.Request)
	if err != nil {
		return IndependenceResult{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return IndependenceResult{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := request.admits(result); err != nil {
			return IndependenceResult{}, err
		}
	}
	return result, nil
}

// admits checks what the host can know without evaluating: the answer is for the reviewer it sent, names only authors it
// sent (a problem names the author's lineage id), and an independent standing satisfies every dimension the policy required.
func (request IndependenceRequest) admits(result IndependenceResult) error {
	if result.Reviewer != request.Reviewer.ID {
		return fmt.Errorf("chronwarden: independence is for reviewer %q, the request sent %q", result.Reviewer, request.Reviewer.ID)
	}
	for _, problem := range result.Problems {
		if !slices.ContainsFunc(request.Authors, func(a IndependenceAuthor) bool { return a.Lineage == problem.Author }) {
			return fmt.Errorf("chronwarden: independence names lineage %q the request did not send", problem.Author)
		}
	}
	if result.Standing == "independent" {
		for _, dimension := range request.Required {
			if !slices.Contains(result.Satisfied, dimension) {
				return fmt.Errorf("chronwarden: reviewer is independent but dimension %s is not satisfied", dimension)
			}
		}
	}
	return nil
}
