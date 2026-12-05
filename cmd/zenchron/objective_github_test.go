package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeIssues is a minimal GitHub issues API: one existing issue (#7), search by body, and creation.
type fakeIssues struct {
	mu      sync.Mutex
	issues  []gitHubIssue
	creates int
	bodies  []string
}

func (fake *fakeIssues) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/acme/shop/issues/"):
		for _, issue := range fake.issues {
			if "/repos/acme/shop/issues/"+strconv.Itoa(issue.Number) == r.URL.Path {
				_ = json.NewEncoder(w).Encode(issue)
				return
			}
		}
		http.NotFound(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
		_, quoted, _ := strings.Cut(r.URL.Query().Get("q"), "in:body ")
		marker := strings.Trim(quoted, `"`)
		var found []gitHubIssue
		for _, issue := range fake.issues {
			if marker != "" && strings.Contains(issue.Body, marker) {
				found = append(found, issue)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": found})
	case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/shop/issues":
		var input struct{ Title, Body string }
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &input)
		fake.creates++
		fake.bodies = append(fake.bodies, input.Body)
		issue := gitHubIssue{Number: 100 + fake.creates, Title: input.Title, Body: input.Body, State: "open",
			HTMLURL: "https://github.com/acme/shop/issues/" + strconv.Itoa(100+fake.creates)}
		fake.issues = append(fake.issues, issue)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(issue)
	default:
		http.NotFound(w, r)
	}
}

func TestWorkItemGitHubIssuesLinkCreateOnceAndRefresh(t *testing.T) {
	fake := &fakeIssues{issues: []gitHubIssue{{Number: 7, Title: "Existing payments issue", State: "open",
		HTMLURL: "https://github.com/acme/shop/issues/7"}}}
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
	call := func(method, path, body string) (int, objective, string) {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:1234"
		server.ServeHTTP(response, request)
		var item objective
		_ = json.Unmarshal(response.Body.Bytes(), &item)
		return response.Code, item, response.Body.String()
	}
	_, payments, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Payments","kind":"task","product_id":"`+productID+`"}`)
	_, couriers, _ := call(http.MethodPost, "/api/v1/objectives",
		`{"title":"Couriers","kind":"task","description":"Quote rates.","product_id":"`+productID+`"}`)

	code, linked, text := call(http.MethodPost, "/api/v1/objectives/"+payments.ID+"/github-issue", `{"project_id":"`+testProjectID+`","number":7}`)
	if code != http.StatusOK || linked.GitHubIssue == nil || linked.GitHubIssue.Number != 7 || linked.GitHubIssue.CreatedByZenchron {
		t.Fatalf("link existing issue = %d %s", code, text)
	}
	if code, _, _ = call(http.MethodPost, "/api/v1/objectives/"+couriers.ID+"/github-issue", `{"project_id":"`+testProjectID+`","number":7}`); code != http.StatusConflict {
		t.Fatalf("a second item tracking #7 = %d, want 409", code)
	}
	code, created, text := call(http.MethodPost, "/api/v1/objectives/"+couriers.ID+"/github-issue", `{"project_id":"`+testProjectID+`","create":true}`)
	if code != http.StatusOK || created.GitHubIssue == nil || !created.GitHubIssue.CreatedByZenchron || fake.creates != 1 ||
		!strings.Contains(fake.bodies[0], "Quote rates.") || !strings.Contains(fake.bodies[0], workItemMarker(couriers.ID)) {
		t.Fatalf("create issue = %d %s, creates %d", code, text, fake.creates)
	}

	// A retry after the link was lost (for example a failed write) finds the marked issue instead of opening another.
	objectives := runs.graphs.objectives
	objectives.mu.Lock()
	lost := objectives.items[couriers.ID]
	lost.GitHubIssue = nil
	objectives.items[couriers.ID] = lost
	objectives.mu.Unlock()
	if code, again, _ := call(http.MethodPost, "/api/v1/objectives/"+couriers.ID+"/github-issue", `{"project_id":"`+testProjectID+`","create":true}`); code != http.StatusOK ||
		fake.creates != 1 || again.GitHubIssue.Number != created.GitHubIssue.Number {
		t.Fatalf("retried creation = %d, creates %d", code, fake.creates)
	}

	fake.mu.Lock()
	fake.issues[0].State, fake.issues[0].Title = "closed", "Payments (renamed on GitHub)"
	fake.mu.Unlock()
	code, refreshed, _ := call(http.MethodPost, "/api/v1/objectives/"+payments.ID+"/github-issue/refresh", "")
	if code != http.StatusOK || refreshed.GitHubIssue.State != "closed" || refreshed.GitHubIssue.Title != "Payments (renamed on GitHub)" ||
		refreshed.Status == "completed" {
		t.Fatalf("refresh = %d %#v; a closed issue must not complete the item", code, refreshed)
	}
}
