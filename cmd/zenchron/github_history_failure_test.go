package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitHubReportHistoryMapsProviderFailuresToBadGateway(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "provider failure details", http.StatusBadGateway)
	}))
	defer provider.Close()

	registry := newWorkerRegistry()
	registry.github.apiURL = provider.URL
	registry.projects["worker:project"] = projectRecord{ID: "project", GitRemote: "github.com/acme/platform"}

	for _, testCase := range []struct {
		name     string
		path     string
		expected string
		handler  func(http.ResponseWriter, *http.Request)
	}{
		{
			name:     "pull-request history",
			path:     "/api/v1/projects/project/pull-request-history",
			expected: "GitHub pull-request history is unavailable",
			handler:  registry.listGitHubPullRequestHistory,
		},
		{
			name:     "workflow-run history",
			path:     "/api/v1/projects/project/workflow-run-history",
			expected: "GitHub workflow-run history is unavailable",
			handler:  registry.listGitHubWorkflowRunHistory,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, testCase.path, nil)
			request.SetPathValue("id", "project")
			response := httptest.NewRecorder()
			testCase.handler(response, request)
			if response.Code != http.StatusBadGateway {
				t.Fatalf("history returned HTTP %d: %s", response.Code, response.Body.String())
			}
			if body := strings.TrimSpace(response.Body.String()); body != testCase.expected {
				t.Fatalf("history error body = %q; want generic message %q", body, testCase.expected)
			}
		})
	}
}
