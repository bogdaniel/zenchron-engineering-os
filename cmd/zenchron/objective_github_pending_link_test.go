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

// #943: when a GitHub create response is lost and the issue cannot be found automatically (marker removed or outside
// the scan window), an authorized person can recover the pending creation by linking the known issue number in the
// reserved repository—requiring explicit confirmation when the marker is absent, and rejecting other repositories or
// already-claimed issues without issuing a second create.
func TestPendingGitHubCreationCanRecoverByIssueNumber(t *testing.T) {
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
	call := func(method, path, body, remote string) (int, objective, string) {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = remote
		server.ServeHTTP(response, request)
		var item objective
		_ = json.Unmarshal(response.Body.Bytes(), &item)
		return response.Code, item, response.Body.String()
	}

	// Claim issue #50 on another task so we can verify an already-claimed issue is never stolen.
	fake.mu.Lock()
	fake.issues = append(fake.issues, gitHubIssue{ID: 500, Number: 50, Title: "Other task", Body: "Already claimed", State: "open",
		HTMLURL: "https://github.com/acme/shop/issues/50"})
	fake.mu.Unlock()
	_, otherTask, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Other","kind":"task","product_id":"`+productID+`"}`, localClient)
	if code, _, text := call(http.MethodPost, "/api/v1/objectives/"+otherTask.ID+"/github-issue",
		`{"project_id":"`+testProjectID+`","number":50}`, localClient); code != http.StatusOK {
		t.Fatalf("claim #50 = %d %s", code, text)
	}

	// Case 1: Lost create answer, marker removed on GitHub -> requires confirm_pending_link.
	_, task1, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Rates","kind":"task","description":"Quote rates.","product_id":"`+productID+`"}`, localClient)
	path1 := "/api/v1/objectives/" + task1.ID + "/github-issue"
	fake.mu.Lock()
	fake.loseAnswer = true
	fake.mu.Unlock()
	if code, _, _ := call(http.MethodPost, path1, `{"project_id":"`+testProjectID+`","create":true}`, localClient); code != http.StatusBadGateway {
		t.Fatalf("lost answer = %d, want 502", code)
	}
	// Replace issue body on GitHub, stripping the hidden marker.
	editIssueOnGitHub(fake, 101, "Rates", "Edited manually without marker")
	if code, _, _ := call(http.MethodPost, path1, `{"project_id":"`+testProjectID+`","create":true}`, localClient); code != http.StatusConflict || fake.creates != 1 {
		t.Fatalf("retry create without marker = %d creates=%d, want 409 and 1 create", code, fake.creates)
	}
	// Wrong repository is rejected with 409.
	if code, _, _ := call(http.MethodPost, path1, `{"project_id":"`+otherProjectID+`","number":101,"confirm_pending_link":true}`, localClient); code != http.StatusConflict {
		t.Fatalf("link pending against different repo = %d, want 409", code)
	}
	// Already-claimed issue #50 is rejected with 409.
	if code, _, _ := call(http.MethodPost, path1, `{"project_id":"`+testProjectID+`","number":50,"confirm_pending_link":true}`, localClient); code != http.StatusConflict {
		t.Fatalf("link pending to already-claimed issue = %d, want 409", code)
	}
	// Missing marker without explicit confirmation is rejected with 409.
	if code, _, _ := call(http.MethodPost, path1, `{"project_id":"`+testProjectID+`","number":101}`, localClient); code != http.StatusConflict {
		t.Fatalf("link pending without marker and without confirmation = %d, want 409", code)
	}
	// Unauthenticated remote client cannot confirm pending link.
	if code, _, _ := call(http.MethodPost, path1, `{"project_id":"`+testProjectID+`","number":101,"confirm_pending_link":true}`, "203.0.113.9:1234"); code != http.StatusForbidden {
		t.Fatalf("remote unauthenticated pending link = %d, want 403", code)
	}
	// Deliberate confirmation links #101 without a second create and detects the text divergence as a conflict.
	code, linked1, text := call(http.MethodPost, path1, `{"project_id":"`+testProjectID+`","number":101,"confirm_pending_link":true}`, localClient)
	if code != http.StatusOK || fake.creates != 1 || linked1.GitHubIssue == nil || linked1.GitHubIssue.Pending ||
		linked1.GitHubIssue.Number != 101 || !linked1.GitHubIssue.CreatedByZenchron ||
		linked1.GitHubIssue.SyncState != issueTextConflict || linked1.GitHubIssue.ConfirmedPendingLinkBy == "" {
		t.Fatalf("confirmed pending link = %d %q, creates=%d, link=%+v", code, text, fake.creates, linked1.GitHubIssue)
	}

	// Case 2: Lost create answer where issue fell outside list scan (hidden) but STILL carries the marker -> links directly without confirm_pending_link.
	_, task2, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Billing","kind":"task","description":"Invoice.","product_id":"`+productID+`"}`, localClient)
	path2 := "/api/v1/objectives/" + task2.ID + "/github-issue"
	fake.mu.Lock()
	fake.loseAnswer, fake.hideCreated = true, true
	fake.mu.Unlock()
	if code, _, _ := call(http.MethodPost, path2, `{"project_id":"`+testProjectID+`","create":true}`, localClient); code != http.StatusBadGateway {
		t.Fatalf("task2 lost answer = %d, want 502", code)
	}
	code, linked2, text := call(http.MethodPost, path2, `{"project_id":"`+testProjectID+`","number":102}`, localClient)
	if code != http.StatusOK || fake.creates != 2 || linked2.GitHubIssue == nil || linked2.GitHubIssue.Pending ||
		linked2.GitHubIssue.Number != 102 || linked2.GitHubIssue.SyncState != issueTextInSync {
		t.Fatalf("verified marker pending link = %d %q, creates=%d, link=%+v", code, text, fake.creates, linked2.GitHubIssue)
	}
}
