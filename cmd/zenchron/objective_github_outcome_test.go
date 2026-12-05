package main

import (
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
