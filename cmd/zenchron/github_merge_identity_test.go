package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const humanApproval = `[{"id":5,"state":"APPROVED","commit_id":"` + testPullRequestHead +
	`","author_association":"MEMBER","submitted_at":"2026-12-01T12:00:00Z","user":{"login":"reviewer"}}]`

func newIntegrationApp() *identityProvider {
	return &identityProvider{appID: "303", slug: "zenchron-integration", author: "zenchron-engineering[bot]",
		head: testPullRequestHead, approvals: humanApproval}
}

// mergeIdentityRegistry binds engineering to a personal token, and review and integration to Apps when not nil.
func mergeIdentityRegistry(t *testing.T, engineering, review, integration *identityProvider) *workerRegistry {
	t.Helper()
	registry := reviewIdentityRegistry(t, engineering, review)
	if integration != nil {
		registry.githubIntegration = integration.client(t)
	}
	return registry
}

func mergeAs(t *testing.T, registry *workerRegistry, operator string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/merge",
		strings.NewReader(`{"head_sha":"`+testPullRequestHead+`"}`))
	request.RemoteAddr = "127.0.0.1:12345"
	request = withRequestAccess(request, requestAccess{user: operator})
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", testProjectID)
	request.SetPathValue("number", "23")
	response := httptest.NewRecorder()
	registry.mergeGitHubPullRequest(response, request)
	return response
}

// repositoryReads lists the requests an identity made to the repository, reads included.
func (provider *identityProvider) repositoryReads() []string {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	var reads []string
	for _, request := range provider.requests {
		if strings.Contains(request, " /repos/") {
			reads = append(reads, request)
		}
	}
	return reads
}

// With an integration identity configured, the whole merge decision and the merge itself go through it; when it cannot
// be confirmed the merge is refused with 503 and nothing reaches GitHub through another identity.
func TestMergeUsesIntegrationIdentityWithoutFallback(t *testing.T) {
	engineering, integration := newEngineering(), newIntegrationApp()
	engineering.approvals = humanApproval
	registry := mergeIdentityRegistry(t, engineering, newReviewApp(), integration)
	response := mergeAs(t, registry, "maya")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"role":"integration"`) ||
		!strings.Contains(response.Body.String(), `"actor_login":"zenchron-integration[bot]"`) {
		t.Fatalf("merge = %d %s", response.Code, response.Body.String())
	}
	if integration.merges != 1 || engineering.merges != 0 {
		t.Fatalf("merges: integration %d, engineering %d", integration.merges, engineering.merges)
	}
	if reads := engineering.repositoryReads(); len(reads) != 0 {
		t.Fatalf("the engineering identity decided part of the merge: %v", reads)
	}

	broken := newIntegrationApp()
	broken.appStatus = http.StatusUnauthorized
	engineering = newEngineering()
	engineering.approvals = humanApproval
	registry = mergeIdentityRegistry(t, engineering, newReviewApp(), broken)
	response = mergeAs(t, registry, "maya")
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "nothing was merged") {
		t.Fatalf("unavailable integration identity = %d %s", response.Code, response.Body.String())
	}
	if broken.merges+engineering.merges != 0 || len(engineering.writes()) != 0 {
		t.Fatalf("an unavailable integration identity still merged: %v %v", broken.requests, engineering.requests)
	}
	if records, contents := readGitHubActionAudit(t, registry); len(records) != 1 || records[0].Outcome != gitHubActionRefused ||
		records[0].Role != "integration" {
		t.Fatalf("refusal audit = %s", contents)
	}
}

// Without an integration identity, merges keep the visible, audited legacy engineering binding.
func TestMergeLegacyBindingWhenIntegrationUnconfigured(t *testing.T) {
	engineering := newEngineering()
	engineering.approvals = humanApproval
	registry := mergeIdentityRegistry(t, engineering, nil, nil)
	response := mergeAs(t, registry, "maya")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"role":"engineering (legacy)"`) ||
		engineering.merges != 1 {
		t.Fatalf("legacy merge = %d %s (merges %d)", response.Code, response.Body.String(), engineering.merges)
	}
	records, contents := readGitHubActionAudit(t, registry)
	if len(records) != 2 || records[1].Role != legacyEngineeringBinding || records[1].Outcome != gitHubActionSucceeded {
		t.Fatalf("legacy merge audit = %s", contents)
	}
}

// The integration identity never merges a pull request it authored, and is never the review or engineering account.
func TestMergeRefusesIntegrationIdentityConflicts(t *testing.T) {
	selfAuthored := newIntegrationApp()
	selfAuthored.author = "Zenchron-Integration[bot]"
	sameAsReview := newReviewApp()
	sameAsReview.slug = "zenchron-integration"
	sameAsEngineering := newEngineering()
	sameAsEngineering.login = "zenchron-integration[bot]"
	for name, test := range map[string]struct {
		engineering, review, integration *identityProvider
		want                             string
	}{
		"integration authored the pull request": {newEngineering(), newReviewApp(), selfAuthored, "authored this pull request"},
		"integration is the review account":     {newEngineering(), sameAsReview, newIntegrationApp(), "review GitHub identities are the same"},
		"integration is the engineering account": {sameAsEngineering, newReviewApp(), newIntegrationApp(),
			"engineering GitHub identities are the same"},
	} {
		t.Run(name, func(t *testing.T) {
			registry := mergeIdentityRegistry(t, test.engineering, test.review, test.integration)
			response := mergeAs(t, registry, "maya")
			if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), test.want) {
				t.Fatalf("merge = %d %s", response.Code, response.Body.String())
			}
			if test.integration.merges+test.engineering.merges != 0 {
				t.Fatal("a conflicting identity merged")
			}
		})
	}
}

// An approval of an earlier head never authorizes the changed candidate, and an approval by Zenchron's own review App
// never stands in for the human one, whatever association GitHub reports.
func TestStaleApprovalCannotAuthorizeChangedCandidate(t *testing.T) {
	const earlierHead = "1111111111111111111111111111111111111111"
	integration := newIntegrationApp()
	integration.approvals = `[{"id":5,"state":"APPROVED","commit_id":"` + earlierHead +
		`","author_association":"MEMBER","submitted_at":"2026-12-01T12:00:00Z","user":{"login":"reviewer"}},` +
		`{"id":6,"state":"APPROVED","commit_id":"` + testPullRequestHead +
		`","author_association":"MEMBER","submitted_at":"2026-12-01T12:05:00Z","user":{"login":"zenchron-review[bot]"}}]`
	registry := mergeIdentityRegistry(t, newEngineering(), newReviewApp(), integration)
	response := mergeAs(t, registry, "maya")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "trusted human approval") ||
		integration.merges != 0 {
		t.Fatalf("stale approval merge = %d %s (merges %d)", response.Code, response.Body.String(), integration.merges)
	}
}

// Every merge, of a pull request Zenchron published or not, is audited with identity, installation, candidate,
// authority and outcome and never with a credential; the run's merge record names the same identity.
func TestMergeAuditRecordsIdentityInstallationCandidateOutcome(t *testing.T) {
	integration := newIntegrationApp()
	registry := mergeIdentityRegistry(t, newEngineering(), newReviewApp(), integration)
	if response := mergeAs(t, registry, "maya"); response.Code != http.StatusOK {
		t.Fatalf("unpublished pull request merge = %d %s", response.Code, response.Body.String())
	}
	registry.runs = &agentRunStore{items: map[string]agentRun{"run": {ID: "run", Repository: "github.com/acme/platform",
		PullRequestNumber: 23, CommitSHA: testPullRequestHead, Publication: publicationPublished, CreatedAt: time.Now()}}}
	if response := mergeAs(t, registry, "maya"); response.Code != http.StatusOK {
		t.Fatalf("published pull request merge = %d %s", response.Code, response.Body.String())
	}
	integration.approvals = "[]"
	if response := mergeAs(t, registry, "maya"); response.Code != http.StatusConflict {
		t.Fatalf("unapproved merge = %d %s", response.Code, response.Body.String())
	}
	records, contents := readGitHubActionAudit(t, registry)
	if len(records) != 5 || records[0].Outcome != gitHubActionUnknown || records[2].Outcome != gitHubActionUnknown ||
		records[4].Outcome != gitHubActionRefused {
		t.Fatalf("audit = %s", contents)
	}
	for _, got := range []gitHubActionAudit{records[1], records[3]} {
		if got.Actor != "maya" || got.Role != "integration" || got.AppID != "303" ||
			got.ActorLogin != "zenchron-integration[bot]" || got.InstallationID != "9303" ||
			got.Operation != "pull_request_merge" || got.Repository != "acme/platform" || got.Number != 23 ||
			got.CandidateSHA != testPullRequestHead || !strings.Contains(got.Authorization, "review 5 by reviewer") ||
			got.Outcome != gitHubActionSucceeded || got.ObjectID != mergeCommit {
			t.Fatalf("merge audit record = %#v", got)
		}
	}
	for _, secret := range []string{"ghs_", "ghp_", "eyJ", "BEGIN", ".pem", "Bearer", "response-body-marker"} {
		if strings.Contains(contents, secret) {
			t.Fatalf("the audit exposes %q: %s", secret, contents)
		}
	}
	run, _ := registry.runs.get("run")
	audit := run.MergeAudit
	if audit == nil || audit.By != "maya" || audit.Role != "integration" || audit.ActorLogin != "zenchron-integration[bot]" ||
		audit.InstallationID != "9303" || !strings.Contains(audit.Authorization, "review 5") ||
		audit.Outcome != gitHubActionSucceeded || audit.MergeCommit != mergeCommit {
		t.Fatalf("run merge record = %#v", audit)
	}
}
