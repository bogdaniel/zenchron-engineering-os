package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const delegate = "Claude Code (agent)"

// publishedCandidate drives a reviewed WorkGraph candidate to a published pull request and grants a delivery
// delegation for its repository. It returns the integrate run.
func publishedCandidate(t *testing.T, browser bool) (*graphHarness, agentRun, string) {
	t.Helper()
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	products := harness.store.graphs.objectives.products
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	integrate := unitJSON("integrate", unitIntegrate, "", "api")
	if browser {
		integrate = strings.Replace(integrate, `"capabilities"`, `"acceptance":["PR check: the pages load in a browser"],"capabilities"`, 1)
	}
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), integrate,
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: commit(4), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(4), `{"review":{"verdict":"accept"}}`)
	harness.authorizePublication(integration.ID, commit(4))
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(4), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, BranchPushed: true, Result: `{"integration":{}}`})
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delivery-delegation", `{"delegate":"`+delegate+`",
		"repository_ids":["`+testProjectID+`"],"publish":true,"merge":true,"expires_at":"`+expires+`"}`)
	run, _ := harness.store.get(integration.ID)
	if run.PullRequestNumber == 0 || run.Publication != publicationPublished {
		t.Fatalf("candidate was not published: %#v", run)
	}
	return harness, run, productID
}

// #632: delegated merge replaces only the human approval; every other requirement still refuses with a reason.
func TestDelegatedMergeCheckRefusesUntilEveryRequirementHolds(t *testing.T) {
	harness, run, productID := publishedCandidate(t, true)
	access := requestAccess{}
	check := func(who, head string) string {
		_, _, problem := harness.store.delegatedMergeCheck(access, who, run.Repository, run.PullRequestNumber, head)
		return problem
	}
	for name, want := range map[string][2]string{
		"wrong delegate":   {"someone else", "no active delivery delegation with merge"},
		"changed PR head":  {delegate, "is not the verified candidate"},
		"missing evidence": {delegate, "requires browser verification"},
	} {
		head := commit(4)
		if name == "changed PR head" {
			head = commit(5)
		}
		if problem := check(want[0], head); !strings.Contains(problem, want[1]) {
			t.Errorf("%s: problem = %q, want %q", name, problem, want[1])
		}
	}
	evidence := func(result string) int {
		return harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/evidence", `{"kind":"browser","commit_sha":"`+commit(4)+
			`","result":"`+result+`","summary":"Pages load; all images render.","as_delegate":"`+delegate+`"}`).Code
	}
	if code := evidence("passed"); code != http.StatusCreated {
		t.Fatalf("record evidence = %d", code)
	}
	if problem := check(delegate, commit(4)); problem != "" {
		t.Fatalf("an eligible candidate was refused: %s", problem)
	}
	// Failed evidence on the same candidate blocks again.
	evidence("failed")
	if problem := check(delegate, commit(4)); !strings.Contains(problem, "failed evidence") {
		t.Fatalf("failed evidence did not block: %q", problem)
	}
	// Revoking the grant ends the authority at once.
	harness.call(http.MethodDelete, "/api/v1/products/"+productID+"/delivery-delegation", "")
	if problem := check(delegate, commit(4)); !strings.Contains(problem, "no active delivery delegation") {
		t.Fatalf("a revoked grant still authorized a merge: %q", problem)
	}
}

func TestDelegatedMergeCheckRequiresPassedVerification(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	harness.store.mu.Lock()
	item := harness.store.items[run.ID]
	item.Verification = "failed"
	harness.store.items[run.ID] = item
	harness.store.mu.Unlock()
	if _, _, problem := harness.store.delegatedMergeCheck(requestAccess{}, delegate, run.Repository, run.PullRequestNumber, commit(4)); !strings.Contains(problem, "verification") {
		t.Fatalf("failed verification did not block: %q", problem)
	}
}

func TestStrictCIIgnoresSkippedAndNeutralChecks(t *testing.T) {
	for name, test := range map[string]struct {
		checks []gitHubCheckRun
		want   bool
	}{
		"only a skipped reviewer bot": {[]gitHubCheckRun{{Name: "CodeRabbit", Status: "completed", Conclusion: "skipped"}}, false},
		"success and a skipped bot":   {[]gitHubCheckRun{{Name: "go", Status: "completed", Conclusion: "success"}, {Name: "CodeRabbit", Status: "completed", Conclusion: "neutral"}}, true},
		"one success, one failure":    {[]gitHubCheckRun{{Name: "go", Status: "completed", Conclusion: "success"}, {Name: "lint", Status: "completed", Conclusion: "failure"}}, false},
		"still running":               {[]gitHubCheckRun{{Name: "go", Status: "in_progress"}}, false},
		"no checks at all":            {nil, false},
	} {
		if passed, _ := strictCIPassed(test.checks, gitHubCommitStatus{}); passed != test.want {
			t.Errorf("%s: passed = %v, want %v", name, passed, test.want)
		}
	}
}

// The merge endpoint merges under a valid grant without a human GitHub approval, records the delegate and the
// granting person, and refuses when CI did not pass.
func TestDelegatedMergeThroughTheEndpointIsAudited(t *testing.T) {
	for _, ci := range []string{"success", "missing"} {
		harness, run, _ := publishedCandidate(t, false)
		checks := `[{"name":"go","status":"completed","conclusion":"success"}]`
		if ci == "missing" {
			checks = `[{"name":"CodeRabbit","status":"completed","conclusion":"skipped"}]`
		}
		merged := 0
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			base := "/repos/acme/platform"
			switch r.URL.Path {
			case base + "/pulls/23":
				_, _ = w.Write([]byte(`{"number":23,"state":"open","draft":false,"mergeable":true,"mergeable_state":"clean","head":{"sha":"` + commit(4) + `"},"base":{"ref":"main"}}`))
			case base + "/commits/" + commit(4) + "/check-runs":
				_, _ = w.Write([]byte(`{"check_runs":` + checks + `}`))
			case base + "/commits/" + commit(4) + "/status":
				_, _ = w.Write([]byte(`{"state":"pending","statuses":[]}`))
			case base + "/pulls/23/reviews":
				_, _ = w.Write([]byte(`[]`))
			case base:
				_, _ = w.Write([]byte(`{"allow_squash_merge":true}`))
			case base + "/collaborators/" + localOperator + "/permission", base + "/collaborators/local%20operator/permission":
				_, _ = w.Write([]byte(`{"permission":"write"}`))
			case base + "/pulls/23/merge":
				merged++
				_, _ = w.Write([]byte(`{"sha":"` + commit(6) + `","merged":true,"message":"merged"}`))
			default:
				t.Errorf("unexpected GitHub request %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		registry := harness.store.registry
		registry.github.apiURL, registry.github.client, registry.github.token = provider.URL, provider.Client(), "token"
		request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/merge",
			strings.NewReader(`{"head_sha":"`+commit(4)+`","as_delegate":"`+delegate+`"}`))
		request.RemoteAddr = "127.0.0.1:1234"
		request.Header.Set("Content-Type", "application/json")
		request.SetPathValue("id", testProjectID)
		request.SetPathValue("number", "23")
		request = withRequestAccess(request, requestAccess{user: localOperator})
		response := httptest.NewRecorder()
		registry.mergeGitHubPullRequest(response, request)
		provider.Close()
		audited, _ := harness.store.get(run.ID)
		if ci == "missing" {
			if response.Code != http.StatusConflict || merged != 0 || !strings.Contains(response.Body.String(), "skipped or neutral") {
				t.Fatalf("merge without real CI = %d %s (merged %d)", response.Code, response.Body.String(), merged)
			}
			continue
		}
		if response.Code != http.StatusOK || merged != 1 || audited.MergeAudit == nil || audited.MergeAudit.By != "delegate:"+delegate ||
			audited.MergeAudit.DelegatedBy != localOperator || audited.MergeAudit.HeadSHA != commit(4) || audited.MergeAudit.MergeCommit != commit(6) {
			t.Fatalf("delegated merge = %d %s, audit %#v", response.Code, response.Body.String(), audited.MergeAudit)
		}
		// #721: the merge delivers the objective without anyone marking it, and never accepts it; #1027: only once the
		// required checks passed on the exact merge commit.
		objectives := harness.store.graphs.objectives
		if early, _ := objectives.get(harness.graph().ObjectiveID); early.Delivery != nil || early.Status == "completed" {
			t.Fatalf("delegated merge delivered before post-merge verification: %s, delivery %#v", early.Status, early.Delivery)
		}
		passPostMerge(t, harness, commit(6))
		delivered, _ := objectives.get(harness.graph().ObjectiveID)
		if delivered.Status != "completed" || delivered.Delivery == nil || delivered.Delivery.MergeCommit != commit(6) ||
			delivered.Delivery.RunID != run.ID || delivered.Delivery.MergedBy != "delegate:"+delegate || delivered.Acceptance != nil {
			t.Fatalf("objective after the merge = %s, delivery %#v, acceptance %#v", delivered.Status, delivered.Delivery, delivered.Acceptance)
		}
		// Reconciliation is idempotent and does not overrule a person who reopens the work.
		objectives.mu.Lock()
		reopened := objectives.items[delivered.ID]
		reopened.Status, reopened.Progress = "in_progress", 50
		objectives.items[delivered.ID] = reopened
		objectives.mu.Unlock()
		objectives.reconcileDeliveries()
		if again, _ := objectives.get(delivered.ID); again.Status != "in_progress" || again.Revision != reopened.Revision {
			t.Fatalf("reconciliation changed reopened work: %s revision %d", again.Status, again.Revision)
		}
	}
}
