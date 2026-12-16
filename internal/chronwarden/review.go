package chronwarden

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The review-decide wire contract. Chronwarden decides; this file encodes the host's facts, runs the command, and checks
// that the answer is well formed and is an answer to this request. It does not decide obligations: which carried
// obligations were cleared is Chronwarden's cleared-obligation line, not a host re-derivation.

// Finding is one admitted finding. Role, Severity and Classification use the protocol's names (for example
// "refutation", "high", "confirmed"). EvidenceKind is "execution", "static-proof" or empty with an empty Receipt. Check
// names the protected check that execution evidence re-ran; it is set exactly when EvidenceKind is "execution". Origin is
// mandatory and never inferred: one of review-role, person-raised, external-reviewer, host-gate, or (carried records only)
// carried-lineage.
type Finding struct {
	ID             string
	Role           string
	Severity       string
	Classification string
	EvidenceKind   string
	Receipt        string
	Check          string
	Origin         string
}

// Policy is the versioned policy record the host compiled; SHA256 is the host's claimed digest and PinnedSHA256 the one
// the run pinned. Chronwarden recomputes the digest and refuses a difference.
type Policy struct {
	Schema        string
	Independence  []string
	MutationGuard string
	SHA256        string
	PinnedSHA256  string
}

// Actor is an attested actor: Kind is human, app or agent; DelegatedBy is the identity that delegated its authority,
// or empty.
type Actor struct {
	ID, Kind, DelegatedBy string
}

// RoleIdentity is who completed a role.
type RoleIdentity struct {
	Role string
	Actor
}

// Assumption is an external assumption for this head. The free-text fields are given as text and percent-encoded here.
type Assumption struct {
	ID, Role, Severity, Version, Expires string
	Applicability, Source, Revision      string
	Consequence                          string
}

// Gap is review material the host could not deliver whole; Path is a repository path or empty.
type Gap struct{ Kind, Path string }

// HumanDecision is a host-authenticated human decision; it has no effect on evidence or obligations.
type HumanDecision struct{ ID, Actor, Kind string }

// Evidence records are host-admitted facts. A class is derived by Chronwarden from them, never supplied.
type (
	// Claim declares one finding or acceptance criterion lineage; Commit and Check may be empty.
	Claim struct{ ID, Commit, Check string }
	// ExecutionEvidence is an independent execution: Result is "passed" or "failed".
	ExecutionEvidence struct{ ID, Commit, Result, Receipt, Check string }
	// ProofEvidence is a host-admitted static proof.
	ProofEvidence struct{ ID, Commit, Receipt string }
	// ObservationEvidence is a person's observation: Result is "passed" or "failed".
	ObservationEvidence struct{ ID, Commit, Result, Record, Observer, Method string }
	// OriginEvidence is an explicit origin: Kind is verification-failure, protocol-failure, merge-conflict or external-assumption.
	OriginEvidence struct{ ID, Commit, Kind, Receipt string }
)

// Review is a review-decide request: a current subject plus admitted findings. Carried holds the obligations of earlier
// decisions on the subject: the records of every id an earlier decision listed as blocking or contradiction.
type Review struct {
	Subject
	RequiredRoles      []string
	CompletedRoles     []string
	UnknownBlocksAt    string
	DefectBlocksAt     string
	Policy             Policy
	AsOf               string
	AssumptionBlocksAt string
	Assumptions        []Assumption
	Findings           []Finding
	Carried            []Finding
	Claims             []Claim
	Executions         []ExecutionEvidence
	Proofs             []ProofEvidence
	Observations       []ObservationEvidence
	Origins            []OriginEvidence
	Gaps               []Gap
	HumanDecisions     []HumanDecision
	Producer           *Actor
	Reviewers          []RoleIdentity
}

var (
	// roles are the protocol's role names in the core's order, which orders missing-role and reviewer lines: the three base
	// roles, the generic specialist, and the four specialist kinds of #28.
	roles = []string{"code-reviewer", "refutation", "independent-test", "specialist", "specialist-security",
		"specialist-persistence", "specialist-concurrency", "specialist-ci-policy"}
	findingOrigins    = []string{"review-role", "person-raised", "external-reviewer", "host-gate", "carried-lineage"}
	identityKinds     = []string{"human", "app", "agent"}
	humanDecisionKind = []string{"approve", "reject", "defer"}
	datePattern       = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// Encode renders the request exactly as the protocol specifies, in one canonical order.
func (review Review) Encode() ([]byte, error) { return review.encode(nil) }

// encode renders a review-decide request, or, with a plan, the review-plan request whose shared facts are the same
// lines: the plan names its own identifiers before the roles and has no completed-roles field (the plan completes
// roles itself).
func (review Review) encode(plan *Plan) ([]byte, error) {
	fields, err := review.Subject.fields()
	if err != nil {
		return nil, err
	}
	required, err := roleList(review.RequiredRoles)
	if err != nil {
		return nil, err
	}
	completed, err := roleList(review.CompletedRoles)
	if err != nil {
		return nil, err
	}
	if plan != nil {
		if len(review.CompletedRoles) != 0 {
			return nil, errors.New("chronwarden: a plan completes roles itself; completed roles are not sent")
		}
		fields = append(fields, [2]string{"policy-digest", plan.PolicyDigest}, [2]string{"policy-revision", plan.PolicyRevision},
			[2]string{"material", plan.Material}, [2]string{"required-roles", required})
	} else {
		fields = append(fields, [2]string{"required-roles", required}, [2]string{"completed-roles", completed})
	}
	fields = append(fields, [2]string{"unknown-blocks-at", review.UnknownBlocksAt}, [2]string{"defect-blocks-at", review.DefectBlocksAt})
	if len(review.Assumptions) != 0 {
		fields = append(fields, [2]string{"as-of", review.AsOf}, [2]string{"assumption-blocks-at", review.AssumptionBlocksAt})
	}
	policy, err := review.Policy.fields()
	if err != nil {
		return nil, err
	}
	fields = append(fields, policy...)
	lines, err := review.lines()
	if err != nil {
		return nil, err
	}
	if plan != nil {
		more, err := plan.lines()
		if err != nil {
			return nil, err
		}
		lines = append(lines, more...)
	}
	return encode(fields, lines)
}

func (policy Policy) fields() ([][2]string, error) {
	independence := "-"
	if len(policy.Independence) != 0 {
		independence = strings.Join(policy.Independence, ",")
	}
	if policy.MutationGuard == "" {
		return nil, errors.New("chronwarden: the policy mutation guard has no default; send off, advisory or required")
	}
	return [][2]string{{"policy-schema", policy.Schema}, {"policy-independence", independence},
		{"policy-mutation-guard", policy.MutationGuard}, {"policy-sha256", policy.SHA256},
		{"pinned-policy-sha256", policy.PinnedSHA256}}, nil
}

// lines renders the repeated lines in their canonical order. Each is built from tokens that were all checked.
func (review Review) lines() ([]string, error) {
	var out []string
	add := func(key string, tokens ...string) error {
		if slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) {
			return fmt.Errorf("chronwarden: invalid %s line %q", key, strings.Join(tokens, " "))
		}
		out = append(out, key+" "+strings.Join(tokens, " "))
		return nil
	}
	for _, assumption := range review.Assumptions {
		tokens, err := assumption.tokens()
		if err != nil {
			return nil, err
		}
		if err := add("assumption", tokens...); err != nil {
			return nil, err
		}
	}
	for _, group := range []struct {
		key      string
		findings []Finding
	}{{"finding", review.Findings}, {"carried", review.Carried}} {
		for _, finding := range group.findings {
			tokens, err := finding.tokens(group.key == "carried")
			if err != nil {
				return nil, err
			}
			if err := add(group.key, tokens...); err != nil {
				return nil, err
			}
		}
	}
	return out, review.evidenceLines(add, &out)
}

func (review Review) evidenceLines(add func(string, ...string) error, out *[]string) error {
	steps := []func() error{}
	for _, claim := range review.Claims {
		steps = append(steps, func() error {
			return add("classify", claim.ID, dashIfEmpty(claim.Commit), dashIfEmpty(claim.Check))
		})
	}
	for _, e := range review.Executions {
		steps = append(steps, func() error { return add("execution", e.ID, e.Commit, e.Result, e.Receipt, e.Check) })
	}
	for _, p := range review.Proofs {
		steps = append(steps, func() error { return add("proof", p.ID, p.Commit, p.Receipt) })
	}
	for _, o := range review.Observations {
		steps = append(steps, func() error { return add("observation", o.ID, o.Commit, o.Result, o.Record, o.Observer, o.Method) })
	}
	for _, o := range review.Origins {
		steps = append(steps, func() error { return add("origin", o.ID, o.Commit, o.Kind, o.Receipt) })
	}
	for _, gap := range review.Gaps {
		steps = append(steps, func() error { return add("gap", gap.Kind, dashIfEmpty(gap.Path)) })
	}
	seen := map[string]bool{}
	for _, decision := range review.HumanDecisions {
		if seen[decision.ID] || !slices.Contains(humanDecisionKind, decision.Kind) {
			return fmt.Errorf("chronwarden: human decision %q is repeated or has an unknown kind", decision.ID)
		}
		seen[decision.ID] = true
		steps = append(steps, func() error { return add("human-decision", decision.ID, decision.Actor, decision.Kind) })
	}
	if review.Producer != nil {
		steps = append(steps, func() error { return addIdentity(add, "producer", "", *review.Producer) })
	}
	roleSeen := map[string]bool{}
	for _, reviewer := range review.Reviewers {
		if roleSeen[reviewer.Role] || !slices.Contains(roles, reviewer.Role) {
			return fmt.Errorf("chronwarden: reviewer role %q is repeated or unknown", reviewer.Role)
		}
		roleSeen[reviewer.Role] = true
		steps = append(steps, func() error { return addIdentity(add, "reviewer", reviewer.Role, reviewer.Actor) })
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func addIdentity(add func(string, ...string) error, key, role string, identity Actor) error {
	if identity.ID == "-" || identity.DelegatedBy == "-" || identity.DelegatedBy == identity.ID ||
		!slices.Contains(identityKinds, identity.Kind) {
		return fmt.Errorf("chronwarden: invalid %s identity %q", key, identity.ID)
	}
	tokens := []string{identity.ID, identity.Kind, dashIfEmpty(identity.DelegatedBy)}
	if role != "" {
		tokens = append([]string{role}, tokens...)
	}
	return add(key, tokens...)
}

// roleList joins known roles with commas; "-" is the empty list.
func roleList(list []string) (string, error) {
	for _, role := range list {
		if !slices.Contains(roles, role) {
			return "", fmt.Errorf("chronwarden: unknown role %q", role)
		}
	}
	if len(list) == 0 {
		return "-", nil
	}
	return strings.Join(list, ","), nil
}

func (finding Finding) tokens(carried bool) ([]string, error) {
	kind, receipt := finding.EvidenceKind, finding.Receipt
	if finding.ID == "-" || !slices.Contains(roles, finding.Role) {
		return nil, fmt.Errorf("chronwarden: finding %q has a reserved id or unknown role", finding.ID)
	}
	if (kind == "") != (receipt == "") {
		return nil, fmt.Errorf("chronwarden: finding %q needs both an evidence kind and a receipt, or neither", finding.ID)
	}
	if (kind == "execution") != (finding.Check != "") {
		return nil, fmt.Errorf("chronwarden: finding %q needs a check exactly when its evidence is execution", finding.ID)
	}
	if !slices.Contains(findingOrigins, finding.Origin) || !carried && finding.Origin == "carried-lineage" ||
		carried && finding.Origin != "carried-lineage" && finding.Origin != "host-gate" {
		return nil, fmt.Errorf("chronwarden: finding %q has no valid origin for this line; none is ever inferred", finding.ID)
	}
	if kind == "" {
		kind, receipt = "-", "-"
	}
	return []string{finding.ID, finding.Role, finding.Severity, finding.Classification, kind, receipt,
		dashIfEmpty(finding.Check), finding.Origin}, nil
}

// maxSingleLineText and maxConsequenceText are the contract's bounds on decoded assumption text.
const (
	maxSingleLineText  = 300
	maxConsequenceText = 500
)

func (assumption Assumption) tokens() ([]string, error) {
	if !datePattern.MatchString(assumption.Expires) {
		return nil, fmt.Errorf("chronwarden: assumption %q needs a YYYY-MM-DD expiry", assumption.ID)
	}
	var encoded []string
	for _, text := range []struct {
		value  string
		limit  int
		single bool
	}{{assumption.Applicability, maxSingleLineText, true}, {assumption.Source, maxSingleLineText, true},
		{assumption.Revision, maxSingleLineText, true}, {assumption.Consequence, maxConsequenceText, false}} {
		if text.value == "" || len(text.value) > text.limit || text.single && strings.ContainsAny(text.value, "\r\n") {
			return nil, fmt.Errorf("chronwarden: assumption %q has empty, oversized or multi-line text", assumption.ID)
		}
		encoded = append(encoded, escapeText(text.value))
	}
	return append([]string{assumption.ID, assumption.Role, assumption.Severity, assumption.Version, assumption.Expires},
		encoded...), nil
}

// escapeText percent-encodes every byte that is not visible ASCII, and the percent sign, as the contract requires.
func escapeText(text string) string {
	var out strings.Builder
	for _, b := range []byte(text) {
		if b > '!'-1 && b < 0x7f && b != '%' {
			out.WriteByte(b)
			continue
		}
		fmt.Fprintf(&out, "%%%02X", b)
	}
	return out.String()
}
