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

// withReviewApp gives the delivery harness a configured review App whose actor is zenchron-review[bot].
func withReviewApp(t *testing.T, harness *deliveryHarness, head string) *identityProvider {
	t.Helper()
	review := newReviewApp()
	review.head = head
	harness.store.registry.githubReview = review.client(t)
	harness.store.registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	return review
}

func botReviewComment(run agentRun, login, association string) string {
	return fmt.Sprintf(`{"action":"created","repository":{"full_name":"acme/platform"},`+
		`"pull_request":{"number":23,"state":"open","head":{"ref":%q,"sha":%q}},`+
		`"comment":{"id":930,"pull_request_review_id":801,"commit_id":%q,"path":"pkg/export.go",`+
		`"line":3,"body":"Rename this.","author_association":%q,"updated_at":"2026-12-10T10:00:00Z","user":{"login":%q}}}`,
		run.Branch, run.CommitSHA, run.CommitSHA, association, login)
}

// #68: a review or inline comment by one of Zenchron's own GitHub identities is never admitted as feedback, even when
// GitHub reports a trusted association, whether it arrives by webhook or by review sync.
func TestRuntimeActorReviewsAreNeverAdmittedAsFeedback(t *testing.T) {
	t.Setenv("ZENCHRON_GITHUB_WEBHOOK_SECRET", webhookSecret)
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	withReviewApp(t, harness, run.CommitSHA)
	review := reviewEvent{id: 801, author: "Zenchron-Review[bot]", association: "COLLABORATOR"}.json(run)
	if response := deliver(harness.server, webhookSecret, "pull_request_review", "bot-review", review); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), runtimeActorIgnored) {
		t.Fatalf("bot change request: HTTP %d %s", response.Code, response.Body.String())
	}
	comment := botReviewComment(run, "zenchron-review[bot]", "COLLABORATOR")
	if response := deliver(harness.server, webhookSecret, "pull_request_review_comment", "bot-comment", comment); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), runtimeActorIgnored) {
		t.Fatalf("bot inline comment: HTTP %d %s", response.Code, response.Body.String())
	}
	harness.reviews = fmt.Sprintf(`[{"id":802,"state":"CHANGES_REQUESTED","commit_id":%q,"body":"Rewrite it.",`+
		`"author_association":"COLLABORATOR","user":{"login":"zenchron-review[bot]"}}]`, run.CommitSHA)
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/sync-reviews", ""); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), `"imported":0`) {
		t.Fatalf("bot review sync: HTTP %d %s", response.Code, response.Body.String())
	}
	if after := harness.run(run.ID); after.Status != "succeeded" || len(after.ReviewComments) != 0 ||
		len(after.GitHubReviews) != 0 || len(after.PendingReviewComments) != 0 || after.ImportedReviewID != 0 {
		t.Fatalf("a runtime identity's feedback changed the run: %#v", after)
	}
	// When a configured App cannot be read, every App bot is treated as Zenchron's own; people are unaffected.
	unknown := runtimeActors{incomplete: true}
	if !unknown.includes("another-app[bot]") || unknown.includes("maintainer") {
		t.Fatal("an unreadable runtime identity did not fail closed for bot accounts only")
	}
}

// #198: an approval by Zenchron's own GitHub identity never satisfies the human approval gate or clears a pending human
// re-review, while its change request still blocks the merge.
func TestAppApprovalDoesNotSatisfyHumanApproval(t *testing.T) {
	head := strings.Repeat("c", 40)
	actors := runtimeActors{logins: []string{"zenchron-review[bot]"}}
	decision := func(id int64, state, login string) gitHubReview {
		review := gitHubReview{ID: id, State: state, CommitID: head, AuthorAssociation: "COLLABORATOR",
			SubmittedAt: time.Date(2026, 12, 15, 10, int(id), 0, 0, time.UTC)}
		review.User.Login = login
		return review
	}
	botApproval := []gitHubReview{decision(2, "APPROVED", "zenchron-review[bot]")}
	if _, approved := currentHumanApproval(botApproval, head, actors); approved {
		t.Fatal("the review App's approval counted as a human approval")
	}
	if _, approved := currentHumanApproval([]gitHubReview{decision(3, "APPROVED", "maintainer")}, head, actors); !approved {
		t.Fatal("a maintainer's approval of the exact head did not count")
	}
	if blocker := outstandingChangeRequest([]gitHubReview{decision(4, "CHANGES_REQUESTED", "zenchron-review[bot]")}); blocker == "" {
		t.Fatal("the review App's change request no longer blocks the merge")
	}
	imported := gitHubReview{ID: 1, State: "CHANGES_REQUESTED", CommitID: testCommit, AuthorAssociation: "MEMBER",
		SubmittedAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	imported.User.Login = "maintainer"
	item := agentRun{Status: "succeeded", CommitSHA: head, ImportedReviewID: 1}
	for name, reviews := range map[string][]gitHubReview{
		"bot approval":       {imported, decision(5, "APPROVED", "zenchron-review[bot]")},
		"bot change request": {imported, decision(6, "CHANGES_REQUESTED", "zenchron-review[bot]")},
	} {
		if stage := humanReviewStage(item, head, reviews, actors); stage != "awaiting_human_rereview" {
			t.Fatalf("%s changed the human review stage to %q", name, stage)
		}
	}
}

// #232: approval text published through the review App is recorded on the run without queuing remediation, and the
// App's approval delivered back by webhook starts nothing.
func TestReviewAppApproveTextCreatesNoRemediation(t *testing.T) {
	t.Setenv("ZENCHRON_GITHUB_WEBHOOK_SECRET", webhookSecret)
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.publishedRun()
	review := withReviewApp(t, harness, run.CommitSHA)
	body := `{"body":"Approved. Please also rename the retry helper.","event":"APPROVE","head_sha":"` + run.CommitSHA + `"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+run.ProjectID+"/pull-requests/23/reviews",
		strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:12345"
	request = withRequestAccess(request, requestAccess{user: "second-maintainer"})
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", run.ProjectID)
	request.SetPathValue("number", "23")
	response := httptest.NewRecorder()
	harness.store.registry.reviewGitHubPullRequest(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"agent_run_queued":false`) ||
		len(review.reviews) != 1 || review.reviews[0]["event"] != "APPROVE" {
		t.Fatalf("review App approval: HTTP %d %s, reviews %#v", response.Code, response.Body.String(), review.reviews)
	}
	delivered := reviewEvent{id: 7001, state: "approved", author: "zenchron-review[bot]", association: "NONE",
		body: "Approved. Please also rename the retry helper."}.json(run)
	if response := deliver(harness.server, webhookSecret, "pull_request_review", "app-approval", delivered); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), runtimeActorIgnored) {
		t.Fatalf("delivered App approval: HTTP %d %s", response.Code, response.Body.String())
	}
	after := harness.run(run.ID)
	if after.Status != "succeeded" || after.Attempts != run.Attempts || len(after.GitHubReviews) != 0 ||
		len(after.ReviewComments) != 1 || after.ReviewComments[0].RequestChanges {
		t.Fatalf("approval text started remediation: %#v", after)
	}
}
