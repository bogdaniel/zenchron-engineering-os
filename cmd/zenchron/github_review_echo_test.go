package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// publishedReviewID is the id the fake GitHub gives a review the control plane publishes.
const publishedReviewID = 511

// #1034 S1 (D1): GitHub sends back the change request Zenchron itself published, authored by the control plane's
// credential owner. The echo must be neither a second feedback entry nor a second paid pass, and it must not
// appear under the credential owner's login as if another reviewer wrote it. A genuine maintainer review submitted
// before the echo (lower id) must still be admitted. On main that last check fails only as a knock-on effect: the
// echo has already queued the run, and a queued run admits no review whatever its id. It shows whether the
// ImportedReviewID high-water mark drops the lower id only once the echo is fixed. Owners: #68 (publication
// identity) and #1017 (B03/B10).
func TestOwnPublishedChangeRequestEchoIsNotSecondFeedback(t *testing.T) {
	t.Setenv("ZENCHRON_GITHUB_WEBHOOK_SECRET", webhookSecret)
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	// Offline worker: the dashboard change request is stored without queueing, so the echo meets a reviewable run.
	harness.store.registry.mu.Lock()
	worker := harness.store.registry.workers[testWorkerID]
	worker.LastSeen = time.Now().Add(-2 * workerOnlineWindow)
	harness.store.registry.workers[testWorkerID] = worker
	harness.store.registry.mu.Unlock()
	const request = "Handle the empty body too."
	response := harness.call(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/reviews",
		`{"body":"`+request+`","event":"REQUEST_CHANGES"}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"agent_run_linked":true`) {
		t.Fatalf("publish change request: HTTP %d %s", response.Code, response.Body.String())
	}
	harness.heartbeat(testWorkerID, `[{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true}]`)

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
