package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// The control plane's credential owner, as the delivery harness's fake GitHub names it.
const harnessActor = "control-plane-owner"

// appendReviewIntent writes the intent a control plane writes before its POST, as one that crashed right after would
// have left it.
func appendReviewIntent(t *testing.T, registry *workerRegistry, actor, head, event, body string) string {
	t.Helper()
	id := reviewOperationID("acme/platform", 23, head, actor, "operator", event, body)
	record := gitHubActionAudit{Actor: "operator", Role: legacyEngineeringBinding, ActorLogin: actor,
		Operation: "pull_request_review:" + event, Repository: "acme/platform", Number: 23, CandidateSHA: head,
		Authorization: "signed-in operator session; exact reviewed head", Outcome: gitHubActionUnknown, OperationID: id}
	if err := registry.appendGitHubActionAudit(record); err != nil {
		t.Fatal(err)
	}
	return id
}

// listedReview is a review as GitHub lists it, by login on head, with body ending in the operation's marker.
func listedReview(id int64, login, state, head, body, operationID string) gitHubReview {
	review := gitHubReview{ID: id, State: state, CommitID: head, AuthorAssociation: "OWNER",
		Body: body + "\n\n" + reviewOperationMarker(operationID)}
	review.User.Login = login
	return review
}

func listReviews(t *testing.T, reviews ...gitHubReview) string {
	t.Helper()
	encoded, err := json.Marshal(reviews)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func harnessReview(t *testing.T, harness *deliveryHarness, event, body, head string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/reviews",
		strings.NewReader(reviewPayload(body, event, head)))
	request.RemoteAddr = "127.0.0.1:12345"
	request = withRequestAccess(request, requestAccess{user: "operator"})
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", testProjectID)
	request.SetPathValue("number", "23")
	response := httptest.NewRecorder()
	harness.store.registry.reviewGitHubPullRequest(response, request)
	return response
}

// A change request GitHub created before the control plane crashed, with no receipt and nothing recorded on the run,
// reaches the run once through sync-reviews, is remembered as Zenchron's own, and its echo is never imported.
func TestReviewIntentCrashAfterWriteReachesRunThroughSync(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	registry := harness.store.registry
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	const request = "Handle the empty body too."
	operation := appendReviewIntent(t, registry, harnessActor, run.CommitSHA, "REQUEST_CHANGES", request)
	harness.reviews = listReviews(t, listedReview(publishedReviewID, harnessActor, "CHANGES_REQUESTED", run.CommitSHA,
		request, operation))
	for range 2 {
		if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", ""); response.Code != http.StatusOK {
			t.Fatalf("sync-reviews: HTTP %d %s", response.Code, response.Body.String())
		}
	}
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 1 || after.ReviewComments[0].Body != request || !after.ReviewComments[0].RequestChanges ||
		!slices.Equal(after.PublishedReviewIDs, []int64{publishedReviewID}) || after.ImportedReviewID != 0 {
		t.Fatalf("settled change request on the run: comments=%#v published=%v imported=%d",
			after.ReviewComments, after.PublishedReviewIDs, after.ImportedReviewID)
	}
	records := auditLines(t, registry.actionAuditPath)
	if outcomes := outcomesOf(records); !slices.Equal(outcomes, []any{"unknown", "succeeded"}) || records[1]["object_id"] != "511" {
		t.Fatalf("audit = %v", records)
	}
}

// Review of #1134: a review GitHub holds but the run can never record (here the run's review history is full, a domain
// conflict, not a persistence failure) must not wedge its intent as unknown. Retrying cannot change the conflict, so the
// review is audited as published and its id remembered, which keeps its echo from being imported as human feedback.
func TestReviewIntentTheRunCannotRecordStillSettles(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	registry := harness.store.registry
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	const request = "Handle the empty body too."
	operation := appendReviewIntent(t, registry, harnessActor, run.CommitSHA, "REQUEST_CHANGES", request)
	harness.reviews = listReviews(t, listedReview(publishedReviewID, harnessActor, "CHANGES_REQUESTED", run.CommitSHA,
		request, operation))
	if _, status, message := harness.store.update(run.ID, func(item *agentRun) (int, string) {
		item.ReviewComments = make([]agentRunComment, maxAgentRunComments)
		return 0, ""
	}); status != 0 {
		t.Fatalf("fill the run's review history: %d %s", status, message)
	}
	for range 2 {
		if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", ""); response.Code != http.StatusOK {
			t.Fatalf("sync-reviews with an unrecordable review: HTTP %d %s", response.Code, response.Body.String())
		}
	}
	after := harness.run(run.ID)
	if len(after.ReviewComments) != maxAgentRunComments || !slices.Equal(after.PublishedReviewIDs, []int64{publishedReviewID}) ||
		after.ImportedReviewID != 0 {
		t.Fatalf("run after settling: comments=%d published=%v imported=%d", len(after.ReviewComments), after.PublishedReviewIDs,
			after.ImportedReviewID)
	}
	records := auditLines(t, registry.actionAuditPath)
	if outcomes := outcomesOf(records); !slices.Equal(outcomes, []any{"unknown", "succeeded"}) || records[1]["object_id"] != "511" {
		t.Fatalf("audit = %v", records)
	}
}

func TestReviewIntentPersistenceFailureStaysRetryable(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	registry := harness.store.registry
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	const request = "Persist this review before settling its intent."
	operation := appendReviewIntent(t, registry, harnessActor, run.CommitSHA, "REQUEST_CHANGES", request)
	harness.reviews = listReviews(t, listedReview(publishedReviewID, harnessActor, "CHANGES_REQUESTED", run.CommitSHA,
		request, operation))

	storePath := harness.store.path
	harness.store.path = t.TempDir()
	failed := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", "")
	if failed.Code != http.StatusBadGateway {
		t.Fatalf("sync with failed persistence = %d %s", failed.Code, failed.Body.String())
	}
	if records := auditLines(t, registry.actionAuditPath); len(records) != 1 || records[0]["outcome"] != "unknown" {
		t.Fatalf("failed persistence settled intent: %v", records)
	}
	harness.store.path = storePath

	retried := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", "")
	if retried.Code != http.StatusOK {
		t.Fatalf("sync retry = %d %s", retried.Code, retried.Body.String())
	}
	if again := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", ""); again.Code != http.StatusOK {
		t.Fatalf("sync after successful retry = %d %s", again.Code, again.Body.String())
	}
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 1 || !slices.Equal(after.PublishedReviewIDs, []int64{publishedReviewID}) {
		t.Fatalf("review was not linked exactly once: comments=%#v ids=%v", after.ReviewComments, after.PublishedReviewIDs)
	}
	if outcomes := outcomesOf(auditLines(t, registry.actionAuditPath)); !slices.Equal(outcomes, []any{"unknown", "succeeded"}) {
		t.Fatalf("audit outcomes = %v", outcomes)
	}
}

func TestReviewSyncAdmitsFreshReviewIdentitySnapshotAfterSettlement(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	registry := harness.store.registry
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	const body = "Already published by Zenchron."
	operation := appendReviewIntent(t, registry, harnessActor, run.CommitSHA, "REQUEST_CHANGES", body)
	staleReview := gitHubReview{ID: 700, State: "CHANGES_REQUESTED", CommitID: run.CommitSHA,
		AuthorAssociation: "OWNER", Body: "Stale engineering-identity review"}
	staleReview.User.Login = "maintainer"
	stale := listReviews(t, staleReview)
	fresh := listReviews(t, listedReview(publishedReviewID, harnessActor, "CHANGES_REQUESTED", run.CommitSHA, body, operation))
	harness.reviewSnapshots = []string{stale, fresh}

	response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", "")
	if response.Code != http.StatusOK {
		t.Fatalf("sync-reviews = %d %s", response.Code, response.Body.String())
	}
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 1 || after.ReviewComments[0].Body != body || after.ImportedReviewID != 0 {
		t.Fatalf("stale snapshot was admitted after settlement: comments=%#v imported=%d", after.ReviewComments, after.ImportedReviewID)
	}
}

func TestPublishedReviewPersistenceFailureKeepsIntentRetryable(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	registry := harness.store.registry
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	const body = "Please fix this candidate."
	storePath := harness.store.path
	harness.store.path = t.TempDir()
	response := harnessReview(t, harness, "REQUEST_CHANGES", body, run.CommitSHA)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"feedback_sync_error"`) {
		t.Fatalf("published review with failed run persistence = %d %s", response.Code, response.Body.String())
	}
	if records := auditLines(t, registry.actionAuditPath); len(records) != 1 || records[0]["outcome"] != "unknown" {
		t.Fatalf("failed run persistence wrote a success receipt: %v", records)
	}
	operation := auditLines(t, registry.actionAuditPath)[0]["operation_id"].(string)
	harness.reviews = listReviews(t, listedReview(publishedReviewID, harnessActor, "CHANGES_REQUESTED", run.CommitSHA,
		body, operation))
	harness.store.path = storePath

	retried := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", "")
	if retried.Code != http.StatusOK {
		t.Fatalf("sync retry = %d %s", retried.Code, retried.Body.String())
	}
	if again := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", ""); again.Code != http.StatusOK {
		t.Fatalf("sync after retry = %d %s", again.Code, again.Body.String())
	}
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 1 || !slices.Equal(after.PublishedReviewIDs, []int64{publishedReviewID}) {
		t.Fatalf("published review was not linked exactly once: comments=%#v ids=%v", after.ReviewComments, after.PublishedReviewIDs)
	}
	if outcomes := outcomesOf(auditLines(t, registry.actionAuditPath)); !slices.Equal(outcomes, []any{"unknown", "succeeded"}) {
		t.Fatalf("audit outcomes = %v", outcomes)
	}
}

// After a crash between GitHub's write and the receipt, resubmitting the same decision publishes nothing and records
// the review on the run once.
func TestReviewIntentCrashAfterWriteIsNotRepublished(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	registry := harness.store.registry
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	const request = "Handle the empty body too."
	operation := appendReviewIntent(t, registry, harnessActor, run.CommitSHA, "REQUEST_CHANGES", request)
	harness.reviews = listReviews(t, listedReview(publishedReviewID, harnessActor, "CHANGES_REQUESTED", run.CommitSHA,
		request, operation))
	for range 2 {
		response := harnessReview(t, harness, "REQUEST_CHANGES", request, run.CommitSHA)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"already_published"`) {
			t.Fatalf("resubmission = %d %s", response.Code, response.Body.String())
		}
	}
	after := harness.run(run.ID)
	if harness.reviewPosts != 0 || len(after.ReviewComments) != 1 || after.ReviewComments[0].Body != request ||
		!slices.Equal(after.PublishedReviewIDs, []int64{publishedReviewID}) {
		t.Fatalf("posts=%d comments=%#v published=%v", harness.reviewPosts, after.ReviewComments, after.PublishedReviewIDs)
	}
}

// An intent written before a crash that never reached GitHub is settled as failed once the timeout window has passed,
// and the restarted control plane then publishes the decision exactly once.
func TestReviewIntentCrashBeforeWriteIsPublishedOnceAfterRestart(t *testing.T) {
	provider := newOutboxProvider(t)
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	appendReviewIntent(t, outboxRegistry(t, provider, auditPath), provider.actor, testPullRequestHead, "REQUEST_CHANGES",
		"Please fix the retry.")
	body := reviewPayload("Please fix the retry.", "REQUEST_CHANGES", testPullRequestHead)
	if response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body); response.Code != http.StatusConflict {
		t.Fatalf("resubmission inside the timeout window = %d %s", response.Code, response.Body.String())
	}
	ageGitHubActionAudit(t, auditPath)
	response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"submitted"`) {
		t.Fatalf("resubmission after restart = %d %s", response.Code, response.Body.String())
	}
	records := auditLines(t, auditPath)
	if posts, _ := provider.counts(); posts != 1 ||
		!slices.Equal(outcomesOf(operationRecords(records, records[0])), []any{"unknown", "failed", "unknown", "succeeded"}) {
		t.Fatalf("posts=%d audit=%v", posts, records)
	}
}

// A change request settled after the head moved is never recorded or queued on the new head, and its id is remembered
// so its echo is never imported as human feedback there.
func TestReviewIntentHeadChangeNeverProjectsEarlierReviewOntoNewHead(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	registry := harness.store.registry
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	const earlier, current = "Fix the first head.", "Looks fine now."
	operation := appendReviewIntent(t, registry, harnessActor, run.CommitSHA, "REQUEST_CHANGES", earlier)
	harness.reviews = listReviews(t, listedReview(publishedReviewID, harnessActor, "CHANGES_REQUESTED", run.CommitSHA,
		earlier, operation))
	next := strings.Repeat("c", 40)
	harness.mu.Lock()
	harness.pullHead, harness.reviewPostID = next, publishedReviewID+1
	harness.mu.Unlock()
	// The run's own next pass produced the new head; #1060 admits feedback only on the run's current candidate.
	if _, status, message := harness.store.update(run.ID, func(item *agentRun) (int, string) {
		item.CommitSHA = next
		return 0, ""
	}); status != 0 {
		t.Fatalf("move the run's candidate: %d %s", status, message)
	}
	if response := harnessReview(t, harness, "COMMENT", current, next); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), `"status":"submitted"`) {
		t.Fatalf("review on the new head = %d %s", response.Code, response.Body.String())
	}
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", ""); response.Code != http.StatusOK {
		t.Fatalf("sync-reviews: HTTP %d %s", response.Code, response.Body.String())
	}
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 1 || after.ReviewComments[0].Body != current || after.Status == "queued" ||
		!slices.Equal(after.PublishedReviewIDs, []int64{publishedReviewID, publishedReviewID + 1}) || after.ImportedReviewID != 0 {
		t.Fatalf("run after the head change: status=%s comments=%#v published=%v imported=%d", after.Status,
			after.ReviewComments, after.PublishedReviewIDs, after.ImportedReviewID)
	}
	records := auditLines(t, registry.actionAuditPath)
	if outcomes := outcomesOf(operationRecords(records, records[0])); !slices.Equal(outcomes, []any{"unknown", "succeeded"}) {
		t.Fatalf("audit = %v", records)
	}
}

// A review carrying the intent's marker correlates only when GitHub names the intent's actor and head.
func TestReviewIntentMarkerAloneNeverCorrelates(t *testing.T) {
	provider := newOutboxProvider(t)
	provider.modes = []string{"stall"}
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	body := reviewPayload("Please fix the retry.", "REQUEST_CHANGES", testPullRequestHead)
	if response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body); response.Code != http.StatusBadGateway {
		t.Fatalf("timed-out publication = %d %s", response.Code, response.Body.String())
	}
	operation := auditLines(t, auditPath)[0]["operation_id"].(string)
	provider.mu.Lock()
	provider.listed = append(provider.listed,
		listedReview(41, "mallory", "CHANGES_REQUESTED", testPullRequestHead, "Please fix the retry.", operation),
		listedReview(42, provider.actor, "CHANGES_REQUESTED", strings.Repeat("d", 40), "Please fix the retry.", operation))
	provider.mu.Unlock()
	if response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body); response.Code != http.StatusConflict {
		t.Fatalf("a marker by another login or on another head settled the intent: %d %s", response.Code, response.Body.String())
	}
	ageGitHubActionAudit(t, auditPath)
	if response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), `"status":"submitted"`) {
		t.Fatalf("resubmission = %d %s", response.Code, response.Body.String())
	}
	if posts, _ := provider.counts(); posts != 2 {
		t.Fatalf("GitHub received %d POSTs, want the stalled one and one publication", posts)
	}
}

// Several matching reviews prove the decision was published: it is settled as published once, never left unknown
// and never published again.
func TestReviewIntentSeveralMatchesSettleAsPublished(t *testing.T) {
	provider := newOutboxProvider(t)
	provider.modes = []string{"stall"}
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	body := reviewPayload("Please fix the retry.", "REQUEST_CHANGES", testPullRequestHead)
	if response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body); response.Code != http.StatusBadGateway {
		t.Fatalf("timed-out publication = %d %s", response.Code, response.Body.String())
	}
	operation := auditLines(t, auditPath)[0]["operation_id"].(string)
	provider.mu.Lock()
	for _, id := range []int64{51, 52} {
		provider.listed = append(provider.listed,
			listedReview(id, provider.actor, "CHANGES_REQUESTED", testPullRequestHead, "Please fix the retry.", operation))
	}
	provider.mu.Unlock()
	response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"already_published"`) {
		t.Fatalf("resubmission = %d %s", response.Code, response.Body.String())
	}
	receipt := lastAudit(t, auditPath)
	if posts, _ := provider.counts(); posts != 1 || receipt["outcome"] != gitHubActionSucceeded || receipt["object_id"] != "51" ||
		!strings.Contains(receipt["reason"].(string), "2 times") {
		t.Fatalf("posts=%d receipt=%v", posts, receipt)
	}
}

// settleOnRun points the harness's audit at a fresh file and writes an unknown REQUEST_CHANGES intent for run's head
// that GitHub lists as review publishedReviewID, as a crash after GitHub's write leaves it.
func settleOnRun(t *testing.T, harness *deliveryHarness, run agentRun, request string) {
	t.Helper()
	registry := harness.store.registry
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	operation := appendReviewIntent(t, registry, harnessActor, run.CommitSHA, "REQUEST_CHANGES", request)
	harness.reviews = listReviews(t, listedReview(publishedReviewID, harnessActor, "CHANGES_REQUESTED", run.CommitSHA,
		request, operation))
}

// finishPass returns a requeued run to succeeded on the same head, as a finished remediation pass leaves it.
func finishPass(t *testing.T, harness *deliveryHarness, runID string) {
	t.Helper()
	if _, status, message := harness.store.update(runID, func(item *agentRun) (int, string) {
		item.Status = "succeeded"
		return 0, ""
	}); status != 0 {
		t.Fatalf("finish pass: %d %s", status, message)
	}
}

func syncRunReviews(t *testing.T, harness *deliveryHarness, runID string) {
	t.Helper()
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+runID+"/sync-reviews", ""); response.Code != http.StatusOK {
		t.Fatalf("sync-reviews: HTTP %d %s", response.Code, response.Body.String())
	}
}

// Under a personal-token binding the echo of a review published before a crash passes admission and is imported as
// feedback before its intent is settled. Settling it later must not record it again or queue a second pass.
func TestReviewIntentSettledAfterImportedEchoIsNotRecordedAgain(t *testing.T) {
	t.Setenv("ZENCHRON_GITHUB_WEBHOOK_SECRET", webhookSecret)
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	const request = "Handle the empty body too."
	settleOnRun(t, harness, run, request)
	echo := reviewEvent{id: publishedReviewID, body: request, author: harnessActor, association: "OWNER"}.json(run)
	if response := deliver(harness.server, webhookSecret, "pull_request_review", "echo-1", echo); response.Code != http.StatusOK {
		t.Fatalf("echo: HTTP %d %s", response.Code, response.Body.String())
	}
	if imported := harness.run(run.ID); imported.Status != "queued" || imported.ImportedReviewID != publishedReviewID {
		t.Fatalf("echo was not imported: status=%s imported=%d", imported.Status, imported.ImportedReviewID)
	}
	finishPass(t, harness, run.ID)
	syncRunReviews(t, harness, run.ID)
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 1 || after.Status != "succeeded" {
		t.Fatalf("settled intent recorded the imported echo again: comments=%#v status=%s", after.ReviewComments, after.Status)
	}
	if outcomes := outcomesOf(auditLines(t, harness.store.registry.actionAuditPath)); !slices.Equal(outcomes, []any{"unknown", "succeeded"}) {
		t.Fatalf("audit outcomes = %v", outcomes)
	}
}

// A crash after the review was recorded on the run but before its receipt leaves the intent unknown with its id
// already remembered. Settling it writes the receipt and records nothing twice.
func TestReviewIntentCrashAfterRecordingBeforeReceiptRecordsOnce(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	const request = "Handle the empty body too."
	settleOnRun(t, harness, run, request)
	if _, status, message := harness.store.recordReview(requestAccess{user: "operator"}, run.ID, "", run.CommitSHA, request, true, false,
		[]int64{publishedReviewID}); status != 0 {
		t.Fatalf("record before the crash: %d %s", status, message)
	}
	finishPass(t, harness, run.ID)
	syncRunReviews(t, harness, run.ID)
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 1 || after.Status != "succeeded" {
		t.Fatalf("settled intent recorded twice: comments=%#v status=%s", after.ReviewComments, after.Status)
	}
	if outcomes := outcomesOf(auditLines(t, harness.store.registry.actionAuditPath)); !slices.Equal(outcomes, []any{"unknown", "succeeded"}) {
		t.Fatalf("audit outcomes = %v", outcomes)
	}
}

// sync-reviews settles an intent against the pull request's live head, not the head the run last recorded: a change
// request on H1 settled after H2 was pushed outside Zenchron is remembered, never recorded or queued as feedback.
func TestReviewIntentSyncSettlesAgainstLivePullRequestHead(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	settleOnRun(t, harness, run, "Fix the first head.")
	harness.mu.Lock()
	harness.pullHead = strings.Repeat("c", 40)
	harness.mu.Unlock()
	syncRunReviews(t, harness, run.ID)
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 0 || after.Status == "queued" ||
		!slices.Equal(after.PublishedReviewIDs, []int64{publishedReviewID}) {
		t.Fatalf("change request on the earlier head became feedback: status=%s comments=%#v published=%v",
			after.Status, after.ReviewComments, after.PublishedReviewIDs)
	}
}
