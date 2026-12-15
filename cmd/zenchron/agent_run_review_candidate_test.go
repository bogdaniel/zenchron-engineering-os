package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// runReviewBody is a run review naming the candidate the reviewer saw: the run's commit and its diff attempt (#1107).
func runReviewBody(comment, commitSHA string, diffAttempt int) string {
	encoded, _ := json.Marshal(map[string]any{"comment": comment, "commit_sha": commitSHA, "diff_attempt": diffAttempt})
	return string(encoded)
}

// currentReviewBody reviews the run's candidate as it stands, as a reviewer who just viewed its diff would.
func (harness *deliveryHarness) currentReviewBody(runID, comment string) string {
	item := harness.run(runID)
	return runReviewBody(comment, item.CommitSHA, item.DiffAttempt)
}

// reviewedCandidateRun finishes attempt 1 at testCommit (C1), requests changes on it and finishes attempt 2 with
// secondResult, so the run's current candidate is no longer the one a reviewer of attempt 1 saw.
func reviewedCandidateRun(t *testing.T, secondResult string) (*deliveryHarness, agentRun) {
	t.Helper()
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	first := strings.Replace(pushedResult, `"branch_pushed":true`, `"branch_pushed":false`, 1)
	if _, status := harness.finish(run.ID, first); status != http.StatusOK {
		t.Fatalf("attempt 1 returned HTTP %d", status)
	}
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/request-changes",
		runReviewBody("Bound the retry.", testCommit, 1)); response.Code != http.StatusOK {
		t.Fatalf("request changes on attempt 1 returned HTTP %d: %s", response.Code, response.Body.String())
	}
	if command := harness.claim(); command.Attempts != 2 {
		t.Fatalf("follow-up claim = %#v", command)
	}
	if _, status := harness.finish(run.ID, secondResult); status != http.StatusOK {
		t.Fatalf("attempt 2 returned HTTP %d", status)
	}
	return harness, harness.run(run.ID)
}

func secondCommittedAttempt(commitSHA string) string {
	result := strings.Replace(pushedResult, `"attempts":1`, `"attempts":2`, 1)
	result = strings.Replace(result, testCommit, commitSHA, 1)
	return strings.Replace(result, `"branch_pushed":true`, `"branch_pushed":false`, 1)
}

// assertRunReviewRefused checks a refused review left the run exactly as it was: no comment, no requeue.
func assertRunReviewRefused(t *testing.T, harness *deliveryHarness, before agentRun, body string, wantStatus int) {
	t.Helper()
	for _, action := range []string{"/comments", "/request-changes"} {
		response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+before.ID+action, body)
		if response.Code != wantStatus {
			t.Fatalf("%s with %s returned HTTP %d, want %d: %s", action, body, response.Code, wantStatus, response.Body.String())
		}
		if wantStatus == http.StatusBadRequest && !strings.Contains(response.Body.String(), "reload") {
			t.Fatalf("%s refusal does not tell the reviewer to reload: %q", action, response.Body.String())
		}
	}
	after := harness.run(before.ID)
	if len(after.ReviewComments) != len(before.ReviewComments) || after.Status != before.Status || after.Attempts != before.Attempts {
		t.Fatalf("refused review changed the run: comments %d -> %d, status %s -> %s, attempts %d -> %d",
			len(before.ReviewComments), len(after.ReviewComments), before.Status, after.Status, before.Attempts, after.Attempts)
	}
	if response := harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/claim", ""); response.Code != http.StatusNoContent {
		t.Fatalf("refused review requeued work: claim returned HTTP %d", response.Code)
	}
}

func TestRunReviewRefusesFeedbackForAMovedCandidate(t *testing.T) {
	secondCommit := strings.Repeat("c", 40)
	harness, before := reviewedCandidateRun(t, secondCommittedAttempt(secondCommit))
	if before.CommitSHA != secondCommit || before.DiffAttempt != 2 || before.Status != "succeeded" {
		t.Fatalf("run did not move to C2: %#v", before)
	}
	assertRunReviewRefused(t, harness, before, runReviewBody("Stale feedback for C1.", testCommit, 1), http.StatusConflict)
}

// An attempt that reports a diff but no commit moves the diff while the commit stays C1, so the commit alone is not
// the reviewed candidate: feedback on attempt 1's diff must not land on attempt 2's.
func TestRunReviewRefusesAMovedAttemptOnTheSameCommit(t *testing.T) {
	harness, before := reviewedCandidateRun(t,
		`{"status":"failed","error":"provider failed","attempts":2,"diff":"diff --git a/b b/b\n+partial\n"}`)
	if before.CommitSHA != testCommit || before.DiffAttempt != 2 {
		t.Fatalf("run did not keep C1 with a new diff attempt: %#v", before)
	}
	assertRunReviewRefused(t, harness, before, runReviewBody("Feedback on attempt 1.", testCommit, 1), http.StatusConflict)
	assertRunReviewRefused(t, harness, before, runReviewBody("Candidate review on an uncommitted attempt.", testCommit, 2), http.StatusConflict)
}

func TestRunReviewAdmitsTheReviewedCandidate(t *testing.T) {
	secondCommit := strings.Repeat("c", 40)
	harness, before := reviewedCandidateRun(t, secondCommittedAttempt(secondCommit))
	response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+before.ID+"/request-changes",
		runReviewBody("Feedback for C2.", strings.ToUpper(secondCommit), 2))
	var queued agentRun
	if err := json.NewDecoder(response.Body).Decode(&queued); err != nil || response.Code != http.StatusOK ||
		queued.Status != "queued" || len(queued.ReviewComments) != len(before.ReviewComments)+1 {
		t.Fatalf("review of the current candidate = %#v, HTTP %d, %v", queued, response.Code, err)
	}
	if command := harness.claim(); !strings.Contains(command.Prompt, "Feedback for C2.") {
		t.Fatalf("follow-up claim does not carry the feedback: %#v", command)
	}
}

// A run whose attempt failed before it committed has no commit; its candidate is the empty commit at that attempt.
func TestRunReviewBindsACommitlessRunToItsAttempt(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	if _, status := harness.finish(run.ID,
		`{"status":"failed","error":"provider failed","attempts":1,"diff":"diff --git a/a b/a\n+partial\n"}`); status != http.StatusOK {
		t.Fatalf("finish returned HTTP %d", status)
	}
	before := harness.run(run.ID)
	assertRunReviewRefused(t, harness, before, runReviewBody("Wrong commit.", testCommit, 1), http.StatusConflict)
	assertRunReviewRefused(t, harness, before, runReviewBody("Retry without attempt provenance.", "", 1), http.StatusConflict)
	unchanged := harness.run(run.ID)
	if unchanged.Status != "failed" || unchanged.CommitSHA != "" || len(unchanged.ReviewComments) != 0 {
		t.Fatalf("candidate review changed a commitless attempt: %#v", unchanged)
	}
}

func TestRunReviewWithACommitRefusesAnEmptyCandidate(t *testing.T) {
	harness, before := reviewedCandidateRun(t, secondCommittedAttempt(strings.Repeat("c", 40)))
	assertRunReviewRefused(t, harness, before, runReviewBody("No commit named.", "", 2), http.StatusConflict)
}

func TestRunReviewRequiresTheReviewedCandidate(t *testing.T) {
	harness, before := reviewedCandidateRun(t, secondCommittedAttempt(strings.Repeat("c", 40)))
	for _, body := range []string{
		`{"comment":"No candidate."}`,
		`{"comment":"No commit.","diff_attempt":2}`,
		`{"comment":"No attempt.","commit_sha":"` + strings.Repeat("c", 40) + `"}`,
		runReviewBody("Malformed commit.", "abc", 2),
		runReviewBody("Short commit.", strings.Repeat("c", 7), 2),
		runReviewBody("Zero attempt.", strings.Repeat("c", 40), 0),
	} {
		assertRunReviewRefused(t, harness, before, body, http.StatusBadRequest)
	}
}

func attemptReviewBody(comment, feedbackType string, attempt agentRunAttempt) string {
	encoded, _ := json.Marshal(map[string]any{
		"comment": comment, "feedback_type": feedbackType, "attempt": attempt.Attempt,
		"execution_id": attempt.ExecutionID, "source_baseline": attempt.SourceBaseline,
	})
	return string(encoded)
}

func TestCommitlessAttemptFeedbackIsTypedAndAttemptBound(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	if _, status := harness.finish(run.ID,
		`{"status":"failed","error":"provider failed","attempts":1,"base_commit":"`+testCommit+`"}`); status != http.StatusOK {
		t.Fatalf("attempt 1 finish returned HTTP %d", status)
	}
	first := harness.run(run.ID)
	attemptA := first.AttemptLog[0]
	if attemptA.SourceBaseline == "" || attemptA.ExecutionID == "" || attemptA.ResultCommitSHA != "" || attemptA.FinishedAt == nil {
		t.Fatalf("attempt 1 provenance is incomplete: %#v", attemptA)
	}
	var listed []agentRun
	listResponse := harness.call(http.MethodGet, "/api/v1/agent-runs", "")
	if err := json.NewDecoder(listResponse.Body).Decode(&listed); err != nil || listResponse.Code != http.StatusOK ||
		len(listed) != 1 || listed[0].CanRequestChanges || !listed[0].CanRemediateAttempt {
		t.Fatalf("attempt remediation capability was conflated with candidate review: HTTP %d, %#v, %v",
			listResponse.Code, listed, err)
	}
	for _, baseline := range []string{"", "not-a-commit"} {
		invalidBaseline := attemptA
		invalidBaseline.SourceBaseline = baseline
		response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/comments",
			attemptReviewBody("Invalid baseline.", "attempt-diagnostic", invalidBaseline))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("attempt feedback with source baseline %q returned HTTP %d: %s", baseline, response.Code, response.Body.String())
		}
	}

	diagnostic := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/comments",
		attemptReviewBody("Provider exited before producing a patch.", "attempt-diagnostic", attemptA))
	if diagnostic.Code != http.StatusOK || harness.run(run.ID).Status != "failed" {
		t.Fatalf("attempt diagnostic returned HTTP %d: %s", diagnostic.Code, diagnostic.Body.String())
	}
	stored := harness.run(run.ID).ReviewComments[0]
	if stored.FeedbackType != "attempt-diagnostic" || stored.RunID != run.ID || stored.Attempt != 1 ||
		stored.ExecutionID != attemptA.ExecutionID || stored.SourceBaseline != attemptA.SourceBaseline || stored.RequestChanges {
		t.Fatalf("attempt diagnostic lost its provenance: %#v", stored)
	}
	diagnosticAsRemediation := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/request-changes",
		attemptReviewBody("Diagnostic cannot request a code change.", "attempt-diagnostic", attemptA))
	if diagnosticAsRemediation.Code != http.StatusBadRequest || harness.run(run.ID).Status != "failed" ||
		len(harness.run(run.ID).ReviewComments) != 1 {
		t.Fatalf("diagnostic feedback changed candidate or run state: HTTP %d, %#v", diagnosticAsRemediation.Code, harness.run(run.ID))
	}

	remediation := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/request-changes",
		attemptReviewBody("Retry after fixing the provider failure.", "attempt-remediation", attemptA))
	if remediation.Code != http.StatusOK || harness.run(run.ID).Status != "queued" {
		t.Fatalf("attempt remediation returned HTTP %d: %s", remediation.Code, remediation.Body.String())
	}
	queued := harness.run(run.ID)
	remediationComment := queued.ReviewComments[len(queued.ReviewComments)-1]
	if remediationComment.RequestChanges || remediationComment.FeedbackType != "attempt-remediation" ||
		queued.CanRequestChanges || queued.CommitSHA != "" {
		t.Fatalf("attempt remediation became candidate-level review state: %#v", queued)
	}
	if command := harness.claim(); command.Attempts != 2 {
		t.Fatalf("follow-up claim = %#v", command)
	}
	if _, status := harness.finish(run.ID,
		`{"status":"failed","error":"provider failed again","attempts":2,"base_commit":"`+testCommit+`"}`); status != http.StatusOK {
		t.Fatalf("attempt 2 finish returned HTTP %d", status)
	}
	before := harness.run(run.ID)
	attemptB := before.AttemptLog[1]
	if attemptB.SourceBaseline == "" || attemptB.ExecutionID == "" || attemptB.ExecutionID == attemptA.ExecutionID ||
		attemptB.Attempt != 2 || attemptB.ResultCommitSHA != "" {
		t.Fatalf("attempt 2 provenance is incomplete: %#v", attemptB)
	}
	stale := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/comments",
		attemptReviewBody("Stale feedback from attempt 1.", "attempt-diagnostic", attemptA))
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale attempt feedback returned HTTP %d: %s", stale.Code, stale.Body.String())
	}
	unchanged := harness.run(run.ID)
	if len(unchanged.ReviewComments) != len(before.ReviewComments) || unchanged.Status != before.Status ||
		unchanged.Attempts != before.Attempts {
		t.Fatalf("stale attempt feedback changed the run: %#v", unchanged)
	}

	current := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/comments",
		attemptReviewBody("Attempt 2 diagnostic.", "attempt-diagnostic", attemptB))
	if current.Code != http.StatusOK {
		t.Fatalf("attempt 2 diagnostic returned HTTP %d: %s", current.Code, current.Body.String())
	}
	after := harness.run(run.ID)
	last := after.ReviewComments[len(after.ReviewComments)-1]
	if last.Attempt != 2 || last.ExecutionID != attemptB.ExecutionID || last.SourceBaseline != attemptB.SourceBaseline ||
		last.FeedbackType != "attempt-diagnostic" || after.Status != "failed" || after.CommitSHA != "" {
		t.Fatalf("attempt 2 feedback was not bound to its failed attempt: %#v", after)
	}
}

func TestAttemptRemediationHistoryMigratesOffCandidateRequestFlag(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	if _, status := harness.finish(run.ID,
		`{"status":"failed","error":"provider failed","attempts":1,"base_commit":"`+testCommit+`"}`); status != http.StatusOK {
		t.Fatalf("attempt finish returned HTTP %d", status)
	}
	attempt := harness.run(run.ID).AttemptLog[0]
	response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/request-changes",
		attemptReviewBody("Retry after fixing the provider failure.", "attempt-remediation", attempt))
	if response.Code != http.StatusOK {
		t.Fatalf("attempt remediation returned HTTP %d: %s", response.Code, response.Body.String())
	}

	harness.store.mu.Lock()
	item := harness.store.items[run.ID]
	item.ReviewComments[0].RequestChanges = true
	harness.store.items[run.ID] = item
	if err := harness.store.persistLocked(); err != nil {
		harness.store.mu.Unlock()
		t.Fatal(err)
	}
	harness.store.mu.Unlock()

	reopened, err := openAgentRunStore(harness.path, harness.store.registry, harness.store.agents)
	if err != nil {
		t.Fatalf("reopen legacy attempt feedback: %v", err)
	}
	loaded, _ := reopened.get(run.ID)
	if len(loaded.ReviewComments) != 1 || loaded.ReviewComments[0].FeedbackType != "attempt-remediation" ||
		loaded.ReviewComments[0].RequestChanges {
		t.Fatalf("legacy attempt feedback retained the candidate request flag: %#v", loaded.ReviewComments)
	}
}
