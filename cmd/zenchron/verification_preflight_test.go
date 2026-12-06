package main

import (
	"net/http"
	"strings"
	"testing"
)

// #703: a plan whose worker has no verify commands for the repository is refused at approval, before any run, since
// its integrated candidate could never be verified or published. A worker that does not report it is not refused.
func TestPlanApprovalRefusesWithoutVerificationOnTheWorker(t *testing.T) {
	for _, setup := range []string{"missing", "configured", ""} {
		harness := newGraphHarness(t)
		verification := ""
		if setup != "" {
			verification = `,"verification":"` + setup + `"`
		}
		body := `{"name":"worker","providers":[{"id":"codex-cli","version":"1.2.3","ready":true}],"projects":[{"id":"` +
			testProjectID + `","name":"platform","branch":"main","git_remote":"github.com/acme/platform","head":"` + commit(9) +
			`"` + verification + `}]}`
		if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
			t.Fatalf("heartbeat = %d", response.Code)
		}
		plan, _ := harness.propose(harness.reviewedPlan())
		response := harness.call(http.MethodPost, harness.approvePath(plan.Revision), "")
		refused := response.Code == http.StatusConflict && strings.Contains(response.Body.String(), "no verify commands")
		if refused != (setup == "missing") {
			t.Fatalf("verification %q: approval = %d %s", setup, response.Code, response.Body.String())
		}
		if setup == "missing" && harness.runCount() != 0 {
			t.Fatal("a run was queued for a plan that could never be verified")
		}
	}
}
