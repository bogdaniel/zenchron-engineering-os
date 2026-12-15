package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func syncReviewsOf(harness *deliveryHarness, run agentRun) *httptest.ResponseRecorder {
	return harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", "")
}

// #1034 H2 (D2): sync-reviews must admit only a change request for a commit the run published, as the webhook path
// does. A trusted review naming a foreign, malformed or missing commit must not become feedback or queue paid work.
func TestSyncReviewsRefusesAChangeRequestForACommitTheRunNeverPublished(t *testing.T) {
	for name, commit := range map[string]string{
		"foreign commit": `"` + strings.Repeat("e", 40) + `"`,
		"invalid commit": `"not-a-commit"`,
		"missing commit": "null",
	} {
		t.Run(name, func(t *testing.T) {
			harness := newDeliveryHarness(t, workerapi.ProviderCodex)
			run := harness.publishedRun()
			harness.reviews = fmt.Sprintf(`[{"id":510,"state":"CHANGES_REQUESTED","commit_id":%s,"body":"Old head finding.",`+
				`"author_association":"MEMBER","user":{"login":"maintainer"}}]`, commit)
			response := syncReviewsOf(harness, run)
			after := harness.run(run.ID)
			if after.ImportedReviewID != 0 || len(after.ReviewComments) != 0 || after.Status != "succeeded" {
				t.Errorf("review of a commit the run never published was admitted: HTTP %d; status=%s imported=%d comments=%d",
					response.Code, after.Status, after.ImportedReviewID, len(after.ReviewComments))
			}
		})
	}
	t.Run("published commit is still admitted", func(t *testing.T) {
		harness := newDeliveryHarness(t, workerapi.ProviderCodex)
		run := harness.publishedRun()
		harness.reviews = fmt.Sprintf(`[{"id":510,"state":"CHANGES_REQUESTED","commit_id":%q,"body":"Current head finding.",`+
			`"author_association":"MEMBER","user":{"login":"maintainer"}}]`, run.CommitSHA)
		response := syncReviewsOf(harness, run)
		if after := harness.run(run.ID); response.Code != http.StatusOK || after.ImportedReviewID != 510 || after.Status != "queued" {
			t.Errorf("review of the published commit: HTTP %d %s; status=%s", response.Code, response.Body.String(), after.Status)
		}
	})
	// #1090: sync uses the webhook's rule, the run's current commit only. Once a follow-up produced a newer candidate, a
	// newer change request (a higher id, so deduplication alone would not drop it) on the earlier head is refused.
	t.Run("earlier commit is refused as the webhook defers it", func(t *testing.T) {
		harness := newDeliveryHarness(t, workerapi.ProviderCodex)
		run := harness.publishedRun()
		harness.reviews = fmt.Sprintf(`[{"id":510,"state":"CHANGES_REQUESTED","commit_id":%q,"body":"First finding.",`+
			`"author_association":"MEMBER","user":{"login":"maintainer"}}]`, testCommit)
		if response := syncReviewsOf(harness, run); response.Code != http.StatusOK || harness.run(run.ID).Status != "queued" {
			t.Fatalf("first sync: HTTP %d %s", response.Code, response.Body.String())
		}
		harness.claim()
		secondCommit := strings.Repeat("c", 40)
		second := strings.Replace(strings.Replace(pushedResult, testCommit, secondCommit, 1), `"attempts":1`, `"attempts":3`, 1)
		second = strings.Replace(second, `"branch_pushed":true`, `"branch_pushed":false`, 1)
		if finished, status := harness.finish(run.ID, second); status != http.StatusOK || finished.CommitSHA != secondCommit {
			t.Fatalf("second attempt: HTTP %d %#v", status, finished)
		}
		harness.reviews = fmt.Sprintf(`[{"id":511,"state":"CHANGES_REQUESTED","commit_id":%q,"body":"Earlier head finding.",`+
			`"author_association":"MEMBER","user":{"login":"maintainer"}}]`, testCommit)
		response := syncReviewsOf(harness, run)
		if after := harness.run(run.ID); after.ImportedReviewID != 510 || len(after.ReviewComments) != 1 || after.Status == "queued" {
			t.Errorf("review of an earlier commit was admitted: HTTP %d; status=%s imported=%d comments=%d",
				response.Code, after.Status, after.ImportedReviewID, len(after.ReviewComments))
		}
	})
}

// #1034 C1 and V1: a revoked GitHub credential (401) or a review list larger than the response cap fails the sync
// closed with 502 and leaves the run untouched.
func TestSyncReviewsFailsClosedOnRevokedOrOversizedGitHubResponse(t *testing.T) {
	for name, breakGitHub := range map[string]func(*deliveryHarness){
		"revoked credential": func(harness *deliveryHarness) {
			revoked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			}))
			harness.t.Cleanup(revoked.Close)
			harness.store.registry.github.apiURL = revoked.URL
		},
		"oversized review list": func(harness *deliveryHarness) {
			harness.reviews = "[" + strings.Repeat(" ", maxGitHubResponseSize+1) + "]"
		},
	} {
		t.Run(name, func(t *testing.T) {
			harness := newDeliveryHarness(t, workerapi.ProviderCodex)
			run := harness.publishedRun()
			breakGitHub(harness)
			response := syncReviewsOf(harness, run)
			after := harness.run(run.ID)
			if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "GitHub reviews are unavailable") ||
				len(after.ReviewComments) != 0 || after.Status != "succeeded" || after.ImportedReviewID != 0 {
				t.Errorf("HTTP %d %s; status=%s comments=%d", response.Code, response.Body.String(), after.Status, len(after.ReviewComments))
			}
		})
	}
}
