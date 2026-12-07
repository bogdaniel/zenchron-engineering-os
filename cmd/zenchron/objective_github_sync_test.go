package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type issueSyncCall func(method, path, body, remote string) (int, objective, string)

// newIssueSyncServer serves the objectives API against fake for one product whose repository is acme/shop.
func newIssueSyncServer(t *testing.T, fake *fakeIssues) (issueSyncCall, *objectiveStore, string) {
	t.Helper()
	github := httptest.NewServer(fake)
	t.Cleanup(github.Close)
	registry := newWorkerRegistry()
	registry.github.apiURL, registry.github.token = github.URL, "control-plane-token"
	registry.projects["worker:"+testProjectID] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/shop",
		WorkerID: testWorkerID, LastSeen: time.Now().UTC()}
	products := newProductStore()
	productID := strings.Repeat("a", 32)
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	agents := newAgentProfileStore()
	runs, err := openAgentRunStore(filepath.Join(t.TempDir(), "runs.json"), registry, agents)
	if err != nil {
		t.Fatal(err)
	}
	server := newMuxWithStores(newObjectiveStore(products), newWorkflowStore(), agents, products, registry, runs)
	call := func(method, path, body, remote string) (int, objective, string) {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = remote
		server.ServeHTTP(response, request)
		var item objective
		_ = json.Unmarshal(response.Body.Bytes(), &item)
		return response.Code, item, response.Body.String()
	}
	return call, runs.graphs.objectives, productID
}

const localClient = "127.0.0.1:1234"

func editIssueOnGitHub(fake *fakeIssues, number int, title, body string) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for index := range fake.issues {
		if fake.issues[index].Number == number {
			fake.issues[index].Title, fake.issues[index].Body = title, body
		}
	}
}

func TestWorkItemGitHubIssueEditConflicts(t *testing.T) {
	fake := &fakeIssues{}
	call, _, productID := newIssueSyncServer(t, fake)
	_, item, _ := call(http.MethodPost, "/api/v1/objectives",
		`{"title":"Couriers","kind":"task","description":"Quote rates.","product_id":"`+productID+`"}`, localClient)
	base := "/api/v1/objectives/" + item.ID + "/github-issue"
	code, created, text := call(http.MethodPost, base, `{"project_id":"`+testProjectID+`","create":true}`, localClient)
	if code != http.StatusOK || created.GitHubIssue.SyncState != issueTextInSync || created.GitHubIssue.LastWrittenHash == "" {
		t.Fatalf("create = %d %s, want an in-sync link with a text hash", code, text)
	}
	number := created.GitHubIssue.Number
	if _, refreshed, _ := call(http.MethodPost, base+"/refresh", "", localClient); refreshed.GitHubIssue.SyncState != issueTextInSync {
		t.Fatalf("unchanged issue refresh = %#v, want in_sync", refreshed.GitHubIssue)
	}

	// Someone edits the issue on GitHub: refresh reports the conflict and never writes over the edit.
	editIssueOnGitHub(fake, number, "Couriers (edited)", "Rates by zone.")
	code, conflicted, _ := call(http.MethodPost, base+"/refresh", "", localClient)
	link := conflicted.GitHubIssue
	if code != http.StatusOK || link.SyncState != issueTextConflict || link.ConflictAt.IsZero() ||
		link.GitHubTitle != "Couriers (edited)" || link.GitHubBody != "Rates by zone." || fake.patches != 0 {
		t.Fatalf("refresh after a GitHub edit = %d %#v, patches %d", code, link, fake.patches)
	}
	if _, again, _ := call(http.MethodPost, base+"/refresh", "", localClient); !again.GitHubIssue.ConflictAt.Equal(link.ConflictAt) {
		t.Fatalf("a second refresh moved the conflict time: %v, want %v", again.GitHubIssue.ConflictAt, link.ConflictAt)
	}

	// Only a person resolves: delegates and non-local unauthenticated callers are refused.
	for _, refused := range []struct{ body, remote string }{
		{`{"keep":"zenchron","as_delegate":"release-bot"}`, localClient},
		{`{"keep":"zenchron"}`, "203.0.113.9:1234"},
	} {
		if code, _, _ := call(http.MethodPost, base+"/resolve", refused.body, refused.remote); code != http.StatusForbidden {
			t.Fatalf("resolve %s from %s = %d, want 403", refused.body, refused.remote, code)
		}
	}
	if code, _, _ := call(http.MethodPost, base+"/resolve", `{"keep":"both"}`, localClient); code != http.StatusBadRequest {
		t.Fatalf("resolve with an unknown choice = %d, want 400", code)
	}

	// GitHub changes again after the conflict was shown: neither choice acts on text the person did not see; the new
	// text is recorded and shown instead.
	for index, keep := range []string{"zenchron", "github"} {
		editIssueOnGitHub(fake, number, "Couriers (edited twice)", fmt.Sprintf("Rates by zone and weight, take %d.", index))
		if code, _, _ := call(http.MethodPost, base+"/resolve", `{"keep":"`+keep+`"}`, localClient); code != http.StatusConflict || fake.patches != 0 {
			t.Fatalf("resolve %s after an unseen GitHub edit = %d, patches %d; want 409 and no write", keep, code, fake.patches)
		}
	}
	if _, shown, _ := call(http.MethodPost, base+"/refresh", "", localClient); shown.GitHubIssue.GitHubTitle != "Couriers (edited twice)" {
		t.Fatalf("the newer GitHub text is not shown: %#v", shown.GitHubIssue)
	}

	// Keep GitHub's text: it becomes the baseline and nothing is written.
	code, kept, _ := call(http.MethodPost, base+"/resolve", `{"keep":"github"}`, localClient)
	if code != http.StatusOK || kept.GitHubIssue.SyncState != issueTextInSync || kept.GitHubIssue.Title != "Couriers (edited twice)" ||
		!kept.GitHubIssue.ConflictAt.IsZero() || fake.patches != 0 {
		t.Fatalf("keep github = %d %#v, patches %d", code, kept.GitHubIssue, fake.patches)
	}
	if _, refreshed, _ := call(http.MethodPost, base+"/refresh", "", localClient); refreshed.GitHubIssue.SyncState != issueTextInSync {
		t.Fatalf("refresh after adopting GitHub's text = %#v, want in_sync", refreshed.GitHubIssue)
	}
	if code, _, _ := call(http.MethodPost, base+"/resolve", `{"keep":"github"}`, localClient); code != http.StatusConflict {
		t.Fatalf("resolve without a conflict = %d, want 409", code)
	}

	// Keep Zenchron's text: the work item's title and description are written back.
	editIssueOnGitHub(fake, number, "Couriers (again)", "Something else.")
	call(http.MethodPost, base+"/refresh", "", localClient)
	code, restored, _ := call(http.MethodPost, base+"/resolve", `{"keep":"zenchron"}`, localClient)
	fake.mu.Lock()
	onGitHub := fake.issues[len(fake.issues)-1]
	fake.mu.Unlock()
	if code != http.StatusOK || restored.GitHubIssue.SyncState != issueTextInSync || fake.patches != 1 ||
		onGitHub.Title != "Couriers" || !strings.Contains(onGitHub.Body, "Quote rates.") || !strings.Contains(onGitHub.Body, workItemMarker(item.ID)) {
		t.Fatalf("keep zenchron = %d %#v, GitHub now %#v, patches %d", code, restored.GitHubIssue, onGitHub, fake.patches)
	}
	if _, refreshed, _ := call(http.MethodPost, base+"/refresh", "", localClient); refreshed.GitHubIssue.SyncState != issueTextInSync {
		t.Fatalf("refresh after re-applying Zenchron's text = %#v, want in_sync", refreshed.GitHubIssue)
	}
}

func TestWorkItemGitHubIssueLegacyLinkWithoutHash(t *testing.T) {
	legacy := &gitHubIssueLink{Repository: "acme/shop", Number: 7, CreatedByZenchron: true}
	if migrated := migrateLegacyObjective(objective{GitHubIssue: legacy}); migrated.GitHubIssue.SyncState != issueTextUnknown || legacy.SyncState != "" {
		t.Fatalf("migrated legacy link = %#v (original %#v), want unknown without mutating the original", migrated.GitHubIssue, legacy)
	}
	if linked := migrateLegacyObjective(objective{GitHubIssue: &gitHubIssueLink{Number: 8}}); linked.GitHubIssue.SyncState != "" {
		t.Fatalf("a linked (not created) issue has no text baseline, got %#v", linked.GitHubIssue)
	}

	fake := &fakeIssues{issues: []gitHubIssue{{Number: 7, Title: "Payments", Body: "Edited by someone", State: "open",
		HTMLURL: "https://github.com/acme/shop/issues/7"}}}
	call, objectives, productID := newIssueSyncServer(t, fake)
	_, item, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Payments","kind":"task","product_id":"`+productID+`"}`, localClient)
	objectives.mu.Lock()
	stored := objectives.items[item.ID]
	stored.GitHubIssue = &gitHubIssueLink{Repository: "acme/shop", Number: 7, CreatedByZenchron: true, State: "open"}
	objectives.items[item.ID] = stored
	objectives.mu.Unlock()
	base := "/api/v1/objectives/" + item.ID + "/github-issue"
	if _, refreshed, _ := call(http.MethodPost, base+"/refresh", "", localClient); refreshed.GitHubIssue.SyncState != issueTextUnknown {
		t.Fatalf("legacy refresh = %#v, want unknown rather than a conflict", refreshed.GitHubIssue)
	}
	// Nobody has seen GitHub's text for a legacy link, so it may be adopted but not overwritten.
	if code, _, _ := call(http.MethodPost, base+"/resolve", `{"keep":"zenchron"}`, localClient); code != http.StatusConflict || fake.patches != 0 {
		t.Fatalf("overwriting an unseen legacy issue = %d, patches %d; want 409 and no write", code, fake.patches)
	}
	code, adopted, _ := call(http.MethodPost, base+"/resolve", `{"keep":"github"}`, localClient)
	if code != http.StatusOK || adopted.GitHubIssue.SyncState != issueTextInSync || adopted.GitHubIssue.LastWrittenHash == "" || fake.patches != 0 {
		t.Fatalf("adopting a baseline for a legacy link = %d %#v", code, adopted.GitHubIssue)
	}
}
