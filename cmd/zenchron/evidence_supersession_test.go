package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// #733: evidence is append-only; a correction supersedes an earlier record with a reason, a withdrawal leaves the check
// unverified, and the merge gate and report count only effective records.
func TestEvidenceCorrectionSupersedesWithoutErasingHistory(t *testing.T) {
	harness, run, _ := publishedCandidate(t, true)
	record := func(body string) int {
		return harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/evidence", body).Code
	}
	browser := func(result, extra string) string {
		return `{"kind":"browser","commit_sha":"` + commit(4) + `","result":"` + result + `","summary":"Opened / at 390.","as_delegate":"` +
			delegate + `"` + extra + `}`
	}
	status := func() string {
		report, _ := harness.deliveryReport(harness.graph().ID)
		return criterionOf(report, "integrate", "browser").Status
	}
	gate := func() string {
		_, _, problem := harness.store.delegatedMergeCheck(requestAccess{user: localOperator}, delegate, "github.com/acme/platform", run.PullRequestNumber, commit(4))
		return problem
	}
	if code := record(browser("failed", "")); code != http.StatusCreated || status() != criterionFailed || gate() == "" {
		t.Fatalf("erroneous failure: %d %s %q", code, status(), gate())
	}
	for name, body := range map[string]string{
		"no reason":        browser("passed", `,"supersedes":0`),
		"unknown record":   browser("passed", `,"supersedes":7,"reason":"x"`),
		"other candidate":  strings.Replace(browser("passed", `,"supersedes":0,"reason":"x"`), commit(4), commit(5), 1),
		"withdrawal alone": browser("withdrawn", ""),
	} {
		if code := record(body); code == http.StatusCreated {
			t.Fatalf("%s: correction accepted", name)
		}
	}
	// Withdrawing the erroneous failure without replacement leaves the criterion unverified, and the gate still refuses.
	if code := record(browser("withdrawn", `,"supersedes":0,"reason":"The check matched names only."`)); code != http.StatusCreated ||
		status() != criterionOutstanding || !strings.Contains(gate(), "record passed browser evidence") {
		t.Fatalf("withdrawal: %d %s %q", code, status(), gate())
	}
	// The same record cannot be corrected twice; a stale correction is refused.
	if code := record(browser("passed", `,"supersedes":0,"reason":"again"`)); code != http.StatusConflict {
		t.Fatalf("second correction of one record = %d, want 409", code)
	}
	// A passing replacement must itself be evidence: a new browser record, which supersedes the withdrawal.
	if code := record(browser("passed", `,"supersedes":1,"reason":"Re-checked names and descriptions."`)); code != http.StatusCreated ||
		status() != criterionEvidenced || gate() != "" {
		t.Fatalf("verified correction: %d %s %q", code, status(), gate())
	}
	harness.restart()
	stored, _ := harness.store.get(run.ID)
	if len(stored.Evidence) != 3 || stored.Evidence[0].Result != "failed" || stored.Evidence[2].Supersedes == nil ||
		*stored.Evidence[2].Supersedes != 1 || status() != criterionEvidenced {
		t.Fatalf("history after restart = %s", fmt.Sprint(stored.Evidence))
	}
}
