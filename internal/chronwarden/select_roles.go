package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review-select-roles wire contract (#28). Chronwarden evaluates which roles and specialist kinds a review requires,
// from the policy floor the host compiled and the change impact it classified. This file encodes the host's facts, runs the
// command, and checks the answer is well formed and can only raise the floor. It does not choose roles: which specialist a
// domain requires is Chronwarden's rule, not re-derived here.

// SelectRoles is a review-select-roles request. Floor is the policy's role floor and must contain "code-reviewer". The
// policy digest is not sent: Chronwarden computes it. ImpactStatus is "classified", "unavailable" or "refused", or empty
// for a missing classification (sent without an impact-status line, evaluated as unknown risk); Impact holds the domains of a
// classified change and must be empty otherwise.
type SelectRoles struct {
	Request         string
	Floor           []string
	UnknownBlocksAt string
	DefectBlocksAt  string
	Schema          string
	Independence    []string
	MutationGuard   string
	ImpactStatus    string
	Impact          []string
}

// Selected is one required role: Domain is the impact domain that selected it (or empty) and Rule is "policy-floor",
// "domain-specialist" or "unknown-risk".
type Selected struct{ Role, Domain, Rule string }

// Selection is a validated review-select-roles response. PolicySHA256 identifies the record whose required roles are the
// selected ones; the host passes it to review plan or review decide and never computes it.
type Selection struct {
	Status       string
	Code         string
	PolicySchema string
	PolicySHA256 string
	Required     []Selected
}

var (
	impactStatuses  = []string{"classified", "unavailable", "refused"}
	impactDomains   = []string{"security", "persistence", "concurrency", "ci_policy", "unknown"}
	selectionRules  = []string{"policy-floor", "domain-specialist", "unknown-risk"}
	specialistKinds = []string{"specialist-security", "specialist-persistence", "specialist-concurrency", "specialist-ci-policy"}
)

// Encode renders the request exactly as the protocol specifies.
func (request SelectRoles) Encode() ([]byte, error) {
	floor, err := roleList(request.Floor)
	if err != nil {
		return nil, err
	}
	independence := "-"
	if len(request.Independence) != 0 {
		independence = strings.Join(request.Independence, ",")
	}
	if request.MutationGuard == "" || (request.ImpactStatus != "" && !slices.Contains(impactStatuses, request.ImpactStatus)) {
		return nil, errors.New("chronwarden: select-roles needs a mutation guard and a known impact status")
	}
	if request.ImpactStatus != "classified" && len(request.Impact) != 0 {
		return nil, errors.New("chronwarden: domains belong only to a classified impact")
	}
	fields := [][2]string{{"request", request.Request}, {"required-roles", floor}, {"unknown-blocks-at", request.UnknownBlocksAt},
		{"defect-blocks-at", request.DefectBlocksAt}, {"policy-schema", request.Schema}, {"policy-independence", independence},
		{"policy-mutation-guard", request.MutationGuard}}
	if request.ImpactStatus != "" {
		fields = append(fields, [2]string{"impact-status", request.ImpactStatus})
	}
	var lines []string
	for _, domain := range request.Impact {
		if !slices.Contains(impactDomains, domain) {
			return nil, fmt.Errorf("chronwarden: unknown impact domain %q", domain)
		}
		lines = append(lines, "impact "+domain)
	}
	return encode(fields, lines)
}

// ParseSelection validates a review-select-roles response to the request with the given id.
func ParseSelection(data []byte, request string) (Selection, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return Selection{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return Selection{Status: status, Code: code}, err
	}
	selection := Selection{Status: status}
	if len(body) < 2 {
		return Selection{}, errors.New("chronwarden: selection has no policy line or no required role")
	}
	policy := strings.Fields(body[0])
	if len(policy) != 3 || policy[0] != "policy" || !validToken(policy[1]) || !isHex(policy[2], 64) || strings.Join(policy, " ") != body[0] {
		return Selection{}, fmt.Errorf("chronwarden: malformed selection policy line %q", body[0])
	}
	selection.PolicySchema, selection.PolicySHA256 = policy[1], policy[2]
	last := -1
	for _, line := range body[1:] {
		tokens := strings.Fields(line)
		if len(tokens) != 4 || tokens[0] != "required" || strings.Join(tokens, " ") != line || !slices.Contains(roles, tokens[1]) ||
			!slices.Contains(selectionRules, tokens[3]) || tokens[2] != "-" && !slices.Contains(impactDomains, tokens[2]) {
			return Selection{}, fmt.Errorf("chronwarden: malformed selection line %q", line)
		}
		position := slices.Index(roles, tokens[1])
		if position <= last {
			return Selection{}, fmt.Errorf("chronwarden: selection role %q repeats or is out of role order", tokens[1])
		}
		last = position
		domain := tokens[2]
		if domain == "-" {
			domain = ""
		}
		selection.Required = append(selection.Required, Selected{Role: tokens[1], Domain: domain, Rule: tokens[3]})
	}
	return selection, nil
}

// Select runs "binary review select-roles" once, under the same bounds and fail-closed rules as Decide. A nil error
// does not make the selection usable: callers must require Status "accepted".
func Select(ctx context.Context, binary *Binary, request SelectRoles) (Selection, error) {
	encoded, err := request.Encode()
	if err != nil {
		return Selection{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "select-roles"}, encoded)
	if err != nil {
		return Selection{}, err
	}
	selection, err := ParseSelection(stdout, request.Request)
	if err != nil {
		return Selection{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[selection.Status] != exitCode {
		return Selection{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, selection.Status)
	}
	if selection.Status == "accepted" {
		if err := request.admits(selection); err != nil {
			return Selection{}, err
		}
	}
	return selection, nil
}

// admits checks the one property the host relies on: the selection can only raise the floor, and an impact that is not a
// classified, known one requires every specialist kind. Which kind a domain requires stays Chronwarden's rule.
func (request SelectRoles) admits(selection Selection) error {
	chosen := make([]string, len(selection.Required))
	for index, required := range selection.Required {
		chosen[index] = required.Role
		onFloor := slices.Contains(request.Floor, required.Role)
		if onFloor != (required.Rule == "policy-floor") {
			return fmt.Errorf("chronwarden: role %s is on the floor %v but carries rule %s", required.Role, onFloor, required.Rule)
		}
	}
	for _, role := range request.Floor {
		if !slices.Contains(chosen, role) {
			return fmt.Errorf("chronwarden: selection dropped the floor role %s", role)
		}
	}
	unknownRisk := request.ImpactStatus != "classified" || slices.Contains(request.Impact, "unknown")
	if unknownRisk {
		for _, kind := range specialistKinds {
			if !slices.Contains(chosen, kind) {
				return fmt.Errorf("chronwarden: unknown risk must require every specialist, %s is missing", kind)
			}
		}
	}
	return nil
}
