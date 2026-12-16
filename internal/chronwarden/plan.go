package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The review-plan wire contract (#49). Chronwarden plans the role invocations a subject still owes, or decides once every
// required role has a result; this file encodes the host's facts and checks that the answer is an answer to this request.
// The host compiles the required roles, runs each invocation and admits each result. Nothing here schedules or executes.

// Contract is the digest of one role's contract; the host sends exactly one per required role.
type Contract struct{ Role, Digest string }

// Attempt is a host-reported result of one invocation. Outcome is "completed", "failed" or "timeout"; a failed or
// timed-out attempt never satisfies its role.
type Attempt struct{ Key, Role, Outcome string }

// AdmittedResult is a completed result an earlier plan admitted for this same subject, policy and material.
type AdmittedResult struct{ Key, Role string }

// Plan is a review-plan request. The embedded Review carries the shared facts and must leave CompletedRoles empty: the
// plan completes a role only from a completed attempt or an admitted result.
type Plan struct {
	Review
	PolicyDigest, PolicyRevision, Material string
	Contracts                              []Contract
	Impact                                 []string
	Admitted                               []AdmittedResult
	Attempts                               []Attempt
}

// Invocation is one owed role invocation: the host runs it and reports an Attempt with the same Key.
type Invocation struct{ Role, Contract, Material, PolicyDigest, PolicyRevision, Subject, Key string }

// PlanResult is a validated review-plan response. Pending lists the owed invocations; Decision is set when the plan
// decided. Both are empty for a rejected or error response.
type PlanResult struct {
	Status, Code string
	Missing      []string
	Pending      []Invocation
	Decision     *Decision
}

var attemptOutcomes = []string{"completed", "failed", "timeout"}

// maxKeyLength bounds an invocation key: the core issues it as a length-prefixed encoding of the whole invocation, which
// is longer than an identifier. The request as a whole stays under the protocol bound.
const maxKeyLength = 1024

func validKey(value string) bool { return validTokenWithin(value, maxKeyLength) }

// Encode renders the request in one canonical order.
func (plan Plan) Encode() ([]byte, error) {
	if len(plan.CompletedRoles) != 0 {
		return nil, errors.New("chronwarden: a plan completes roles from attempts, not from completed-roles")
	}
	fields := [][2]string{{"policy-digest", plan.PolicyDigest}, {"policy-revision", plan.PolicyRevision}, {"material", plan.Material}}
	var lines []string
	add := func(key string, tokens ...string) error {
		if slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) {
			return fmt.Errorf("chronwarden: invalid %s line %q", key, strings.Join(tokens, " "))
		}
		lines = append(lines, key+" "+strings.Join(tokens, " "))
		return nil
	}
	for _, contract := range plan.Contracts {
		if err := add("contract", contract.Role, contract.Digest); err != nil {
			return nil, err
		}
	}
	for _, domain := range plan.Impact {
		if err := add("impact", domain); err != nil {
			return nil, err
		}
	}
	keyed := func(key, invocationKey string, tokens ...string) error {
		if !validKey(invocationKey) || slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) {
			return fmt.Errorf("chronwarden: invalid %s line %q", key, invocationKey)
		}
		lines = append(lines, key+" "+invocationKey+" "+strings.Join(tokens, " "))
		return nil
	}
	for _, admitted := range plan.Admitted {
		if err := keyed("admitted", admitted.Key, admitted.Role); err != nil {
			return nil, err
		}
	}
	for _, attempt := range plan.Attempts {
		if !slices.Contains(attemptOutcomes, attempt.Outcome) {
			return nil, fmt.Errorf("chronwarden: unknown attempt outcome %q", attempt.Outcome)
		}
		if err := keyed("attempt", attempt.Key, attempt.Role, attempt.Outcome); err != nil {
			return nil, err
		}
	}
	return plan.Review.encode(fields, nil, lines)
}

// ParsePlan validates a review-plan response to the request with the given id.
func ParsePlan(data []byte, request string) (PlanResult, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return PlanResult{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return PlanResult{Status: status, Code: code}, err
	}
	if len(body) == 0 {
		return PlanResult{}, errors.New("chronwarden: plan has no outcome")
	}
	switch body[0] {
	case "plan decided":
		decision, err := decisionFromBody(status, body[1:])
		return PlanResult{Status: status, Decision: &decision}, err
	case "plan pending":
		return parsePending(status, body[1:])
	}
	return PlanResult{}, fmt.Errorf("chronwarden: malformed plan outcome %q", body[0])
}

func parsePending(status string, body []string) (PlanResult, error) {
	result := PlanResult{Status: status}
	for _, line := range body {
		key, value, _ := strings.Cut(line, " ")
		tokens := strings.Fields(value)
		switch {
		case key == "missing-role" && len(tokens) == 1 && slices.Contains(roles, tokens[0]) && len(result.Pending) == 0:
			result.Missing = append(result.Missing, tokens[0])
		case key == "invocation" && len(tokens) == 7 && slices.Contains(roles, tokens[0]):
			result.Pending = append(result.Pending, Invocation{tokens[0], tokens[1], tokens[2], tokens[3], tokens[4], tokens[5], tokens[6]})
		default:
			return PlanResult{}, fmt.Errorf("chronwarden: malformed plan line %q", line)
		}
	}
	return result, nil
}

// PlanReview runs "binary review plan" once, under the same bounds and fail-closed rules as CheckSubject. Callers must require
// Status "accepted", run each pending invocation, and approve only a decided plan whose Decision verdict is "approve".
func PlanReview(ctx context.Context, binary *Binary, plan Plan) (PlanResult, error) {
	request, err := plan.Encode()
	if err != nil {
		return PlanResult{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "plan"}, request)
	if err != nil {
		return PlanResult{}, err
	}
	result, err := ParsePlan(stdout, plan.Request)
	if err != nil {
		return PlanResult{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return PlanResult{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := plan.admits(result); err != nil {
			return PlanResult{}, err
		}
	}
	return result, nil
}

// satisfied are the required roles a completed attempt or an admitted result covers.
func (plan Plan) satisfied() []string {
	var done []string
	for _, role := range plan.RequiredRoles {
		completed := slices.ContainsFunc(plan.Attempts, func(a Attempt) bool { return a.Role == role && a.Outcome == "completed" })
		admitted := slices.ContainsFunc(plan.Admitted, func(a AdmittedResult) bool { return a.Role == role })
		if completed || admitted {
			done = append(done, role)
		}
	}
	return done
}

// admits binds an accepted plan to the request, so a buggy or substituted binary cannot owe a role that is not required,
// ask for a result already given, change an invocation's contract, material or policy, or issue a new key for a retry.
func (plan Plan) admits(result PlanResult) error {
	done := plan.satisfied()
	var owed []string
	for _, role := range roles {
		if slices.Contains(plan.RequiredRoles, role) && !slices.Contains(done, role) {
			owed = append(owed, role)
		}
	}
	if result.Decision != nil {
		if len(owed) != 0 {
			return fmt.Errorf("chronwarden: plan decided while %v are still owed", owed)
		}
		decided := plan.Review
		decided.CompletedRoles = plan.RequiredRoles
		return decided.admits(*result.Decision)
	}
	if len(owed) == 0 || !slices.Equal(result.Missing, owed) {
		return fmt.Errorf("chronwarden: plan lists owed roles %v, want %v", result.Missing, owed)
	}
	if len(result.Pending) != len(owed) {
		return fmt.Errorf("chronwarden: plan issues %d invocations for %d owed roles", len(result.Pending), len(owed))
	}
	for i, invocation := range result.Pending {
		if err := plan.admitsInvocation(invocation, owed[i]); err != nil {
			return err
		}
	}
	return nil
}

// subjectToken is the core's length-prefixed identity of the plan's subject, which every invocation binds. Chronwarden
// computes it the same way, so an invocation for another repository, revision or mode cannot be admitted.
func (plan Plan) subjectToken() string {
	var mode string
	switch plan.Mode {
	case "delivery":
		mode = lengthPrefixed("delivery", plan.Run, plan.RunHead)
	case "standalone":
		mode = lengthPrefixed("standalone", strconv.FormatUint(plan.PullRequest, 10))
	default:
		mode = lengthPrefixed(plan.Mode)
	}
	return lengthPrefixed(plan.Repository, plan.Target, plan.Head, plan.Base, plan.MergeBase, plan.Tree, mode)
}

// lengthPrefixed writes each field as its byte length, a colon and its bytes, as the core's invocation encoding does.
func lengthPrefixed(fields ...string) string {
	var out strings.Builder
	for _, field := range fields {
		fmt.Fprintf(&out, "%d:%s", len(field), field)
	}
	return out.String()
}

func (plan Plan) admitsInvocation(invocation Invocation, role string) error {
	index := slices.IndexFunc(plan.Contracts, func(c Contract) bool { return c.Role == role })
	switch {
	case invocation.Role != role:
		return fmt.Errorf("chronwarden: plan issues an invocation for %s, want %s", invocation.Role, role)
	case index < 0 || invocation.Contract != plan.Contracts[index].Digest:
		return fmt.Errorf("chronwarden: invocation for %s names a contract the request did not send", role)
	case invocation.Subject != plan.subjectToken():
		return fmt.Errorf("chronwarden: invocation for %s binds another subject than the request", role)
	case invocation.Material != plan.Material || invocation.PolicyDigest != plan.PolicyDigest || invocation.PolicyRevision != plan.PolicyRevision:
		return fmt.Errorf("chronwarden: invocation for %s binds another material or policy than the request", role)
	case !validKey(invocation.Key):
		return fmt.Errorf("chronwarden: invocation for %s has a key the host cannot report back", role)
	}
	// A retry must reuse the key of the attempt that did not complete, or the retry would not deduplicate.
	for _, attempt := range plan.Attempts {
		if attempt.Role == role && attempt.Key != invocation.Key {
			return fmt.Errorf("chronwarden: invocation for %s has key %q, but its attempt was for %q", role, invocation.Key, attempt.Key)
		}
	}
	return nil
}
