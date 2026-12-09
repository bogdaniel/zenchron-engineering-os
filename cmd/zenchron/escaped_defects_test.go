package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func recentTime() string {
	return time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano)
}

func escapedDefectBody(sha, requirement, extra string) string {
	return `{"commit_sha":"` + sha + `","severity":"high","title":"Export drops the last row","evidence":"#412",` +
		`"requirement":"` + requirement + `","discovered_at":"` + recentTime() + `"` + extra + `}`
}

func attestationBody(sha string) string {
	return `{"commit_sha":"` + sha + `","observed_until":"` + recentTime() + `","evidence":"https://github.com/acme/platform/issues/1"}`
}

func remediationBody(sha, target, fix string) string {
	return `{"commit_sha":"` + sha + `","remediates":"` + target + `","fix_commit":"` + fix +
		`","fix_pull_request":"#420","verification":"https://github.com/acme/platform/actions/runs/9"}`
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

func recordDefect(t *testing.T, harness *graphHarness, path, body string, want int) escapedDefect {
	t.Helper()
	var record escapedDefect
	response := harness.call(http.MethodPost, path, body)
	if response.Code != want {
		t.Fatalf("%s: HTTP %d %s, want %d", body, response.Code, response.Body, want)
	}
	if want == http.StatusCreated {
		if err := json.NewDecoder(response.Body).Decode(&record); err != nil {
			t.Fatal(err)
		}
	}
	return record
}

// deliveredCandidate publishes a WorkGraph candidate and records its merge; the run's head then moves on, so records
// must name the merge audit's candidate, not the run's current commit.
func deliveredCandidate(t *testing.T) (*graphHarness, agentRun, string) {
	t.Helper()
	harness, run, _ := publishedCandidate(t, false)
	path := "/api/v1/agent-runs/" + run.ID + "/escaped-defects"
	recordDefect(t, harness, path, escapedDefectBody(commit(4), harness.objectiveID, ""), http.StatusConflict)
	if err := harness.store.recordMerge(run.ID, mergeRecord{By: localOperator, CandidateSHA: commit(4), HeadSHA: commit(4),
		MergeCommit: commit(7), At: time.Now().UTC().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	harness.store.mu.Lock()
	moved := harness.store.items[run.ID]
	moved.CommitSHA = commit(5)
	harness.store.items[run.ID] = moved
	harness.store.mu.Unlock()
	return harness, run, path
}

// #815: records name the merge audit's candidate, a requirement of the run's plan visible to the caller, and are
// refused for an unmerged run, another commit, invalid records, an ungranted delegate or an unreadable repository.
func TestEscapedDefectsAreRecordedAgainstDeliveredCandidates(t *testing.T) {
	harness, run, path := deliveredCandidate(t)
	objective := harness.objectiveID
	for name, body := range map[string]string{
		"the run's later head":   escapedDefectBody(commit(5), objective, ""),
		"another commit":         escapedDefectBody(commit(6), objective, ""),
		"unresolvable objective": escapedDefectBody(commit(4), strings.Repeat("e", 32), ""),
		"free-text requirement":  escapedDefectBody(commit(4), "the export works", ""),
		"no severity":            strings.Replace(escapedDefectBody(commit(4), objective, ""), "high", "", 1),
		"bad evidence":           strings.Replace(escapedDefectBody(commit(4), objective, ""), "#412", "ftp://x", 1),
		"before the merge":       escapedDefectBody(commit(4), objective, `,"discovered_at":"2020-01-01T00:00:00Z"`),
		"defect and reason":      escapedDefectBody(commit(4), objective, `,"reason":"x"`),
		"ungranted delegate":     escapedDefectBody(commit(4), objective, `,"as_delegate":"Nobody"`),
	} {
		code := harness.call(http.MethodPost, path, body).Code
		if code != http.StatusConflict && code != http.StatusBadRequest && code != http.StatusForbidden {
			t.Fatalf("%s: HTTP %d, want a refusal", name, code)
		}
	}
	outsider := requestAccess{enforced: true, user: "dev", repositories: []string{"github.com/acme/other"}}
	if code := harness.callAs(outsider, http.MethodPost, path, escapedDefectBody(commit(4), objective, "")).Code; code != http.StatusNotFound {
		t.Fatalf("caller who may not read the repository = %d, want 404", code)
	}
	// A reader of the repository who may not see the objective cannot resolve it.
	reader := requestAccess{enforced: true, user: "dev", repositories: []string{run.Repository}}
	if code := harness.callAs(reader, http.MethodPost, path, escapedDefectBody(commit(4), objective, "")).Code; code != http.StatusBadRequest {
		t.Fatalf("objective hidden from the caller = %d, want 400", code)
	}
	recorded := recordDefect(t, harness, path, escapedDefectBody(commit(4), objective, `,"as_delegate":"`+delegate+`"`), http.StatusCreated)
	if recorded.By != "delegate:"+delegate || recorded.RunID != run.ID || recorded.GraphID == "" ||
		recorded.ObjectiveID != objective || recorded.CommitSHA != commit(4) || recorded.DiscoveredAt == nil {
		t.Fatalf("record lacks its links: %+v", recorded)
	}
}

// #815: absence of records is unknown, never zero; an attestation makes a verified zero, a defect makes recorded,
// withdrawal and remediation are append-only, and all of it survives a restart.
func TestEscapedDefectStatesAndRemediation(t *testing.T) {
	harness, run, path := deliveredCandidate(t)
	state := func(want string, defects, candidates int, known bool) {
		t.Helper()
		evaluation := evaluationOver(t, harness)
		cohort := integratorCohort(t, evaluation)
		if cohort.EscapedDefectsState != want || cohort.EscapedDefects != defects || cohort.DeliveredCandidates != candidates ||
			slices.Contains(evaluation.Unknown, escapedDefectsUnknown) == known {
			t.Fatalf("want %s with %d defects (known %v): cohort %+v, unknown %v", want, defects, known, cohort, evaluation.Unknown)
		}
	}
	state(defectsUnknown, 0, 1, false)
	recordDefect(t, harness, path, strings.Replace(attestationBody(commit(4)), `,"evidence"`, `,"title":"x","evidence"`, 1), http.StatusBadRequest)
	attestation := recordDefect(t, harness, path, attestationBody(commit(4)), http.StatusCreated)
	state(defectsVerifiedZero, 0, 1, true)
	withdraw := func(target string) string {
		return `{"commit_sha":"` + commit(4) + `","withdraws":"` + target + `","reason":"Observed on the wrong build."}`
	}
	recordDefect(t, harness, path, withdraw(attestation.ID), http.StatusCreated)
	state(defectsUnknown, 0, 1, false)
	first := recordDefect(t, harness, path, escapedDefectBody(commit(4), harness.objectiveID, ""), http.StatusCreated)
	second := recordDefect(t, harness, path, escapedDefectBody(commit(4), harness.objectiveID, ""), http.StatusCreated)
	recordDefect(t, harness, path, attestationBody(commit(4)), http.StatusConflict)
	recordDefect(t, harness, path, withdraw(first.ID), http.StatusCreated)
	recordDefect(t, harness, path, withdraw(first.ID), http.StatusConflict)
	recordDefect(t, harness, path, remediationBody(commit(4), first.ID, commit(8)), http.StatusConflict)
	// The fix must itself be a merged candidate of this repository.
	recordDefect(t, harness, path, remediationBody(commit(4), second.ID, commit(8)), http.StatusConflict)
	fixRun := run
	fixRun.ID = strings.Repeat("f", 32)
	fixRun.MergeAudit = &mergeRecord{By: localOperator, CandidateSHA: commit(8), HeadSHA: commit(8), MergeCommit: commit(9),
		At: time.Now().UTC()}
	harness.store.mu.Lock()
	harness.store.items[fixRun.ID] = fixRun
	harness.store.mu.Unlock()
	early := run
	early.ID = strings.Repeat("e", 32)
	early.MergeAudit = &mergeRecord{By: localOperator, CandidateSHA: commit(3), HeadSHA: commit(3), MergeCommit: commit(2),
		At: time.Now().UTC().Add(-2 * time.Hour)}
	harness.store.mu.Lock()
	harness.store.items[early.ID] = early
	harness.store.mu.Unlock()
	// A fix merged before the defect was discovered cannot verify it, and the defective candidate is no fix.
	recordDefect(t, harness, path, remediationBody(commit(4), second.ID, commit(3)), http.StatusConflict)
	recordDefect(t, harness, path, remediationBody(commit(4), second.ID, commit(4)), http.StatusConflict)
	// Another reader of the repository may not withdraw someone else's record.
	other := requestAccess{enforced: true, user: "someone-else", repositories: []string{run.Repository}}
	if code := harness.callAs(other, http.MethodPost, path, withdraw(second.ID)).Code; code != http.StatusForbidden {
		t.Fatalf("withdrawal by a different user = %d, want 403", code)
	}
	recordDefect(t, harness, path, strings.Replace(remediationBody(commit(4), second.ID, commit(8)), "#420", "", 1), http.StatusBadRequest)
	remediation := recordDefect(t, harness, path, remediationBody(commit(4), second.ID, commit(8)), http.StatusCreated)
	if remediation.FixRunID != fixRun.ID {
		t.Fatalf("remediation = %+v, want the fixing run linked", remediation)
	}
	recordDefect(t, harness, path, remediationBody(commit(4), second.ID, commit(8)), http.StatusConflict)
	state(defectsRecorded, 1, 3, false)
	harness.restart()
	// The fixing run was inserted for the test and never persisted, so only the defective candidate remains.
	state(defectsRecorded, 1, 1, false)
	harness.store.mu.Lock()
	records := len(harness.store.escapedDefects)
	harness.store.mu.Unlock()
	if records != 6 {
		t.Fatalf("records after restart = %d, want 6 (withdrawals and remediation keep the originals)", records)
	}
}

// #815: a delivered candidate counts once per graph however many runs delivered it, distinct candidates count apart,
// and only produce units and reviewers that accepted share it.
func TestEscapedDefectsAttributeToProducersAndAcceptingReviewers(t *testing.T) {
	outcome := func(role string, review *unitEvidence, candidate string) runOutcome {
		return runOutcome{Provider: "codex", ProviderVersion: "1", Role: role, Repository: "acme/api", Status: "succeeded",
			Review: review, MergedCandidate: candidate}
	}
	runs := []evaluatedRun{
		{id: "merge-a", graphID: "g", outcome: outcome(roleIntegrator, nil, commit(1))},
		{id: "merge-a-again", graphID: "g", outcome: outcome(roleIntegrator, nil, commit(1))},
		{id: "merge-b", graphID: "g", outcome: outcome(roleIntegrator, nil, commit(2))},
		{id: "api", graphID: "g", outcome: outcome(roleProducer, &unitEvidence{Kind: unitProduce}, "")},
		{id: "accept", graphID: "g", outcome: outcome(roleReviewer, &unitEvidence{Kind: unitReview, Verdict: "accept"}, "")},
		{id: "block", graphID: "g", outcome: outcome(roleReviewer, &unitEvidence{Kind: unitReview, Verdict: "block"}, "")},
		{id: "other", graphID: "h", outcome: outcome(roleProducer, &unitEvidence{Kind: unitProduce}, "")},
	}
	got := attributeEscapedDefects(runs, map[string]candidateRecords{"merge-a": {defects: 1}, "merge-a-again": {defects: 1},
		"merge-b": {attested: true}})
	for index, want := range []struct{ candidates, defects, attested int }{
		{1, 2, 0}, {0, 0, 0}, {1, 0, 1}, {2, 2, 1}, {2, 2, 1}, {0, 0, 0}, {0, 0, 0},
	} {
		if got[index].deliveredCandidates != want.candidates || got[index].escapedDefects != want.defects ||
			got[index].attestedClean != want.attested {
			t.Fatalf("%s: %d candidates, %d defects, %d attested; want %+v", runs[index].id, got[index].deliveredCandidates,
				got[index].escapedDefects, got[index].attestedClean, want)
		}
	}
}
