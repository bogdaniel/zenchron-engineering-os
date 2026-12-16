package chronwarden

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// The review-independence wire contract (#25). Chronwarden evaluates a reviewer's independence from every lineage author
// on the host-attested profile, provider and vendor family. This file encodes those facts and checks that the answer is
// well formed and consistent with the request. It does not evaluate independence: the Go lineage checks of OS #1097 stay
// the source of their own behaviour until an accepted Chronwarden release can replace them.

// Participant is an attested identity with its provenance. Provider and VendorFamily are empty when unknown, which can
// never satisfy a dimension that names them.
type Participant struct {
	Actor
	Profile, Provider, VendorFamily string
}

// LineageAuthor is one author of the work under review; LineageID names the run or commit lineage it belongs to.
type LineageAuthor struct {
	LineageID string
	Participant
}

// Independence is a review-independence request. RequiredDimensions are the dimensions policy demands, from profile,
// provider and vendor-family; none is allowed.
type Independence struct {
	Request            string
	RequiredDimensions []string
	Reviewer           Participant
	Authors            []LineageAuthor
}

// IndependenceResult is a validated review-independence response. Standing is independent, not-independent,
// identity-conflict or same-profile-review. Problems lists the failed dimension for each author lineage.
type IndependenceResult struct {
	Status, Code string
	Standing     string
	Reviewer     string
	Satisfied    []string
	Problems     []IndependenceProblem
}

// IndependenceProblem is one failed dimension (or "identity") for one author lineage.
type IndependenceProblem struct{ Dimension, LineageID string }

var (
	independenceDimensions = []string{"profile", "provider", "vendor-family"}
	independenceStandings  = []string{"independent", "not-independent", "identity-conflict", "same-profile-review"}
)

func (participant Participant) tokens() ([]string, error) {
	if !slices.Contains(identityKinds, participant.Kind) {
		return nil, fmt.Errorf("chronwarden: unknown identity kind %q", participant.Kind)
	}
	tokens := []string{participant.ID, participant.Kind, dashIfEmpty(participant.DelegatedBy), participant.Profile,
		dashIfEmpty(participant.Provider), dashIfEmpty(participant.VendorFamily)}
	if slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) {
		return nil, fmt.Errorf("chronwarden: invalid identity %q", participant.ID)
	}
	return tokens, nil
}

// Encode renders the request in one canonical order.
func (independence Independence) Encode() ([]byte, error) {
	for _, dimension := range independence.RequiredDimensions {
		if !slices.Contains(independenceDimensions, dimension) {
			return nil, fmt.Errorf("chronwarden: unknown independence dimension %q", dimension)
		}
	}
	required := "-"
	if len(independence.RequiredDimensions) != 0 {
		required = strings.Join(independence.RequiredDimensions, ",")
	}
	reviewer, err := independence.Reviewer.tokens()
	if err != nil {
		return nil, err
	}
	lines := []string{"reviewer " + strings.Join(reviewer, " ")}
	for _, author := range independence.Authors {
		tokens, err := author.tokens()
		if err != nil || !validToken(author.LineageID) {
			return nil, fmt.Errorf("chronwarden: invalid author %q: %v", author.LineageID, err)
		}
		lines = append(lines, "author "+author.LineageID+" "+strings.Join(tokens, " "))
	}
	return encode([][2]string{{"request", independence.Request}, {"required-dimensions", required}}, lines)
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
		return IndependenceResult{}, fmt.Errorf("chronwarden: independence answer is incomplete")
	}
	standing, ok := strings.CutPrefix(body[0], "independence ")
	reviewer, ok2 := strings.CutPrefix(body[1], "reviewer ")
	if !ok || !ok2 || !slices.Contains(independenceStandings, standing) || !validToken(reviewer) {
		return IndependenceResult{}, fmt.Errorf("chronwarden: malformed independence header %q %q", body[0], body[1])
	}
	result.Standing, result.Reviewer = standing, reviewer
	for _, line := range body[2:] {
		tokens := strings.Fields(line)
		switch {
		case len(tokens) == 2 && tokens[0] == "satisfied" && len(result.Problems) == 0 && slices.Contains(independenceDimensions, tokens[1]):
			if len(result.Satisfied) != 0 && slices.Index(independenceDimensions, tokens[1]) <= slices.Index(independenceDimensions, result.Satisfied[len(result.Satisfied)-1]) {
				return IndependenceResult{}, fmt.Errorf("chronwarden: misordered satisfied line %q", line)
			}
			result.Satisfied = append(result.Satisfied, tokens[1])
		case len(tokens) == 3 && tokens[0] == "problem" && validToken(tokens[2]) &&
			(tokens[1] == "identity" || slices.Contains(independenceDimensions, tokens[1])):
			problem := IndependenceProblem{tokens[1], tokens[2]}
			if slices.Contains(result.Problems, problem) {
				return IndependenceResult{}, fmt.Errorf("chronwarden: repeated problem line %q", line)
			}
			result.Problems = append(result.Problems, problem)
		default:
			return IndependenceResult{}, fmt.Errorf("chronwarden: malformed independence line %q", line)
		}
	}
	return result, nil
}

// EvaluateIndependence runs "binary review independence" once, under the same bounds and fail-closed rules as
// CheckSubject. Callers must require Status "accepted" and Standing "independent"; any other standing is not independence.
func EvaluateIndependence(ctx context.Context, binary *Binary, independence Independence) (IndependenceResult, error) {
	request, err := independence.Encode()
	if err != nil {
		return IndependenceResult{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "independence"}, request)
	if err != nil {
		return IndependenceResult{}, err
	}
	result, err := ParseIndependence(stdout, independence.Request)
	if err != nil {
		return IndependenceResult{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return IndependenceResult{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := independence.admits(result); err != nil {
			return IndependenceResult{}, err
		}
	}
	return result, nil
}

// admits binds an accepted answer to the request. It checks only what the request and the answer fix between them: the
// answer is about this reviewer and these lineages, "independent" carries no problem and satisfies every dimension the
// request required, and every other standing names at least one problem. A substituted binary cannot report independence
// the request's own required dimensions contradict.
func (independence Independence) admits(result IndependenceResult) error {
	if result.Reviewer != independence.Reviewer.ID {
		return fmt.Errorf("chronwarden: independence answer is for reviewer %q, the request sent %q", result.Reviewer, independence.Reviewer.ID)
	}
	for _, problem := range result.Problems {
		if !slices.ContainsFunc(independence.Authors, func(a LineageAuthor) bool { return a.LineageID == problem.LineageID }) {
			return fmt.Errorf("chronwarden: problem names lineage %q the request never sent", problem.LineageID)
		}
	}
	if result.Standing != "independent" {
		if len(result.Problems) == 0 {
			return fmt.Errorf("chronwarden: standing %s names no problem", result.Standing)
		}
		return nil
	}
	if len(result.Problems) != 0 {
		return fmt.Errorf("chronwarden: an independent reviewer has problems %v", result.Problems)
	}
	for _, dimension := range independence.RequiredDimensions {
		if !slices.Contains(result.Satisfied, dimension) {
			return fmt.Errorf("chronwarden: independent without satisfying required dimension %s", dimension)
		}
	}
	// The identity rule needs no required dimension: the reviewer is never independent of an author it is, or that
	// delegated it. This mirrors the core's identities_conflict, so a substituted binary cannot excuse a self-review.
	for _, author := range independence.Authors {
		if independence.Reviewer.ID == author.ID || independence.Reviewer.DelegatedBy == author.ID {
			return fmt.Errorf("chronwarden: reviewer %q is independent of author %q it is or was delegated by", independence.Reviewer.ID, author.ID)
		}
	}
	return nil
}
