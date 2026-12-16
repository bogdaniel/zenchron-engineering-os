package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review-plan wire contract (#49, partial). The host compiles the required roles, the contracts and the policy,
// runs each invocation and reports every result as a fact; Chronwarden answers either with the invocations still owed or,
// once every required role has a result, with the one decision path review decide uses. This file encodes the host's
// facts, runs the command, and checks that the answer is well formed and answers this request. It does not schedule,
// derive roles or decide: a plan that decided while a role is still owed is refused here.

// Contract is the digest of the role contract a required role is invoked under.
type Contract struct{ Role, Digest string }

// Attempt is a host-reported result of one invocation: Outcome is "completed", "failed" or "timeout". A failed or
// timed-out attempt never satisfies its role.
type Attempt struct{ Key, Role, Outcome string }

// Admitted is a result an earlier plan admitted for this same subject, policy and material.
type Admitted struct{ Key, Role string }

// Fact is the host-attested provider facts of one actor; an unknown provider or vendor family is empty (sent as "-").
type Fact struct{ Profile, Provider, VendorFamily string }

// IndependenceAuthor is the lineage author of the candidate and Fact its provider facts.
type IndependenceAuthor struct {
	Lineage string
	Actor
	Fact
}

// IndependenceReviewer is the reviewer of Role and Fact its provider facts.
type IndependenceReviewer struct {
	Role string
	Actor
	Fact
}

// Plan is a review-plan request. Review.CompletedRoles must stay empty. The independence facts are required exactly
// when Review.Policy.Independence names dimensions and every required role has a result.
type Plan struct {
	Review
	PolicyDigest, PolicyRevision, Material string
	Contracts                              []Contract
	Impact                                 []string
	Admitted                               []Admitted
	Attempts                               []Attempt
	Authors                                []IndependenceAuthor
	Reviewers                              []IndependenceReviewer
}

var attemptOutcomes = []string{"completed", "failed", "timeout"}

// maxKeyLength bounds an invocation key and its subject encoding. Chronwarden's key is a length-prefixed text of the
// whole invocation (about 400 characters for a standalone subject), longer than an ordinary token, and the core bounds it
// only by the request cap. ponytail: opaque text kept whole, bounded here at 2048; hash it in the core if keys must be short.
const maxKeyLength = 2048

func validKey(value string) bool {
	if value == "" || len(value) > maxKeyLength {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool { return r < '!' || r > '~' })
}

// Encode renders the request exactly as the protocol specifies, in one canonical order.
func (plan Plan) Encode() ([]byte, error) { return plan.Review.encode(&plan) }

func (plan Plan) lines() ([]string, error) {
	var out []string
	add := func(key string, tokens ...string) error {
		if slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) {
			return fmt.Errorf("chronwarden: invalid %s line %q", key, strings.Join(tokens, " "))
		}
		out = append(out, key+" "+strings.Join(tokens, " "))
		return nil
	}
	addKeyed := func(key, invocation string, tokens ...string) error {
		if !validKey(invocation) {
			return fmt.Errorf("chronwarden: invalid %s key", key)
		}
		if err := add(key, tokens...); err != nil {
			return err
		}
		out[len(out)-1] = key + " " + invocation + " " + strings.Join(tokens, " ")
		return nil
	}
	for _, contract := range plan.Contracts {
		if !slices.Contains(roles, contract.Role) {
			return nil, fmt.Errorf("chronwarden: contract for unknown role %q", contract.Role)
		}
		if err := add("contract", contract.Role, contract.Digest); err != nil {
			return nil, err
		}
	}
	for _, domain := range plan.Impact {
		if err := add("impact", domain); err != nil {
			return nil, err
		}
	}
	for _, admitted := range plan.Admitted {
		if err := addKeyed("admitted", admitted.Key, admitted.Role); err != nil {
			return nil, err
		}
	}
	for _, attempt := range plan.Attempts {
		if !slices.Contains(attemptOutcomes, attempt.Outcome) || !slices.Contains(roles, attempt.Role) {
			return nil, fmt.Errorf("chronwarden: attempt %q has an unknown role or outcome", attempt.Key)
		}
		if err := addKeyed("attempt", attempt.Key, attempt.Role, attempt.Outcome); err != nil {
			return nil, err
		}
	}
	for _, author := range plan.Authors {
		tokens, err := identityTokens(author.Actor, author.Fact)
		if err != nil {
			return nil, err
		}
		if err := add("independence-author", append([]string{author.Lineage}, tokens...)...); err != nil {
			return nil, err
		}
	}
	for _, reviewer := range plan.Reviewers {
		tokens, err := identityTokens(reviewer.Actor, reviewer.Fact)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(roles, reviewer.Role) {
			return nil, fmt.Errorf("chronwarden: independence reviewer for unknown role %q", reviewer.Role)
		}
		if err := add("independence-reviewer", append([]string{reviewer.Role}, tokens...)...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func identityTokens(actor Actor, fact Fact) ([]string, error) {
	if actor.ID == "-" || actor.DelegatedBy == "-" || actor.DelegatedBy == actor.ID || !slices.Contains(identityKinds, actor.Kind) ||
		fact.Profile == "" || fact.Profile == "-" {
		return nil, fmt.Errorf("chronwarden: invalid independence identity %q", actor.ID)
	}
	return []string{actor.ID, actor.Kind, dashIfEmpty(actor.DelegatedBy), fact.Profile, dashIfEmpty(fact.Provider),
		dashIfEmpty(fact.VendorFamily)}, nil
}

// Invocation is one role invocation the plan still owes. Key is the deterministic idempotency key: two plans with the
// same key are the same invocation, and the host reports its result as an attempt with that key.
type Invocation struct {
	Role, Contract, Material, PolicyDigest, PolicyRevision, Subject, Key string
}

// PlanResult is a validated review-plan response. Decision is set for a decided plan, Invocations for a pending one.
type PlanResult struct {
	Status      string
	Code        string
	Pending     bool
	Missing     []string
	Invocations []Invocation
	Decision    *Decision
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
		return PlanResult{}, errors.New("chronwarden: plan response has no state")
	}
	switch body[0] {
	case "plan decided":
		framed := protocol + "\nrequest " + request + "\nstatus accepted\n" + strings.Join(body[1:], "\n") + "\nend\n"
		decision, err := ParseDecision([]byte(framed), request)
		if err != nil {
			return PlanResult{}, err
		}
		return PlanResult{Status: status, Decision: &decision}, nil
	case "plan pending":
		return parsePending(body[1:])
	}
	return PlanResult{}, fmt.Errorf("chronwarden: malformed plan state %q", body[0])
}

func parsePending(body []string) (PlanResult, error) {
	result := PlanResult{Status: "accepted", Pending: true}
	for _, line := range body {
		key, value, ok := strings.Cut(line, " ")
		tokens := strings.Fields(value)
		if !ok || strings.Join(tokens, " ") != value || slices.ContainsFunc(tokens, func(token string) bool { return !validKey(token) }) {
			return PlanResult{}, fmt.Errorf("chronwarden: malformed plan line %q", line)
		}
		switch {
		case key == "missing-role" && len(tokens) == 1 && len(result.Invocations) == 0 && slices.Contains(roles, tokens[0]):
			result.Missing = append(result.Missing, tokens[0])
		case key == "invocation" && len(tokens) == 7 && slices.Contains(roles, tokens[0]):
			result.Invocations = append(result.Invocations, Invocation{Role: tokens[0], Contract: tokens[1], Material: tokens[2],
				PolicyDigest: tokens[3], PolicyRevision: tokens[4], Subject: tokens[5], Key: tokens[6]})
		default:
			return PlanResult{}, fmt.Errorf("chronwarden: malformed plan line %q", line)
		}
	}
	if len(result.Missing) == 0 || len(result.Missing) != len(result.Invocations) {
		return PlanResult{}, errors.New("chronwarden: a pending plan owes at least one role and one invocation per owed role")
	}
	return result, nil
}

// PlanReview runs "binary review plan" once, under the same bounds and fail-closed rules as Decide. Callers must require
// Status "accepted", run each invocation of a pending plan and report it as an attempt, and act on a decided plan's
// Decision.Verdict; only "approve" permits approval.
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

// owed returns the required roles with no result: neither admitted nor completed by an attempt.
func (plan Plan) owed() []string {
	var owed []string
	for _, role := range roles {
		if !slices.Contains(plan.RequiredRoles, role) {
			continue
		}
		done := slices.ContainsFunc(plan.Admitted, func(a Admitted) bool { return a.Role == role }) ||
			slices.ContainsFunc(plan.Attempts, func(a Attempt) bool { return a.Role == role && a.Outcome == "completed" })
		if !done {
			owed = append(owed, role)
		}
	}
	return owed
}

// admits binds an accepted plan answer to the facts the request fixes: a pending plan owes exactly the roles that have
// no result, each under the contract and identifiers the host sent, with distinct keys; a decided plan may exist only
// when no role is owed, and its decision is admitted as review decide's is, with every required role completed.
func (plan Plan) admits(result PlanResult) error {
	owed := plan.owed()
	if result.Decision != nil {
		if len(owed) != 0 {
			return fmt.Errorf("chronwarden: plan decided while roles %v are still owed", owed)
		}
		decided := plan.Review
		decided.CompletedRoles = plan.RequiredRoles
		return decided.admits(*result.Decision)
	}
	if !slices.Equal(result.Missing, owed) {
		return fmt.Errorf("chronwarden: plan owes roles %v, the request leaves %v", result.Missing, owed)
	}
	keys := map[string]bool{}
	for index, invocation := range result.Invocations {
		contract := slices.IndexFunc(plan.Contracts, func(c Contract) bool { return c.Role == invocation.Role })
		switch {
		case invocation.Role != owed[index]:
			return fmt.Errorf("chronwarden: invocation %d is for role %s, want %s", index, invocation.Role, owed[index])
		case contract < 0 || plan.Contracts[contract].Digest != invocation.Contract:
			return fmt.Errorf("chronwarden: invocation for %s names another contract than the request sent", invocation.Role)
		case invocation.Material != plan.Material || invocation.PolicyRevision != plan.PolicyRevision ||
			invocation.PolicyDigest != plan.PolicyDigest:
			return fmt.Errorf("chronwarden: invocation for %s names another material or policy than the request sent", invocation.Role)
		case keys[invocation.Key]:
			return fmt.Errorf("chronwarden: two invocations share the key %q", invocation.Key)
		}
		keys[invocation.Key] = true
	}
	return nil
}
