package chronwarden

import (
	"slices"
	"strings"
	"testing"
)

// planDigest is the digest of the policy record (1, high, medium, code-reviewer and refutation, no independence, off).
const planDigest = "358a22795d4ff9b304a86c77633cb2e10255bd3adee6049516c5635838c4dc55"

func basePlan() Plan {
	subject := standalone()
	subject.Request = "plan-1"
	policy := Policy{Schema: "1", MutationGuard: "off", SHA256: planDigest, PinnedSHA256: planDigest}
	return Plan{
		Review: Review{Subject: subject, RequiredRoles: []string{"code-reviewer", "refutation"}, UnknownBlocksAt: "high",
			DefectBlocksAt: "medium", Policy: policy, Producer: &Actor{ID: "p-app", Kind: "agent", DelegatedBy: "owner"},
			Reviewers: []RoleIdentity{{"code-reviewer", Actor{ID: "r-1", Kind: "human"}}, {"refutation", Actor{ID: "r-2", Kind: "agent", DelegatedBy: "owner"}}}},
		PolicyDigest: planDigest, PolicyRevision: "rev-7", Material: "mat-1",
		Contracts: []Contract{{"code-reviewer", "cr-v1"}, {"refutation", "rf-v1"}},
	}
}

func pendingResponse(plan Plan, keys map[string]string, roles ...string) []byte {
	lines := []string{protocol, "request " + plan.Request, "status accepted", "plan pending"}
	for _, role := range roles {
		lines = append(lines, "missing-role "+role)
	}
	for _, role := range roles {
		contract := plan.Contracts[slices.IndexFunc(plan.Contracts, func(c Contract) bool { return c.Role == role })].Digest
		lines = append(lines, strings.Join([]string{"invocation", role, contract, plan.Material, plan.PolicyDigest,
			plan.PolicyRevision, "3:subject", keys[role]}, " "))
	}
	return []byte(strings.Join(lines, "\n") + "\nend\n")
}

func TestPlanEncodesItsOwnIdentifiersAndNoCompletedRoles(t *testing.T) {
	plan := basePlan()
	plan.Attempts = []Attempt{{"k1", "code-reviewer", "completed"}}
	request, err := plan.Encode()
	if err != nil {
		t.Fatal(err)
	}
	text := string(request)
	for _, want := range []string{"policy-digest " + planDigest + "\n", "policy-revision rev-7\n", "material mat-1\n",
		"contract code-reviewer cr-v1\n", "attempt k1 code-reviewer completed\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("request lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "completed-roles") {
		t.Errorf("a plan completes roles itself, but the request sent completed-roles:\n%s", text)
	}
	plan.CompletedRoles = []string{"code-reviewer"}
	if _, err := plan.Encode(); err == nil {
		t.Error("a plan that names completed roles was encoded")
	}
	plan = basePlan()
	plan.Attempts = []Attempt{{"k1", "code-reviewer", "done"}}
	if _, err := plan.Encode(); err == nil {
		t.Error("an attempt with an unknown outcome was encoded")
	}
}

func TestAPendingPlanOwesExactlyTheRolesWithoutAResult(t *testing.T) {
	plan := basePlan()
	keys := map[string]string{"code-reviewer": "k-cr", "refutation": "k-rf"}
	result, err := ParsePlan(pendingResponse(plan, keys, "code-reviewer", "refutation"), plan.Request)
	if err != nil || !result.Pending || plan.admits(result) != nil {
		t.Fatalf("pending plan: %+v, %v, admits %v", result, err, plan.admits(result))
	}

	// A completed attempt for the code reviewer leaves only the refutation owed; an answer that still owes the code
	// reviewer, or drops the refutation, is refused.
	plan.Attempts = []Attempt{{"k-cr", "code-reviewer", "completed"}}
	for name, roles := range map[string][]string{"still owes the completed role": {"code-reviewer", "refutation"},
		"drops an owed role": {}} {
		if len(roles) == 0 {
			continue
		}
		answer, err := ParsePlan(pendingResponse(plan, keys, roles...), plan.Request)
		if err != nil || plan.admits(answer) == nil {
			t.Errorf("%s: admitted %+v (%v)", name, answer, err)
		}
	}
	only, err := ParsePlan(pendingResponse(plan, keys, "refutation"), plan.Request)
	if err != nil || plan.admits(only) != nil {
		t.Fatalf("refutation only: %+v, %v, admits %v", only, err, plan.admits(only))
	}

	// A failed or timed-out attempt never satisfies its role.
	plan.Attempts = []Attempt{{"k-cr", "code-reviewer", "failed"}, {"k-rf", "refutation", "timeout"}}
	both, err := ParsePlan(pendingResponse(plan, keys, "code-reviewer", "refutation"), plan.Request)
	if err != nil || plan.admits(both) != nil {
		t.Fatalf("failed attempts must stay owed: %+v, %v, admits %v", both, err, plan.admits(both))
	}
}

func TestAPendingAnswerCannotChangeWhatTheHostSent(t *testing.T) {
	plan := basePlan()
	keys := map[string]string{"code-reviewer": "k-cr", "refutation": "k-rf"}
	good := string(pendingResponse(plan, keys, "code-reviewer", "refutation"))
	for name, mutate := range map[string]func(string) string{
		"another contract": func(s string) string { return strings.Replace(s, " cr-v1 ", " cr-v2 ", 1) },
		"another material": func(s string) string { return strings.Replace(s, " mat-1 ", " mat-2 ", 1) },
		"another revision": func(s string) string { return strings.Replace(s, " rev-7 ", " rev-8 ", 1) },
		"another policy":   func(s string) string { return strings.Replace(s, planDigest, strings.Repeat("0", 64), 1) },
		"a repeated key":   func(s string) string { return strings.Replace(s, "k-rf", "k-cr", 1) },
		"roles out of order": func(s string) string {
			return strings.Replace(s, "missing-role code-reviewer\nmissing-role refutation", "missing-role refutation\nmissing-role code-reviewer", 1)
		},
	} {
		answer, err := ParsePlan([]byte(mutate(good)), plan.Request)
		if err == nil && plan.admits(answer) == nil {
			t.Errorf("%s was admitted", name)
		}
	}
	for name, bad := range map[string]string{
		"no invocation":       strings.Join(strings.Split(good, "\n")[:6], "\n") + "\nend\n",
		"unknown state":       strings.Replace(good, "plan pending", "plan ready", 1),
		"a line out of place": strings.Replace(good, "end\n", "bogus x\nend\n", 1),
	} {
		if _, err := ParsePlan([]byte(bad), plan.Request); err == nil {
			t.Errorf("%s parsed", name)
		}
	}
}

func TestADecidedPlanIsRefusedWhileARoleIsOwed(t *testing.T) {
	plan := basePlan()
	plan.Attempts = []Attempt{{"k-cr", "code-reviewer", "completed"}}
	lines := []string{protocol, "request " + plan.Request, "status accepted", "plan decided", "verdict approve", strings.TrimRight(echoLines(plan.Review), "\n"), "end"}
	result, err := ParsePlan([]byte(strings.Join(lines, "\n")+"\n"), plan.Request)
	if err != nil || result.Decision == nil {
		t.Fatalf("decided plan: %+v, %v", result, err)
	}
	if plan.admits(result) == nil {
		t.Error("a plan decided while the refutation was still owed was admitted")
	}
	plan.Attempts = append(plan.Attempts, Attempt{"k-rf", "refutation", "completed"})
	if err := plan.admits(result); err != nil {
		t.Errorf("a plan decided with every role complete was refused: %v", err)
	}
}

func TestPlanIndependenceFactsRefuseAnUnknownProfile(t *testing.T) {
	plan := basePlan()
	plan.Authors = []IndependenceAuthor{{"run-1", Actor{ID: "p-app", Kind: "agent", DelegatedBy: "owner"}, Fact{Profile: "", Provider: "codex-cli", VendorFamily: "openai"}}}
	if _, err := plan.Encode(); err == nil {
		t.Error("an independence author without a profile was encoded")
	}
	plan.Authors[0].Profile = "prof-a"
	plan.Reviewers = []IndependenceReviewer{{"code-reviewer", Actor{ID: "r-1", Kind: "human"}, Fact{Profile: "prof-r"}}}
	request, err := plan.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"independence-author run-1 p-app agent owner prof-a codex-cli openai\n",
		"independence-reviewer code-reviewer r-1 human - prof-r - -\n"} {
		if !strings.Contains(string(request), want) {
			t.Errorf("request lacks %q:\n%s", want, request)
		}
	}
}
