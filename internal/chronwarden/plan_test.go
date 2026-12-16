package chronwarden

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const planFixtureDir = "testdata/fixtures/review-plan"

type planFixture struct {
	name, request, response string
	plan                    *Plan
}

// parsePlanRequest reads a shared plan fixture back into a Plan: the plan's own lines here, the shared facts through
// parseReviewRequest.
func parsePlanRequest(text string) (Plan, error) {
	var plan Plan
	var shared []string
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		key, value, _ := strings.Cut(line, " ")
		t := strings.Fields(value)
		switch {
		case key == "policy-digest" && len(t) == 1:
			plan.PolicyDigest = t[0]
		case key == "policy-revision" && len(t) == 1:
			plan.PolicyRevision = t[0]
		case key == "material" && len(t) == 1:
			plan.Material = t[0]
		case key == "contract" && len(t) == 2:
			plan.Contracts = append(plan.Contracts, Contract{t[0], t[1]})
		case key == "impact" && len(t) == 1:
			plan.Impact = append(plan.Impact, t[0])
		case key == "admitted" && len(t) == 2:
			plan.Admitted = append(plan.Admitted, AdmittedResult{t[0], t[1]})
		case key == "attempt" && len(t) == 3:
			plan.Attempts = append(plan.Attempts, Attempt{t[0], t[1], t[2]})
		default:
			shared = append(shared, line)
		}
	}
	review, err := parseReviewRequest(strings.Join(shared, "\n") + "\n")
	plan.Review = review
	return plan, err
}

func planFixtures(t *testing.T) []planFixture {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(planFixtureDir, "*.request"))
	if err != nil || len(paths) < 17 {
		t.Fatalf("found %d plan fixtures, %v", len(paths), err)
	}
	var out []planFixture
	for _, path := range paths {
		request, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		response, err := os.ReadFile(strings.TrimSuffix(path, ".request") + ".response")
		if err != nil {
			t.Fatal(err)
		}
		fixture := planFixture{name: strings.TrimSuffix(filepath.Base(path), ".request"), request: string(request), response: string(response)}
		if plan, err := parsePlanRequest(fixture.request); err == nil {
			fixture.plan = &plan
		}
		out = append(out, fixture)
	}
	return out
}

func TestPlanEncodeReproducesEveryFixtureTheCoreAccepts(t *testing.T) {
	accepted := 0
	for _, fixture := range planFixtures(t) {
		isAccepted := strings.Contains(fixture.response, "\nstatus accepted\n")
		if fixture.plan == nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the Go model cannot express it", fixture.name)
			}
			continue
		}
		got, err := fixture.plan.Encode()
		if err != nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the encoder refuses: %v", fixture.name, err)
			}
			continue
		}
		if !slices.Equal(sortedLines(string(got)), sortedLines(fixture.request)) {
			t.Errorf("%s: encoded\n%s\nfixture\n%s", fixture.name, got, fixture.request)
		}
		if isAccepted {
			accepted++
		}
	}
	if accepted < 6 {
		t.Fatalf("only %d accepted plan fixtures were round-tripped", accepted)
	}
}

// Every answer the core gives to a fixture is one the host admits; every rejected or error answer parses to its code.
func TestPlanAdmitsEveryAnswerTheCoreGives(t *testing.T) {
	pending, decided := 0, 0
	for _, fixture := range planFixtures(t) {
		if fixture.plan == nil {
			continue
		}
		request := fixture.plan.Request
		result, err := ParsePlan([]byte(fixture.response), request)
		if err != nil {
			t.Errorf("%s: %v", fixture.name, err)
			continue
		}
		if result.Status != "accepted" {
			if result.Code == "" {
				t.Errorf("%s: %s without a code", fixture.name, result.Status)
			}
			continue
		}
		if err := fixture.plan.admits(result); err != nil {
			t.Errorf("%s: the core's own answer is refused: %v", fixture.name, err)
		}
		if result.Decision != nil {
			decided++
		} else {
			pending++
		}
	}
	if pending < 3 || decided < 2 {
		t.Fatalf("only %d pending and %d decided plans were admitted", pending, decided)
	}
}

func planByName(t *testing.T, name string) (Plan, PlanResult) {
	t.Helper()
	for _, fixture := range planFixtures(t) {
		if fixture.name != name || fixture.plan == nil {
			continue
		}
		result, err := ParsePlan([]byte(fixture.response), fixture.plan.Request)
		if err != nil {
			t.Fatal(err)
		}
		return *fixture.plan, result
	}
	t.Fatalf("no plan fixture %s", name)
	return Plan{}, PlanResult{}
}

// Each case changes one thing the core's answer promised and requires the host to refuse it.
func TestPlanRefusesAnAnswerThatContradictsTheRequest(t *testing.T) {
	cases := []struct {
		name, fixture string
		change        func(*Plan, *PlanResult)
	}{
		{"an invocation for a role that is not required", "pending-both-roles", func(_ *Plan, r *PlanResult) {
			r.Pending[1].Role = "independent-test"
			r.Missing[1] = "independent-test"
		}},
		{"an invocation naming another role than the one owed", "pending-both-roles", func(_ *Plan, r *PlanResult) {
			r.Pending[1].Role = "independent-test"
		}},
		{"an owed list that differs from the invocations", "pending-both-roles", func(_ *Plan, r *PlanResult) {
			r.Missing[1] = "independent-test"
		}},
		{"an invocation with another contract", "pending-both-roles", func(_ *Plan, r *PlanResult) { r.Pending[0].Contract = "cr-v2" }},
		{"an invocation for another subject", "pending-both-roles", func(_ *Plan, r *PlanResult) {
			r.Pending[0].Subject = strings.Replace(r.Pending[0].Subject, strings.Repeat("a", 40), strings.Repeat("d", 40), 1)
		}},
		{"an invocation with another material", "pending-both-roles", func(_ *Plan, r *PlanResult) { r.Pending[0].Material = "mat-2" }},
		{"an invocation with another policy revision", "pending-both-roles", func(_ *Plan, r *PlanResult) { r.Pending[1].PolicyRevision = "rev-8" }},
		{"a role dropped from the owed list", "pending-both-roles", func(_ *Plan, r *PlanResult) {
			r.Missing, r.Pending = r.Missing[:1], r.Pending[:1]
		}},
		{"a role owed that already completed", "attempt-failed-stays-pending", func(p *Plan, r *PlanResult) {
			r.Missing = []string{"code-reviewer", "refutation"}
			r.Pending = append([]Invocation{{Role: "code-reviewer", Contract: "cr-v1", Material: p.Material, PolicyDigest: p.PolicyDigest,
				PolicyRevision: p.PolicyRevision, Subject: "s", Key: "k"}}, r.Pending...)
		}},
		{"a new key for a retried invocation", "attempt-failed-stays-pending", func(_ *Plan, r *PlanResult) { r.Pending[0].Key = "another-key" }},
		{"a plan decided while a role is still owed", "ready-approve-with-identities", func(p *Plan, _ *PlanResult) {
			p.Attempts = p.Attempts[:1]
		}},
		{"a decision for another subject", "ready-approve-with-identities", func(_ *Plan, r *PlanResult) { r.Decision.Subject[2] = strings.Repeat("d", 40) }},
		{"a decision that names an unsent producer", "ready-approve-with-identities", func(_ *Plan, r *PlanResult) {
			r.Decision.Producer = &Actor{ID: "someone-else", Kind: "agent"}
		}},
	}
	for _, c := range cases {
		plan, result := planByName(t, c.fixture)
		if err := plan.admits(result); err != nil {
			t.Fatalf("%s: the unchanged answer is refused: %v", c.name, err)
		}
		c.change(&plan, &result)
		if plan.admits(result) == nil {
			t.Errorf("%s: admitted", c.name)
		}
	}
}

func TestPlanRefusesMalformedAnswersAndRequests(t *testing.T) {
	const head = "chronwarden/1\nrequest r\nstatus accepted\n"
	for name, body := range map[string]string{
		"no outcome":                         "end\n",
		"an unknown outcome":                 "plan maybe\nend\n",
		"a missing role after an invocation": "plan pending\nmissing-role refutation\ninvocation refutation c m d r s k\nmissing-role code-reviewer\nend\n",
		"an invocation with 6 tokens":        "plan pending\nmissing-role refutation\ninvocation refutation c m d r s\nend\n",
		"an unknown role":                    "plan pending\nmissing-role janitor\nend\n",
		"an unexpected line":                 "plan pending\nmissing-role refutation\nnote hello\nend\n",
	} {
		if _, err := ParsePlan([]byte(head+body), "r"); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	plan, _ := planByName(t, "pending-both-roles")
	plan.CompletedRoles = []string{"code-reviewer"}
	if _, err := plan.Encode(); err == nil {
		t.Error("a plan with completed-roles was encoded")
	}
	plan.CompletedRoles = nil
	plan.Attempts = []Attempt{{"k", "code-reviewer", "success"}}
	if _, err := plan.Encode(); err == nil {
		t.Error("an unknown attempt outcome was encoded")
	}
	plan.Attempts = []Attempt{{"k with space", "code-reviewer", "completed"}}
	if _, err := plan.Encode(); err == nil {
		t.Error("a key with a space was encoded")
	}
}
