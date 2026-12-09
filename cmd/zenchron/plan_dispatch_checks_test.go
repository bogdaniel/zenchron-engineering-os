package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// ownedUnitJSON is a plan unit owning exactly owns; nil owns nothing.
func ownedUnitJSON(owns []string, key, kind, agentID string, dependsOn ...string) string {
	dependencies, _ := json.Marshal(append([]string{}, dependsOn...))
	paths, _ := json.Marshal(append([]string{}, owns...))
	return fmt.Sprintf(`{"key":%q,"kind":%q,"title":"Work on %s","instructions":"Do the %s part.","acceptance":["%s works"],`+
		`"depends_on":%s,"capabilities":[],"owns":%s,"agent_id":%q}`, key, kind, key, key, key, dependencies, paths, agentID)
}

// #797: two producers that may run concurrently cannot own the same path; ordered or disjoint producers can.
func TestPlanRefusesUnorderedProducersOwningTheSamePath(t *testing.T) {
	harness := newGraphHarness(t)
	writer, second, reviewer := harness.profile.ID, harness.second.ID, harness.reviewer.ID
	plan := func(apiOwns, uiOwns []string, uiDependsOn ...string) string {
		return harness.planBody(ownedUnitJSON(apiOwns, "api", unitProduce, writer),
			ownedUnitJSON(uiOwns, "ui", unitProduce, second, uiDependsOn...),
			unitJSON("integrate", unitIntegrate, "", "api", "ui"), unitJSON("review-integrate", unitReview, reviewer, "integrate"))
	}
	doc := "docs/features/product-workspace.md"
	var manyPaths []string
	for index := range 33 {
		manyPaths = append(manyPaths, fmt.Sprintf("docs/%d.md", index))
	}
	refused := map[string]struct {
		body    string
		problem string
	}{
		"same file":              {plan([]string{doc}, []string{"dashboard/", doc}), `\"api\" and \"ui\" may run concurrently and both own \"docs/features/product-workspace.md\"`},
		"file in directory":      {plan([]string{"docs/"}, []string{doc}), `both own \"docs/\"`},
		"pattern":                {plan([]string{"docs/features/*.md"}, []string{doc}), `both own \"docs/features/*.md\"`},
		"escaping path":          {plan([]string{"../secrets"}, nil), `owns \"../secrets\", which is not a clean repository-relative path`},
		"absolute path":          {plan([]string{"/etc/passwd"}, nil), `owns \"/etc/passwd\", which is not a clean repository-relative path`},
		"long path":              {plan([]string{strings.Repeat("a", 201)}, nil), "which is not a clean repository-relative path or pattern of at most 200 bytes"},
		"too many paths":         {plan(manyPaths, nil), "may own at most 32 paths"},
		"whole repository":       {plan([]string{"."}, []string{"cmd/main.go"}), `both own \".\"`},
		"whole repository slash": {plan([]string{"cmd/"}, []string{"./"}), `both own \"cmd/\"`},
		// Independence that cannot be checked is not assumed (#54).
		"undeclared": {plan(nil, []string{doc}), `\"api\" and \"ui\" may run concurrently but do not both declare owns`},
		"review owns": {harness.planBody(unitJSON("api", unitProduce, writer), unitJSON("integrate", unitIntegrate, "", "api"),
			ownedUnitJSON([]string{doc}, "review-integrate", unitReview, reviewer, "integrate")), "only a produce unit owns paths"},
	}
	for name, test := range refused {
		t.Run(name, func(t *testing.T) {
			_, response := harness.propose(test.body)
			body, _ := io.ReadAll(response.Body)
			if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), test.problem) {
				t.Fatalf("HTTP %d %s, want a problem containing %s", response.StatusCode, body, test.problem)
			}
		})
	}
	if harness.runCount() != 0 {
		t.Fatalf("refused plans queued %d run(s)", harness.runCount())
	}
	for name, test := range map[string]struct {
		body     string
		strategy string
	}{
		"ordered producers":  {plan([]string{doc}, []string{doc}, "api"), strategySequential},
		"disjoint paths":     {plan([]string{"cmd/", "docs/features/api.md"}, []string{"dashboard/", "docs/features/ui.md"}), strategyParallel},
		"ordered undeclared": {plan(nil, nil, "api"), strategySequential},
	} {
		// The proposed plan records the shape that will run (#54).
		if proposed, response := harness.propose(test.body); response.StatusCode != http.StatusCreated ||
			proposed.Strategy != test.strategy || proposed.StrategyReason == "" {
			t.Fatalf("%s: HTTP %d, strategy %q (%q), want the plan accepted as %s", name, response.StatusCode,
				proposed.Strategy, proposed.StrategyReason, test.strategy)
		}
	}
}

// #54: undeclared concurrent ownership is refused for planner and operator plans when proposed and again at approval
// (currentProposalProblems), but is not part of problems(), so plans compiled from saved workflows without owns keep
// compiling.
func TestUndeclaredOwnershipIsAProposalCheckOnly(t *testing.T) {
	proposal := planProposal{Units: []planUnit{{Key: "api", Kind: unitProduce}, {Key: "ui", Kind: unitProduce}}}
	if problems := proposal.undeclaredOwnershipProblems(); len(problems) != 1 || !strings.Contains(problems[0], "do not both declare owns") {
		t.Fatalf("undeclared ownership problems = %v", problems)
	}
	if problems := proposal.ownershipProblems(map[string]planUnit{"api": proposal.Units[0], "ui": proposal.Units[1]}); len(problems) != 0 {
		t.Fatalf("approval-time ownership problems = %v, want none for undeclared ownership", problems)
	}
	if !strings.Contains(plannerContract, `must both declare disjoint "owns"`) {
		t.Fatal("the planner is not told that concurrent producers must declare owns")
	}
}

// #794: a reviewer whose provider cannot run sandboxed commands on the graph's worker could not inspect its
// candidate's worktree, so approval refuses the plan before any run; the same plan is approved once it can.
func TestPlanApprovalRefusesReviewersWithoutSandboxedCommands(t *testing.T) {
	const capable = `"ready":true,"sandboxed_commands":true`
	for _, provider := range []string{`"ready":true`, `"ready":false,"sandboxed_commands":true`, capable} {
		harness := newGraphHarness(t)
		body := `{"name":"worker","providers":[{"id":"codex-cli","version":"1.2.3",` + provider + `}],"projects":[{"id":"` +
			testProjectID + `","name":"platform","branch":"main","git_remote":"github.com/acme/platform","head":"` + commit(9) + `"}]}`
		if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
			t.Fatalf("heartbeat = %d", response.Code)
		}
		plan, _ := harness.propose(harness.reviewedPlan())
		response := harness.call(http.MethodPost, harness.approvePath(plan.Revision), "")
		refused := response.Code == http.StatusConflict && strings.Contains(response.Body.String(), "needs provider codex-cli ready with sandboxed commands")
		if refused != (provider != capable) {
			t.Fatalf("provider %s: approval = %d %s", provider, response.Code, response.Body.String())
		}
		if refused && harness.runCount() != 0 {
			t.Fatal("a run was queued for a plan whose reviewers cannot work")
		}
	}
}

// A reviewer profile deleted after proposal is reported as an invalid plan, not as a reviewer readiness problem.
func TestPlanApprovalReportsADeletedReviewerAsAnInvalidPlan(t *testing.T) {
	harness := newGraphHarness(t)
	plan, _ := harness.propose(harness.reviewedPlan())
	harness.store.agents.mu.Lock()
	delete(harness.store.agents.items, harness.reviewer.ID)
	harness.store.agents.mu.Unlock()
	response := harness.call(http.MethodPost, harness.approvePath(plan.Revision), "")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "the plan is no longer valid") ||
		strings.Contains(response.Body.String(), "sandboxed commands") {
		t.Fatalf("approval with a deleted reviewer = %d %s", response.Code, response.Body.String())
	}
}

// The planner path refuses concurrent producers without declared owns too (review of #817).
func TestPlannerPlanWithUndeclaredConcurrentProducersIsInvalid(t *testing.T) {
	harness := newGraphHarness(t)
	plan, response := harness.propose(`{"project_id":"` + testProjectID + `","planner_agent_id":"` + harness.reviewer.ID + `"}`)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("planner proposal: HTTP %d", response.StatusCode)
	}
	command := harness.claim()
	result, _ := json.Marshal(map[string]any{"plan": json.RawMessage(`{"summary":"s","max_parallel":2,"units":[` +
		ownedUnitJSON(nil, "api", unitProduce, harness.profile.ID) + `,` + ownedUnitJSON(nil, "ui", unitProduce, harness.second.ID) + `,` +
		unitJSON("integrate", unitIntegrate, "", "api", "ui") + `,` + unitJSON("review", unitReview, harness.reviewer.ID, "integrate") + `]}`)})
	harness.report(command, workerapi.AgentRunResult{Output: "Planned.", Result: string(result)})
	plans := decodeList[objectivePlan](t, harness.call(http.MethodGet, "/api/v1/objectives/"+harness.objectiveID+"/plans", ""))
	if len(plans) != 1 || plans[0].Revision != plan.Revision || plans[0].Status != planInvalid ||
		!strings.Contains(strings.Join(plans[0].Problems, " "), "do not both declare owns") {
		t.Fatalf("planner plan = %#v", plans)
	}
}
