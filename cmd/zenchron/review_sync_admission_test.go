package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func syncReviewsOf(harness *deliveryHarness, run agentRun) *httptest.ResponseRecorder {
	return harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", "")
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
