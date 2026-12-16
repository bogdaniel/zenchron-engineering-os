package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const archivedAttributionRunID = "a0000000000000000000000000000001"

// archivedStore holds one archived run record on disk, as after a restart.
func archivedStore(t *testing.T, item *agentRun) *agentRunStore {
	t.Helper()
	store := &agentRunStore{archiveDir: filepath.Join(t.TempDir(), "archive"), items: map[string]agentRun{},
		archived: map[string]archivedRun{archivedAttributionRunID: {GraphID: item.GraphID, CreatedAt: item.CreatedAt}}}
	if err := os.MkdirAll(store.archiveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if item.ID == "" {
		return store // the record is deliberately missing
	}
	if err := writeStateFileWithLimit(filepath.Join(store.archiveDir, item.ID+".json"), *item, maxStoredRunBytes); err != nil {
		t.Fatal(err)
	}
	return store
}

// A run that was archived (and has no WorkGraph) still attributes its pull request: its producer cannot approve it.
func TestArchivedRunStillAttributesItsPullRequest(t *testing.T) {
	item := maximalAgentRun(archivedAttributionRunID)
	item.Repository, item.PullRequestNumber, item.GraphID, item.CreatedBy = "github.com/acme/platform", 23, "", "ada"
	registry := &workerRegistry{runs: archivedStore(t, &item)}
	run, err := registry.reviewedRun("acme", "platform", 23)
	if err != nil || run == nil {
		t.Fatalf("archived reviewed run = %#v, %v", run, err)
	}
	review := &reviewPublication{event: "APPROVE", operator: "ADA", head: "candidate"}
	status, reason := registry.reviewConflict(t.Context(), review, "review-bot", gitHubPullRequest{Number: 23}, run)
	if status != http.StatusConflict || !strings.Contains(reason, "you started or authorized") {
		t.Fatalf("conflict = %d %q", status, reason)
	}
}

// An archived record that cannot be read is an unknown attribution: nothing is submitted, and nothing is read as "no run".
func TestReviewPublicationRefusesUnreadableArchivedAttribution(t *testing.T) {
	missing := agentRun{GraphID: "graph", CreatedAt: time.Now()}
	registry := &workerRegistry{runs: archivedStore(t, &missing), actionAuditPath: filepath.Join(t.TempDir(), gitHubActionAuditFile)}
	client := updateTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"login":"review-bot"}`))
		case "/repos/acme/platform/pulls/23":
			_, _ = w.Write([]byte(`{"number":23,"user":{"login":"author"},"head":{"sha":"` + testPullRequestHead + `"}}`))
		default:
			t.Errorf("unexpected GitHub request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	review := &reviewPublication{owner: "acme", repository: "platform", number: 23, head: testPullRequestHead,
		event: "APPROVE", operator: "ada", binding: gitHubBinding{role: "review", client: client}}
	response := httptest.NewRecorder()
	registry.publishReview(response, httptest.NewRequest(http.MethodPost, "/", nil), review)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "attribution is unavailable") {
		t.Fatalf("publication = %d %s", response.Code, response.Body.String())
	}
}
