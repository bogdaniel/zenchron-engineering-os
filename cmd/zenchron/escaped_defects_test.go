package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func escapedDefectBody(sha, extra string) string {
	discovered := time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano)
	return `{"commit_sha":"` + sha + `","severity":"high","title":"Export drops the last row","evidence":"#412",` +
		`"requirement":"objective:usage-export#csv-complete","discovered_at":"` + discovered + `"` + extra + `}`
}

func evaluationOver(t *testing.T, harness *graphHarness) agentEvaluation {
	t.Helper()
	var evaluation agentEvaluation
	response := harness.call(http.MethodGet, "/api/v1/agent-evaluations", "")
	if err := json.NewDecoder(response.Body).Decode(&evaluation); err != nil || response.Code != http.StatusOK {
		t.Fatalf("evaluation HTTP %d: %v", response.Code, err)
	}
	return evaluation
}

func integratorCohort(t *testing.T, evaluation agentEvaluation) agentCohort {
	t.Helper()
	for _, cohort := range evaluation.Cohorts {
		if cohort.Role == roleIntegrator {
			return cohort
		}
	}
	t.Fatalf("no integrator cohort in %+v", evaluation.Cohorts)
	return agentCohort{}
}

// #815: escaped defects are recorded against a merged candidate with provenance, refused for an unmerged run, another
// commit, an invalid record or a caller who may not read the repository, withdrawn append-only, counted in the
// delivering cohort with a known state, and kept across a restart.
func TestEscapedDefectsAreRecordedAgainstDeliveredCandidates(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	path := "/api/v1/agent-runs/" + run.ID + "/escaped-defects"
	if code := harness.call(http.MethodPost, path, escapedDefectBody(commit(4), "")).Code; code != http.StatusConflict {
		t.Fatalf("defect on an unmerged candidate = %d, want 409", code)
	}
	if cohort := integratorCohort(t, evaluationOver(t, harness)); cohort.EscapedDefectsState != defectsUnknown {
		t.Fatalf("unmerged cohort = %+v", cohort)
	}
	if evaluation := evaluationOver(t, harness); evaluation.Unknown[0] != escapedDefectsUnknown {
		t.Fatalf("unknown = %v", evaluation.Unknown)
	}
	if err := harness.store.recordMerge(run.ID, mergeRecord{By: localOperator, CandidateSHA: commit(4), HeadSHA: commit(4),
		MergeCommit: commit(7), At: time.Now().UTC().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if cohort := integratorCohort(t, evaluationOver(t, harness)); cohort.EscapedDefectsState != defectsVerifiedZero ||
		cohort.DeliveredCandidates != 1 || cohort.EscapedDefects != 0 {
		t.Fatalf("merged candidate without defects = %+v, want a verified zero", cohort)
	}
	for name, body := range map[string]string{
		"no requirement":     strings.Replace(escapedDefectBody(commit(4), ""), "objective:usage-export#csv-complete", "", 1),
		"before the merge":   escapedDefectBody(commit(4), `,"discovered_at":"2020-01-01T00:00:00Z"`),
		"another commit":     escapedDefectBody(commit(5), ""),
		"no severity":        strings.Replace(escapedDefectBody(commit(4), ""), "high", "", 1),
		"bad evidence":       strings.Replace(escapedDefectBody(commit(4), ""), "#412", "ftp://x", 1),
		"defect and reason":  escapedDefectBody(commit(4), `,"reason":"x"`),
		"ungranted delegate": escapedDefectBody(commit(4), `,"as_delegate":"Nobody"`),
	} {
		code := harness.call(http.MethodPost, path, body).Code
		if code != http.StatusConflict && code != http.StatusBadRequest && code != http.StatusForbidden {
			t.Fatalf("%s: HTTP %d, want a refusal", name, code)
		}
	}
	if code := harness.call(http.MethodPost, path, escapedDefectBody(commit(5), "")).Code; code != http.StatusConflict {
		t.Fatalf("mismatched commit = %d, want 409", code)
	}
	outsider := requestAccess{enforced: true, user: "dev", repositories: []string{"github.com/acme/other"}}
	if code := harness.callAs(outsider, http.MethodPost, path, escapedDefectBody(commit(4), "")).Code; code != http.StatusNotFound {
		t.Fatalf("caller who may not read the repository = %d, want 404", code)
	}
	var recorded escapedDefect
	response := harness.call(http.MethodPost, path, escapedDefectBody(commit(4), `,"as_delegate":"`+delegate+`"`))
	if err := json.NewDecoder(response.Body).Decode(&recorded); err != nil || response.Code != http.StatusCreated ||
		recorded.By != "delegate:"+delegate || recorded.RunID != run.ID || recorded.At.IsZero() {
		t.Fatalf("record: HTTP %d %+v %v", response.Code, recorded, err)
	}
	second := strings.Replace(escapedDefectBody(commit(4), ""), "#412", "https://github.com/acme/platform/issues/413", 1)
	if code := harness.call(http.MethodPost, path, second).Code; code != http.StatusCreated {
		t.Fatalf("second defect = %d", code)
	}
	withdraw := `{"commit_sha":"` + commit(4) + `","withdraws":"` + recorded.ID + `","reason":"Not a regression; old behavior."}`
	if code := harness.call(http.MethodPost, path, withdraw).Code; code != http.StatusCreated {
		t.Fatalf("withdrawal = %d", code)
	}
	if code := harness.call(http.MethodPost, path, withdraw).Code; code != http.StatusConflict {
		t.Fatalf("second withdrawal = %d, want 409", code)
	}
	remediate := func(target string) string {
		return `{"commit_sha":"` + commit(4) + `","remediates":"` + target + `","fix_commit":"` + commit(8) +
			`","fix_pull_request":"#420","verification":"https://github.com/acme/platform/actions/runs/9"}`
	}
	if code := harness.call(http.MethodPost, path, remediate(recorded.ID)).Code; code != http.StatusConflict {
		t.Fatalf("remediation of a withdrawn defect = %d, want 409", code)
	}
	harness.store.mu.Lock()
	standing := harness.store.escapedDefects[1]
	harness.store.mu.Unlock()
	if standing.GraphID == "" || standing.Requirement == "" || standing.DiscoveredAt == nil {
		t.Fatalf("defect lacks its links: %+v", standing)
	}
	if code := harness.call(http.MethodPost, path, remediate(standing.ID)).Code; code != http.StatusCreated {
		t.Fatalf("remediation = %d", code)
	}
	if code := harness.call(http.MethodPost, path, remediate(standing.ID)).Code; code != http.StatusConflict {
		t.Fatalf("second remediation = %d, want 409", code)
	}
	if code := harness.call(http.MethodPost, path, strings.Replace(remediate(standing.ID), "#420", "", 1)).Code; code != http.StatusBadRequest {
		t.Fatalf("remediation without its pull request = %d, want 400", code)
	}
	check := func(when string) {
		evaluation := evaluationOver(t, harness)
		cohort := integratorCohort(t, evaluation)
		if cohort.DeliveredCandidates != 1 || cohort.EscapedDefects != 1 || cohort.EscapedDefectsState != defectsRecorded ||
			slices.Contains(evaluation.Unknown, escapedDefectsUnknown) {
			t.Fatalf("%s: cohort %+v, unknown %v", when, cohort, evaluation.Unknown)
		}
	}
	check("before restart")
	harness.restart()
	check("after restart")
	harness.store.mu.Lock()
	records := len(harness.store.escapedDefects)
	harness.store.mu.Unlock()
	if records != 4 {
		t.Fatalf("records after restart = %d, want 4 (withdrawal and remediation keep the originals)", records)
	}
}

// #815: a delivered WorkGraph candidate's defects count for its produce units and for reviewers that accepted it,
// never for a reviewer that blocked or for another graph.
func TestEscapedDefectsAttributeToProducersAndAcceptingReviewers(t *testing.T) {
	outcome := func(role string, review *unitEvidence, delivered bool) runOutcome {
		return runOutcome{Provider: "codex", ProviderVersion: "1", Role: role, Repository: "acme/api", Status: "succeeded",
			Review: review, Delivered: delivered}
	}
	runs := []evaluatedRun{
		{id: "merge", graphID: "g", outcome: outcome(roleIntegrator, nil, true)},
		{id: "api", graphID: "g", outcome: outcome(roleProducer, &unitEvidence{Kind: unitProduce}, false)},
		{id: "accept", graphID: "g", outcome: outcome(roleReviewer, &unitEvidence{Kind: unitReview, Verdict: "accept"}, false)},
		{id: "block", graphID: "g", outcome: outcome(roleReviewer, &unitEvidence{Kind: unitReview, Verdict: "block"}, false)},
		{id: "other", graphID: "h", outcome: outcome(roleProducer, &unitEvidence{Kind: unitProduce}, false)},
	}
	got := attributeEscapedDefects(runs, map[string]int{"merge": 2})
	for index, want := range []int{2, 2, 2, 0, 0} {
		delivered := 1
		if want == 0 {
			delivered = 0
		}
		if got[index].escapedDefects != want || got[index].deliveredCandidates != delivered {
			t.Fatalf("%s: %d defects over %d candidates", runs[index].id, got[index].escapedDefects, got[index].deliveredCandidates)
		}
	}
}
