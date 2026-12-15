package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// publishedReviewID is the id the fake GitHub gives a review the control plane publishes.
const publishedReviewID = 511

// publishOwnChangeRequest publishes a dashboard change request on run's exact head as a signed-in operator in
// personal-token mode. The worker is offline meanwhile, so the request is stored without queueing and the echo meets a
// reviewable run; it is back online afterwards.
func publishOwnChangeRequest(t *testing.T, harness *deliveryHarness, run agentRun, body string) {
	t.Helper()
	harness.store.registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	harness.store.registry.mu.Lock()
	worker := harness.store.registry.workers[testWorkerID]
	worker.LastSeen = time.Now().Add(-2 * workerOnlineWindow)
	harness.store.registry.workers[testWorkerID] = worker
	harness.store.registry.mu.Unlock()
	payload := `{"body":"` + body + `","event":"REQUEST_CHANGES","head_sha":"` + run.CommitSHA + `"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/reviews",
		strings.NewReader(payload))
	request.RemoteAddr = "127.0.0.1:12345"
	request = withRequestAccess(request, requestAccess{user: "operator"})
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", testProjectID)
	request.SetPathValue("number", "23")
	response := httptest.NewRecorder()
	harness.store.registry.reviewGitHubPullRequest(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"agent_run_linked":true`) {
		t.Fatalf("publish change request: HTTP %d %s", response.Code, response.Body.String())
	}
	harness.heartbeat(testWorkerID, `[{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true}]`)
}

// #1034 S1 (D1): GitHub sends back the change request Zenchron itself published, authored by the control plane's
// credential owner. The echo must be neither a second feedback entry nor a second paid pass, and it must not
// appear under the credential owner's login as if another reviewer wrote it. A genuine maintainer review submitted
// before the echo (lower id) must still be admitted. Owners: #68 (publication identity) and #1017 (B03/B10).
func TestOwnPublishedChangeRequestEchoIsNotSecondFeedback(t *testing.T) {
	t.Setenv("ZENCHRON_GITHUB_WEBHOOK_SECRET", webhookSecret)
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	const request = "Handle the empty body too."
	publishOwnChangeRequest(t, harness, run, request)

	echo := reviewEvent{id: publishedReviewID, body: request, author: "zenchron-bot", association: "OWNER"}.json(run)
	for _, delivery := range []string{"echo-1", "echo-2"} {
		if response := deliver(harness.server, webhookSecret, "pull_request_review", delivery, echo); response.Code != http.StatusOK {
			t.Fatalf("echo %s: HTTP %d %s", delivery, response.Code, response.Body.String())
		}
	}
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 1 || after.Status != "succeeded" || after.Attempts != run.Attempts {
		t.Errorf("own publication echo admitted as feedback: comments=%d status=%s attempts=%d (published with %d)",
			len(after.ReviewComments), after.Status, after.Attempts, run.Attempts)
	}
	for _, comment := range after.ReviewComments {
		if strings.HasPrefix(comment.Body, "zenchron-bot on GitHub:") {
			t.Errorf("own publication is attributed to the credential owner as a separate reviewer: %q", comment.Body)
		}
	}

	const human = "Also cover the nil reader."
	earlier := reviewEvent{id: publishedReviewID - 6, body: human}.json(run)
	if response := deliver(harness.server, webhookSecret, "pull_request_review", "human-1", earlier); response.Code != http.StatusOK {
		t.Fatalf("human review: HTTP %d %s", response.Code, response.Body.String())
	}
	after = harness.run(run.ID)
	last := after.ReviewComments[len(after.ReviewComments)-1]
	if after.Status != "queued" || last.Body != "maintainer on GitHub: "+human {
		t.Errorf("a maintainer review with a lower id than the echo was not admitted: status=%s last=%q", after.Status, last.Body)
	}
}

// #1034 S1 (D1), sync path: sync-reviews lists Zenchron's own published change request among the pull request's
// reviews. It is never imported, and a genuine maintainer review with a lower id still is.
func TestSyncReviewsSkipsOwnPublishedReview(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	const request, human = "Handle the empty body too.", "Also cover the nil reader."
	publishOwnChangeRequest(t, harness, run, request)
	harness.reviews = fmt.Sprintf(`[{"id":%d,"state":"CHANGES_REQUESTED","commit_id":%q,"body":%q,`+
		`"author_association":"MEMBER","user":{"login":"maintainer"}},`+
		`{"id":%d,"state":"CHANGES_REQUESTED","commit_id":%q,"body":%q,"author_association":"OWNER","user":{"login":"zenchron-bot"}}]`,
		publishedReviewID-6, run.CommitSHA, human, publishedReviewID, run.CommitSHA, request)
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", ""); response.Code != http.StatusOK {
		t.Fatalf("sync-reviews: HTTP %d %s", response.Code, response.Body.String())
	}
	after := harness.run(run.ID)
	if len(after.ReviewComments) != 2 || after.Status != "queued" || after.ImportedReviewID != publishedReviewID-6 {
		t.Fatalf("sync admitted the own publication or lost the maintainer review: comments=%d status=%s imported=%d",
			len(after.ReviewComments), after.Status, after.ImportedReviewID)
	}
	if last := after.ReviewComments[1].Body; last != "maintainer on GitHub: "+human {
		t.Fatalf("last feedback = %q, expected the maintainer review", last)
	}
}

// #68 D1: when recording a published change request on the run fails (here: the pull request is being published), the
// id is not remembered either, so a later sync still delivers the operator's feedback to the run.
func TestFailedRecordingOfOwnChangeRequestLeavesSyncAsFeedbackRoute(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	const request = "Handle the empty body too."
	setPublishing := func(publishing bool) {
		if _, status, message := harness.store.update(run.ID, func(item *agentRun) (int, string) {
			item.Publishing = publishing
			return 0, ""
		}); status != 0 {
			t.Fatalf("set publishing: %d %s", status, message)
		}
	}
	setPublishing(true)
	harness.store.registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	payload := `{"body":"` + request + `","event":"REQUEST_CHANGES","head_sha":"` + run.CommitSHA + `"}`
	publish := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/reviews",
		strings.NewReader(payload))
	publish.RemoteAddr = "127.0.0.1:12345"
	publish = withRequestAccess(publish, requestAccess{user: "operator"})
	publish.Header.Set("Content-Type", "application/json")
	publish.SetPathValue("id", testProjectID)
	publish.SetPathValue("number", "23")
	response := httptest.NewRecorder()
	harness.store.registry.reviewGitHubPullRequest(response, publish)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"agent_run_linked":false`) {
		t.Fatalf("publish change request: HTTP %d %s", response.Code, response.Body.String())
	}
	if after := harness.run(run.ID); len(after.PublishedReviewIDs) != 0 {
		t.Fatalf("unrecorded publication remembered as handled: %v", after.PublishedReviewIDs)
	}
	setPublishing(false)
	harness.reviews = fmt.Sprintf(`[{"id":%d,"state":"CHANGES_REQUESTED","commit_id":%q,"body":%q,`+
		`"author_association":"OWNER","user":{"login":"zenchron-bot"}}]`, publishedReviewID, run.CommitSHA, request)
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", ""); response.Code != http.StatusOK {
		t.Fatalf("sync-reviews: HTTP %d %s", response.Code, response.Body.String())
	}
	if after := harness.run(run.ID); len(after.ReviewComments) != 1 || after.ImportedReviewID != publishedReviewID {
		t.Fatalf("operator change request lost: comments=%d imported=%d", len(after.ReviewComments), after.ImportedReviewID)
	}
}
