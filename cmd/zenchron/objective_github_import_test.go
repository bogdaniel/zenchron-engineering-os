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

func TestImportGitHubIssuesAsTasks(t *testing.T) {
	fake := &fakeIssues{issues: []gitHubIssue{
		{Number: 7, Title: "Payments", Body: "Accept cards.", State: "open", HTMLURL: "https://github.com/acme/shop/issues/7"},
		{Number: 8, Title: "Couriers", Body: strings.Repeat("x", 6000), State: "open", HTMLURL: "https://github.com/acme/shop/issues/8"},
		{Number: 9, Title: "Reports", State: "closed", HTMLURL: "https://github.com/acme/shop/issues/9"},
		{Number: 10, Title: "A pull request", State: "open", PullRequest: map[string]any{"url": "x"}},
	}}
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
	objectives := newObjectiveStore(products)
	server := newMuxWithStores(objectives, newWorkflowStore(), agents, products, registry, runs)
	call := func(path, body string) (int, string) {
		response := httptest.NewRecorder()
		request := jsonRequest(http.MethodPost, path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:1234"
		server.ServeHTTP(response, request)
		return response.Code, response.Body.String()
	}
	_, text := call("/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	var checkout objective
	_ = json.Unmarshal([]byte(text), &checkout)
	importPath := "/api/v1/objectives/" + checkout.ID + "/github-issues/import"
	importing := func(numbers string) (int, string) {
		return call(importPath, `{"project_id":"`+testProjectID+`","numbers":[`+numbers+`]}`)
	}
	count := func() int {
		objectives.mu.RLock()
		defer objectives.mu.RUnlock()
		return len(objectives.items)
	}

	if code, _ := importing("1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21"); code != http.StatusBadRequest {
		t.Fatalf("21 numbers = %d, want 400", code)
	}
	for _, numbers := range []string{"7,404", "7,10"} {
		if code, body := importing(numbers); code != http.StatusBadGateway || count() != 1 {
			t.Fatalf("import %s = %d %s with %d items; an unreadable issue or pull request must create nothing", numbers, code, body, count())
		}
	}

	code, body := importing("8,7,7")
	var result struct{ Created []objective }
	_ = json.Unmarshal([]byte(body), &result)
	if code != http.StatusCreated || len(result.Created) != 2 || count() != 3 {
		t.Fatalf("import = %d %s", code, body)
	}
	for _, task := range result.Created {
		if task.Kind != kindTask || task.ParentID != checkout.ID || task.ProductID != productID || task.GitHubIssue == nil ||
			task.GitHubIssue.CreatedByZenchron || task.GitHubIssue.ImportedBy != localOperator {
			t.Fatalf("imported task = %#v", task)
		}
	}
	if result.Created[0].Title != "Payments" || result.Created[0].Description != "Accept cards." ||
		len(result.Created[1].Description) != 5000 || fake.creates != 0 || fake.patches != 0 {
		t.Fatalf("imported tasks = %#v; GitHub writes %d/%d", result.Created, fake.creates, fake.patches)
	}

	if code, body := importing("9,7"); code != http.StatusConflict || !strings.Contains(body, "already tracks") || count() != 3 {
		t.Fatalf("re-import of a linked issue = %d %s with %d items, want 409 and nothing created", code, body, count())
	}
}
