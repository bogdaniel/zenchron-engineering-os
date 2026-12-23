package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

// #942: a conflict resolution decision is bound to the exact GitHub text and local work-item revision shown to the
// caller, so a refresh from another tab or an unseen local edit causes 409 with zero PATCHes.
func TestResolveGitHubConflictRejectsStaleGitHubTextAndLocalRevision(t *testing.T) {
	fake := &fakeIssues{}
	call, _, productID := newIssueSyncServer(t, fake)
	_, item, _ := call(http.MethodPost, "/api/v1/objectives",
		`{"title":"Couriers","kind":"task","description":"Quote rates.","product_id":"`+productID+`"}`, localClient)
	base := "/api/v1/objectives/" + item.ID + "/github-issue"
	code, created, text := call(http.MethodPost, base, `{"project_id":"`+testProjectID+`","create":true}`, localClient)
	if code != http.StatusOK {
		t.Fatalf("create = %d %s", code, text)
	}
	number := created.GitHubIssue.Number

	// Tab A observes edit 1 ("first").
	editIssueOnGitHub(fake, number, "Couriers (first)", "first")
	code, tabA, text := call(http.MethodPost, base+"/refresh", "", localClient)
	if code != http.StatusOK || tabA.GitHubIssue.SyncState != issueTextConflict {
		t.Fatalf("tab A refresh = %d %s", code, text)
	}

	// GitHub is edited again ("unseen customer edit") and Tab B refreshes the shared store state.
	editIssueOnGitHub(fake, number, "Couriers (second)", "unseen customer edit")
	code, tabB, text := call(http.MethodPost, base+"/refresh", "", localClient)
	if code != http.StatusOK || tabB.GitHubIssue.GitHubBody != "unseen customer edit" {
		t.Fatalf("tab B refresh = %d %s", code, text)
	}

	// Tab A submits either choice bound to the version it saw ("first"): both must fail with 409 and zero PATCHes.
	for _, keep := range []string{"zenchron", "github"} {
		body, _ := json.Marshal(map[string]any{
			"keep":                  keep,
			"expected_revision":     tabA.Revision,
			"expected_github_title": tabA.GitHubIssue.GitHubTitle,
			"expected_github_body":  tabA.GitHubIssue.GitHubBody,
		})
		code, _, resp := call(http.MethodPost, base+"/resolve", string(body), localClient)
		if code != http.StatusConflict || fake.patches != 0 {
			t.Fatalf("stale tab A resolve (%s) = %d %q, patches=%d; want 409 and 0 patches", keep, code, resp, fake.patches)
		}
	}

	// Now Tab B reviews the latest GitHub text, but before deciding, someone edits the local task (bumping Revision).
	updateBody, _ := json.Marshal(map[string]any{
		"title":             "Couriers",
		"description":       "Updated local rates.",
		"status":            "on_track",
		"progress":          0,
		"expected_revision": tabB.Revision,
	})
	code, editedLocal, resp := call(http.MethodPatch, "/api/v1/objectives/"+item.ID, string(updateBody), localClient)
	if code != http.StatusOK || editedLocal.Revision <= tabB.Revision {
		t.Fatalf("local edit = %d %q (rev %d)", code, resp, editedLocal.Revision)
	}

	for _, keep := range []string{"zenchron", "github"} {
		body, _ := json.Marshal(map[string]any{
			"keep":                  keep,
			"expected_revision":     tabB.Revision,
			"expected_github_title": tabB.GitHubIssue.GitHubTitle,
			"expected_github_body":  tabB.GitHubIssue.GitHubBody,
		})
		code, _, resp := call(http.MethodPost, base+"/resolve", string(body), localClient)
		if code != http.StatusConflict || fake.patches != 0 {
			t.Fatalf("stale local revision resolve (%s) = %d %q, patches=%d; want 409 and 0 patches", keep, code, resp, fake.patches)
		}
	}

	// Once the caller has both the current local revision and the current GitHub text, resolution succeeds.
	body, _ := json.Marshal(map[string]any{
		"keep":                  "zenchron",
		"expected_revision":     editedLocal.Revision,
		"expected_github_title": tabB.GitHubIssue.GitHubTitle,
		"expected_github_body":  tabB.GitHubIssue.GitHubBody,
	})
	code, resolved, resp := call(http.MethodPost, base+"/resolve", string(body), localClient)
	if code != http.StatusOK || resolved.GitHubIssue.SyncState != issueTextInSync || fake.patches != 1 {
		t.Fatalf("current resolve = %d %q, patches=%d; want 200 in_sync and 1 patch", code, resp, fake.patches)
	}
}
