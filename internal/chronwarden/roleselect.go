package chronwarden

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// The select-roles wire contract (#28). Chronwarden evaluates which roles and specialist kinds a review requires from the
// policy floor and the change impact; the host compiles both, authorizes the actions and runs the invocations. This file
// encodes the host's facts and checks that the answer is well formed and never lowers the floor. It does not select roles.

// RoleSelection is a select-roles request. FloorRoles are the policy's roles; the evaluation only adds to them. Status is
// "classified", "unavailable" or "refused"; Impact lists domains only when classified.
type RoleSelection struct {
	Request         string
	FloorRoles      []string
	UnknownBlocksAt string
	DefectBlocksAt  string
	PolicySchema    string
	Independence    []string
	MutationGuard   string
	ImpactStatus    string
	Impact          []string
}

// SelectedRole is one required role, the domain that selected it ("" for the floor alone) and the rule that did.
type SelectedRole struct{ Role, Domain, Rule string }

// SelectionResult is a validated select-roles response. PolicySHA256 identifies the record whose required-roles are the
// selected roles; the host passes it as the policy digest to review decide and review plan and never computes it.
type SelectionResult struct {
	Status, Code               string
	PolicySchema, PolicySHA256 string
	Roles                      []SelectedRole
}

var (
	impactStatuses = []string{"classified", "unavailable", "refused"}
	selectionRules = []string{"policy-floor", "domain-specialist", "unknown-risk"}
)

// Encode renders the request in one canonical order.
func (selection RoleSelection) Encode() ([]byte, error) {
	floor, err := roleList(selection.FloorRoles)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(impactStatuses, selection.ImpactStatus) {
		return nil, fmt.Errorf("chronwarden: unknown impact status %q", selection.ImpactStatus)
	}
	if selection.ImpactStatus != "classified" && len(selection.Impact) != 0 {
		return nil, fmt.Errorf("chronwarden: a %s impact carries no domains", selection.ImpactStatus)
	}
	independence := "-"
	if len(selection.Independence) != 0 {
		independence = strings.Join(selection.Independence, ",")
	}
	fields := [][2]string{{"request", selection.Request}, {"required-roles", floor},
		{"unknown-blocks-at", selection.UnknownBlocksAt}, {"defect-blocks-at", selection.DefectBlocksAt},
		{"policy-schema", selection.PolicySchema}, {"policy-independence", independence},
		{"policy-mutation-guard", selection.MutationGuard}, {"impact-status", selection.ImpactStatus}}
	var lines []string
	for _, domain := range selection.Impact {
		if !validToken(domain) {
			return nil, fmt.Errorf("chronwarden: invalid impact domain %q", domain)
		}
		lines = append(lines, "impact "+domain)
	}
	return encode(fields, lines)
}

// ParseSelection validates a select-roles response to the request with the given id.
func ParseSelection(data []byte, request string) (SelectionResult, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return SelectionResult{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return SelectionResult{Status: status, Code: code}, err
	}
	result := SelectionResult{Status: status}
	if len(body) == 0 {
		return SelectionResult{}, fmt.Errorf("chronwarden: selection does not echo its policy")
	}
	policy := strings.Fields(body[0])
	if len(policy) != 3 || policy[0] != "policy" || !validToken(policy[1]) || len(policy[2]) != 64 {
		return SelectionResult{}, fmt.Errorf("chronwarden: malformed selection policy line %q", body[0])
	}
	result.PolicySchema, result.PolicySHA256 = policy[1], policy[2]
	last := -1
	for _, line := range body[1:] {
		tokens := strings.Fields(line)
		if len(tokens) != 4 || tokens[0] != "required" || !validToken(tokens[2]) || !slices.Contains(selectionRules, tokens[3]) {
			return SelectionResult{}, fmt.Errorf("chronwarden: malformed required line %q", line)
		}
		position := slices.Index(roles, tokens[1])
		if position <= last {
			return SelectionResult{}, fmt.Errorf("chronwarden: unknown or misordered required line %q", line)
		}
		last = position
		result.Roles = append(result.Roles, SelectedRole{tokens[1], emptyIfDash(tokens[2]), tokens[3]})
	}
	return result, nil
}

// SelectRoles runs "binary review select-roles" once, under the same bounds and fail-closed rules as CheckSubject.
func SelectRoles(ctx context.Context, binary *Binary, selection RoleSelection) (SelectionResult, error) {
	request, err := selection.Encode()
	if err != nil {
		return SelectionResult{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "select-roles"}, request)
	if err != nil {
		return SelectionResult{}, err
	}
	result, err := ParseSelection(stdout, selection.Request)
	if err != nil {
		return SelectionResult{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return SelectionResult{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := selection.admits(result); err != nil {
			return SelectionResult{}, err
		}
	}
	return result, nil
}

// admits binds an accepted answer to the request: it echoes the policy schema, keeps every floor role under the floor
// rule, and names only domains the request sent. A substituted binary cannot lower the floor; it is Chronwarden, not the
// host, that decides which specialist kinds a domain adds.
func (selection RoleSelection) admits(result SelectionResult) error {
	if result.PolicySchema != selection.PolicySchema {
		return fmt.Errorf("chronwarden: selection echoes policy schema %s, the request sent %s", result.PolicySchema, selection.PolicySchema)
	}
	for _, floor := range selection.FloorRoles {
		if !slices.ContainsFunc(result.Roles, func(s SelectedRole) bool { return s.Role == floor && s.Rule == "policy-floor" }) {
			return fmt.Errorf("chronwarden: selection dropped floor role %s", floor)
		}
	}
	for _, selected := range result.Roles {
		if selected.Rule == "policy-floor" && !slices.Contains(selection.FloorRoles, selected.Role) {
			return fmt.Errorf("chronwarden: role %s is called a floor role but the request's floor lacks it", selected.Role)
		}
		// An unknown or unavailable impact names the domain "unknown" itself; every other domain was sent.
		unknownRisk := selected.Rule == "unknown-risk" && selected.Domain == "unknown"
		if selected.Domain != "" && !unknownRisk && !slices.Contains(selection.Impact, selected.Domain) {
			return fmt.Errorf("chronwarden: role %s names domain %s the request never sent", selected.Role, selected.Domain)
		}
	}
	return nil
}
