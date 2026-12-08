package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// ownedUnitJSON is unitJSON with the paths the unit owns.
func ownedUnitJSON(owns []string, key, kind, agentID string, dependsOn ...string) string {
	paths, _ := json.Marshal(owns)
	return strings.Replace(unitJSON(key, kind, agentID, dependsOn...), `"agent_id"`, `"owns":`+string(paths)+`,"agent_id"`, 1)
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
	refused := map[string]struct {
		body    string
		problem string
	}{
		"same file":         {plan([]string{doc}, []string{"dashboard/", doc}), `\"api\" and \"ui\" may run concurrently and both own \"docs/features/product-workspace.md\"`},
		"file in directory": {plan([]string{"docs/"}, []string{doc}), `both own \"docs/\"`},
		"pattern":           {plan([]string{"docs/features/*.md"}, []string{doc}), `both own \"docs/features/*.md\"`},
		"escaping path":     {plan([]string{"../secrets"}, nil), `owns \"../secrets\", which is not a clean repository-relative path`},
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
	for name, body := range map[string]string{
		"ordered producers": plan([]string{doc}, []string{doc}, "api"),
		"disjoint paths":    plan([]string{"cmd/", "docs/features/api.md"}, []string{"dashboard/", "docs/features/ui.md"}),
		"undeclared":        plan(nil, []string{doc}),
	} {
		if _, response := harness.propose(body); response.StatusCode != http.StatusCreated {
			t.Fatalf("%s: HTTP %d, want the plan accepted", name, response.StatusCode)
		}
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
