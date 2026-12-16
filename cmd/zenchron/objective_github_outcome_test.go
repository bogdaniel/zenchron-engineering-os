package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An issue creation whose outcome is unknown is never repeated automatically, never moves to another repository, and
// is repeated only when a person confirms that no issue was created.
func TestUnknownIssueCreationIsNotRepeatedWithoutConfirmation(t *testing.T) {
	fake := &fakeIssues{}
	github := httptest.NewServer(fake)
	t.Cleanup(github.Close)
	registry := newWorkerRegistry()
	registry.github.apiURL, registry.github.token = github.URL, "control-plane-token"
	otherProjectID := strings.Repeat("9", 32)
	registry.projects["worker:"+testProjectID] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/shop",
		WorkerID: testWorkerID, LastSeen: time.Now().UTC()}
	registry.projects["worker:"+otherProjectID] = projectRecord{ID: otherProjectID, GitRemote: "github.com/acme/other",
		WorkerID: testWorkerID, LastSeen: time.Now().UTC()}
	products := newProductStore()
	productID := strings.Repeat("a", 32)
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID, otherProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	agents := newAgentProfileStore()
	runs, err := openAgentRunStore(filepath.Join(t.TempDir(), "runs.json"), registry, agents)
	if err != nil {
		t.Fatal(err)
	}
	server := newMuxWithStores(newObjectiveStore(products), newWorkflowStore(), agents, products, registry, runs)
	remote := false
	call := func(method, path, body string) (int, objective, string) {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:1234"
		if remote {
			request.RemoteAddr = "203.0.113.7:1234"
		}
		server.ServeHTTP(response, request)
		var item objective
		_ = json.Unmarshal(response.Body.Bytes(), &item)
		return response.Code, item, response.Body.String()
	}
	_, reports, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Reports","kind":"task","product_id":"`+productID+`"}`)
	path := "/api/v1/objectives/" + reports.ID + "/github-issue"
	create := `{"project_id":"` + testProjectID + `","create":true}`

	// GitHub created the issue, the answer was lost, and the issue list does not show it yet.
	fake.mu.Lock()
	fake.loseAnswer, fake.hideCreated = true, true
	fake.mu.Unlock()
	if code, _, _ := call(http.MethodPost, path, create); code != http.StatusBadGateway {
		t.Fatalf("lost answer = %d, want 502", code)
	}
	if code, _, text := call(http.MethodPost, path, create); code != http.StatusConflict || fake.creates != 1 {
		t.Fatalf("retry after an unknown outcome = %d %s, creates %d; it must not create again", code, text, fake.creates)
	}
	if code, _, _ := call(http.MethodPost, path, `{"project_id":"`+otherProjectID+`","create":true}`); code != http.StatusConflict || fake.creates != 1 {
		t.Fatalf("retry against another repository = %d, creates %d, want 409 and no creation", code, fake.creates)
	}
	pending, _ := runs.graphs.objectives.get(reports.ID)
	if pending.GitHubIssue == nil || !pending.GitHubIssue.Pending || !pending.GitHubIssue.Sent || pending.GitHubIssue.Repository != "acme/shop" ||
		pending.GitHubIssue.RequestedRevision != reports.Revision {
		t.Fatalf("pending creation = %#v", pending.GitHubIssue)
	}

	// Only a local or signed-in person may confirm; an unauthenticated remote client is refused before anything runs.
	remote = true
	if code, _, _ := call(http.MethodPost, path, `{"project_id":"`+testProjectID+`","create":true,"confirm_not_created":true}`); code != http.StatusForbidden || fake.creates != 1 {
		t.Fatalf("remote unauthenticated confirmation = %d, creates %d, want 403", code, fake.creates)
	}
	remote = false
	// The person checked GitHub and confirms nothing was created: only then is the creation sent again.
	fake.mu.Lock()
	fake.hideCreated = false
	fake.mu.Unlock()
	code, linked, text := call(http.MethodPost, path, `{"project_id":"`+testProjectID+`","create":true,"confirm_not_created":true}`)
	if code != http.StatusOK || fake.creates != 2 || linked.GitHubIssue.Pending || linked.GitHubIssue.PublishedRevision != reports.Revision ||
		linked.GitHubIssue.ConfirmedNotCreatedBy == "" {
		t.Fatalf("confirmed retry = %d %s, creates %d", code, text, fake.creates)
	}
}

// #944: when a lost create answer is reconciled, the issue is compared with the text Zenchron sent, so an edit made on
// GitHub before the retry is a conflict instead of the adopted baseline; an unchanged issue reconciles in sync.
func TestReconciledCreationComparesWithTheSentText(t *testing.T) {
	fake := &fakeIssues{}
	github := httptest.NewServer(fake)
	t.Cleanup(github.Close)
	registry := newWorkerRegistry()
	registry.github.apiURL, registry.github.token = github.URL, "control-plane-token"
	otherProjectID := strings.Repeat("9", 32)
	registry.projects["worker:"+testProjectID] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/shop",
		WorkerID: testWorkerID, LastSeen: time.Now().UTC()}
	registry.projects["worker:"+otherProjectID] = projectRecord{ID: otherProjectID, GitRemote: "github.com/acme/other",
		WorkerID: testWorkerID, LastSeen: time.Now().UTC()}
	products := newProductStore()
	productID := strings.Repeat("a", 32)
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID, otherProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	agents := newAgentProfileStore()
	runs, err := openAgentRunStore(filepath.Join(t.TempDir(), "runs.json"), registry, agents)
	if err != nil {
		t.Fatal(err)
	}
	server := newMuxWithStores(newObjectiveStore(products), newWorkflowStore(), agents, products, registry, runs)
	remote := false
	call := func(method, path, body string) (int, objective, string) {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:1234"
		if remote {
			request.RemoteAddr = "203.0.113.7:1234"
		}
		server.ServeHTTP(response, request)
		var item objective
		_ = json.Unmarshal(response.Body.Bytes(), &item)
		return response.Code, item, response.Body.String()
	}
	_, reports, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Reports","kind":"task","product_id":"`+productID+`"}`)
	path := "/api/v1/objectives/" + reports.ID + "/github-issue"
	create := `{"project_id":"` + testProjectID + `","create":true}`
	fake.mu.Lock()
	fake.loseAnswer = true
	fake.mu.Unlock()
	if code, _, _ := call(http.MethodPost, path, create); code != http.StatusBadGateway {
		t.Fatalf("lost answer = %d, want 502", code)
	}
	fake.mu.Lock()
	fake.issues[0].Title = "Reports v2"
	fake.issues[0].Body = "New requirement\n" + fake.issues[0].Body
	fake.mu.Unlock()
	code, linked, text := call(http.MethodPost, path, create)
	if code != http.StatusOK || fake.creates != 1 || linked.GitHubIssue == nil {
		t.Fatalf("reconciling retry = %d %s, creates %d", code, text, fake.creates)
	}
	if link := linked.GitHubIssue; link.SyncState != issueTextConflict || link.GitHubTitle != "Reports v2" ||
		!strings.HasPrefix(link.GitHubBody, "New requirement") {
		t.Fatalf("edited issue reconciled as %q (title %q); want a conflict keeping GitHub's text", link.SyncState, link.GitHubTitle)
	}
	if refreshed, _, _ := call(http.MethodPost, path+"/refresh", `{}`); refreshed != http.StatusOK {
		t.Fatalf("refresh = %d", refreshed)
	}
	if after, _ := runs.graphs.objectives.get(reports.ID); after.GitHubIssue.SyncState != issueTextConflict {
		t.Fatalf("refresh cleared the conflict: %q", after.GitHubIssue.SyncState)
	}

	reconcile := func(title string, beforeRetry func(id string)) gitHubIssueLink {
		t.Helper()
		_, item, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"`+title+`","kind":"task","product_id":"`+productID+`"}`)
		creates := fake.creates
		fake.mu.Lock()
		fake.loseAnswer = true
		fake.mu.Unlock()
		itemPath := "/api/v1/objectives/" + item.ID + "/github-issue"
		if code, _, _ := call(http.MethodPost, itemPath, create); code != http.StatusBadGateway {
			t.Fatalf("%s: lost answer = %d, want 502", title, code)
		}
		beforeRetry(item.ID)
		code, linked, text := call(http.MethodPost, itemPath, create)
		if code != http.StatusOK || fake.creates != creates+1 || linked.GitHubIssue == nil {
			t.Fatalf("%s: retry = %d %s, creates %d, want one creation", title, code, text, fake.creates-creates)
		}
		return *linked.GitHubIssue
	}
	if link := reconcile("Exports", func(string) {}); link.SyncState != issueTextInSync {
		t.Fatalf("an unchanged issue reconciled as %q, want in_sync", link.SyncState)
	}
	// A reservation recorded before fingerprints existed has no evidence of what was sent: no baseline, never adopted.
	legacy := reconcile("Imports", func(id string) {
		objectives := runs.graphs.objectives
		objectives.mu.Lock()
		item := objectives.items[id]
		pending := *item.GitHubIssue
		pending.RequestedHash = ""
		item.GitHubIssue = &pending
		objectives.items[id] = item
		objectives.mu.Unlock()
	})
	if legacy.SyncState != issueTextUnknown || legacy.LastWrittenHash != "" {
		t.Fatalf("a reservation without a fingerprint reconciled as %q (baseline %q), want unknown", legacy.SyncState,
			legacy.LastWrittenHash)
	}

	// Review of #1056: the background reconciler usually finds a lost creation first, and must compare the same way.
	_, billing, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Billing","kind":"task","product_id":"`+productID+`"}`)
	fake.mu.Lock()
	fake.loseAnswer = true
	fake.mu.Unlock()
	if code, _, _ := call(http.MethodPost, "/api/v1/objectives/"+billing.ID+"/github-issue", create); code != http.StatusBadGateway {
		t.Fatalf("billing lost answer = %d, want 502", code)
	}
	fake.mu.Lock()
	last := len(fake.issues) - 1
	fake.issues[last].Body = "New requirement\n" + fake.issues[last].Body
	fake.mu.Unlock()
	runs.graphs.objectives.reconcilePendingIssues(context.Background())
	if linked, _ := runs.graphs.objectives.get(billing.ID); linked.GitHubIssue == nil || linked.GitHubIssue.Pending ||
		linked.GitHubIssue.SyncState != issueTextConflict || !strings.HasPrefix(linked.GitHubIssue.GitHubBody, "New requirement") {
		t.Fatalf("background reconciliation of an edited issue = %+v, want a conflict keeping GitHub's text", linked.GitHubIssue)
	}
}

// The link a pending creation becomes keeps who confirmed the retry and the revision whose text was sent.
func TestCreatedLinkKeepsTheReservationsRecord(t *testing.T) {
	issue := gitHubIssue{Number: 7, Title: "Reports", Body: "b", State: "open"}
	pending := gitHubIssueLink{Repository: "acme/shop", Pending: true, RequestedRevision: 3,
		RequestedHash: issueTextHash("Reports", "b"), ConfirmedNotCreatedBy: "octocat", Sent: true}
	link := pending.createdLink(issue, 5, time.Now().UTC())
	if link.Pending || link.Sent || !link.CreatedByZenchron || link.ConfirmedNotCreatedBy != "octocat" ||
		link.PublishedRevision != 3 || link.SyncState != issueTextInSync || link.Number != 7 || link.Title != "Reports" {
		t.Fatalf("created link = %+v", link)
	}
}
