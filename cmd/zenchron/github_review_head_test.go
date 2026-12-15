package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

type reviewHeadProvider struct {
	mu      sync.Mutex
	head    string
	author  string
	actor   string
	reject  map[string]bool
	reviews []map[string]string
}

func (provider *reviewHeadProvider) serve(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider.mu.Lock()
		defer provider.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/platform/pulls/23":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 23, "state": "open",
				"user": map[string]string{"login": provider.author}, "head": map[string]string{"sha": provider.head}})
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]string{"login": provider.actor})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/platform/pulls/23/reviews":
			_, _ = w.Write([]byte("[]"))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/platform/pulls/23/reviews":
			var review map[string]string
			if err := json.NewDecoder(r.Body).Decode(&review); err != nil {
				t.Errorf("review payload: %v", err)
			}
			provider.reviews = append(provider.reviews, review)
			if provider.reject[review["event"]] {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func reviewHeadRegistry(t *testing.T, provider *reviewHeadProvider) *workerRegistry {
	t.Helper()
	clearGitHubRoleEnvironment(t)
	t.Setenv("ZENCHRON_GITHUB_TOKEN", "test-token")
	registry := newWorkerRegistry()
	registry.github.apiURL = provider.serve(t).URL
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	registry.projects["worker:project"] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/platform"}
	return registry
}

func submitReviewForHead(t *testing.T, registry *workerRegistry, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/reviews",
		strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:12345"
	request = withRequestAccess(request, requestAccess{user: "operator"})
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", testProjectID)
	request.SetPathValue("number", "23")
	response := httptest.NewRecorder()
	registry.reviewGitHubPullRequest(response, request)
	return response
}

func TestReviewGitHubPullRequestBindsExactHead(t *testing.T) {
	provider := &reviewHeadProvider{head: testPullRequestHead, author: "maya", actor: "operator"}
	registry := reviewHeadRegistry(t, provider)

	response := submitReviewForHead(t, registry,
		`{"body":"Please fix the retry.","event":"REQUEST_CHANGES","head_sha":"`+strings.ToUpper(testPullRequestHead)+`"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("review on the current head returned HTTP %d: %s", response.Code, response.Body.String())
	}
	var result map[string]any
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil || result["published_as"] != "REQUEST_CHANGES" {
		t.Fatalf("review result = %#v, decode error %v", result, err)
	}
	if len(provider.reviews) != 1 || provider.reviews[0]["commit_id"] != testPullRequestHead ||
		provider.reviews[0]["event"] != "REQUEST_CHANGES" || !strings.HasPrefix(provider.reviews[0]["body"], "Please fix the retry.") ||
		!strings.Contains(provider.reviews[0]["body"], "<!-- zenchron-operation: ") {
		t.Fatalf("GitHub review payloads = %#v, want one bound to %s", provider.reviews, testPullRequestHead)
	}

	provider.head = strings.Repeat("b", 40)
	response = submitReviewForHead(t, registry,
		`{"body":"Stale review.","event":"COMMENT","head_sha":"`+testPullRequestHead+`"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "head changed") {
		t.Fatalf("review on a moved head returned HTTP %d: %s", response.Code, response.Body.String())
	}
	if len(provider.reviews) != 1 {
		t.Fatalf("a moved head still posted a review: %#v", provider.reviews)
	}

	for _, body := range []string{`{"body":"Old dashboard.","event":"COMMENT"}`,
		`{"body":"Short head.","event":"COMMENT","head_sha":"0123456"}`} {
		response = submitReviewForHead(t, registry, body)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "head_sha") {
			t.Fatalf("review %s returned HTTP %d: %s", body, response.Code, response.Body.String())
		}
	}
	if len(provider.reviews) != 1 {
		t.Fatalf("an unbound review was posted: %#v", provider.reviews)
	}
}

func TestReviewGitHubPullRequestReportsSelfChangeRequestAsComment(t *testing.T) {
	for _, test := range []struct {
		name       string
		author     string
		wantStatus int
		wantEvents []string
	}{
		{name: "publishing identity authored the pull request", author: "Zenchron-Bot", wantStatus: http.StatusOK,
			wantEvents: []string{"REQUEST_CHANGES", "COMMENT"}},
		{name: "someone else authored the pull request", author: "maya", wantStatus: http.StatusBadGateway,
			wantEvents: []string{"REQUEST_CHANGES"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := &reviewHeadProvider{head: testPullRequestHead, author: test.author, actor: "zenchron-bot",
				reject: map[string]bool{"REQUEST_CHANGES": true}}
			registry := reviewHeadRegistry(t, provider)
			response := submitReviewForHead(t, registry,
				`{"body":"Please fix the retry.","event":"REQUEST_CHANGES","head_sha":"`+testPullRequestHead+`"}`)
			if response.Code != test.wantStatus {
				t.Fatalf("review returned HTTP %d: %s", response.Code, response.Body.String())
			}
			if len(provider.reviews) != len(test.wantEvents) {
				t.Fatalf("GitHub reviews = %#v, want events %v", provider.reviews, test.wantEvents)
			}
			for index, review := range provider.reviews {
				if review["event"] != test.wantEvents[index] || review["commit_id"] != testPullRequestHead {
					t.Fatalf("GitHub review %d = %#v, want %s on %s", index, review, test.wantEvents[index], testPullRequestHead)
				}
			}
			if test.wantStatus != http.StatusOK {
				return
			}
			var result map[string]any
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil || result["published_as"] != "COMMENT" {
				t.Fatalf("self change request result = %#v, decode error %v", result, err)
			}
		})
	}
}

// #1060 F2: the GitHub review is published against the reviewed head, and the run takes it as feedback only while
// that head is still its candidate. A run that moved on, or whose candidate is unknown, keeps its state untouched.
func TestReviewFeedbackAdmitsOnlyTheReviewedHead(t *testing.T) {
	for _, test := range []struct {
		name      string
		candidate string
		wantSync  bool
	}{
		{name: "run candidate is the reviewed head", candidate: testPullRequestHead, wantSync: true},
		{name: "run candidate moved after the review", candidate: strings.Repeat("c", 40)},
		{name: "run candidate is unknown", candidate: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := &reviewHeadProvider{head: testPullRequestHead, author: "maya", actor: "operator"}
			registry := reviewHeadRegistry(t, provider)
			registry.workers[testWorkerID] = workerRecord{ID: testWorkerID, Name: "worker", LastSeen: time.Now(),
				Providers: []workerapi.ProviderStatus{{ID: workerapi.ProviderCodex, Ready: true}}}
			profile := agentProfile{ID: "abcdefabcdefabcdefabcdefabcdefab", Name: "Coder", Provider: workerapi.ProviderCodex,
				Model: "default", Status: "active", SystemPrompt: "Code", Version: 1, UpdatedAt: time.Now(),
				Tools: []string{"code.write"}}
			runID := "fedcbafedcbafedcbafedcbafedcbafe"
			store := newAgentRunStore(registry, newAgentProfileStore())
			store.items[runID] = agentRun{ID: runID, AgentID: profile.ID, AgentName: profile.Name, ProjectID: testProjectID,
				Repository: "github.com/acme/platform", PullRequestNumber: 23, WorkerID: testWorkerID, WorkerName: "worker",
				Branch: workerapi.AgentRunBranch(runID), BaseBranch: "main", Prompt: "Add a feature", Status: "succeeded",
				Attempts: 1, DiffAvailable: true, CommitSHA: test.candidate, CreatedAt: time.Now(), UpdatedAt: time.Now(),
				Profile: &profile}
			registry.runs = store

			response := submitReviewForHead(t, registry,
				`{"body":"Please fix the retry.","event":"REQUEST_CHANGES","head_sha":"`+testPullRequestHead+`"}`)
			if response.Code != http.StatusOK || len(provider.reviews) != 1 {
				t.Fatalf("review returned HTTP %d: %s; GitHub reviews %#v", response.Code, response.Body.String(), provider.reviews)
			}
			var result map[string]any
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			item := store.items[runID]
			if test.wantSync {
				if result["agent_run_queued"] != true || item.Status != "queued" || len(item.ReviewComments) != 1 {
					t.Fatalf("feedback on the reviewed head = %#v, run = %#v", result, item)
				}
				return
			}
			syncError, _ := result["feedback_sync_error"].(string)
			if result["agent_run_linked"] == true || !strings.Contains(syncError, "reviewed head") ||
				item.Status != "succeeded" || len(item.ReviewComments) != 0 {
				t.Fatalf("feedback for another candidate was admitted: result = %#v, run = %#v", result, item)
			}
		})
	}
}
