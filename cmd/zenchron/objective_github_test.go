package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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
	// loseAnswer makes the next creation succeed on GitHub but fail for the caller.
	loseAnswer bool
	// subIssues records parent issue number and child issue id pairs; refuseSubIssues answers 422.
	subIssues       [][2]int64
	refuseSubIssues bool
	bodies          []string
	// hideCreated keeps issues created while it is set out of the issue list, as a lagging or filtered list would.
	hideCreated bool
	hidden      map[int]bool
	// patches counts title and body updates.
	patches int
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
	case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/shop/issues":
		newestFirst := slices.DeleteFunc(slices.Clone(fake.issues), func(issue gitHubIssue) bool { return fake.hidden[issue.Number] })
		slices.Reverse(newestFirst)
		_ = json.NewEncoder(w).Encode(newestFirst)
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/repos/acme/shop/issues/"):
		var input struct{ Title, Body string }
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &input)
		for index, issue := range fake.issues {
			if "/repos/acme/shop/issues/"+strconv.Itoa(issue.Number) == r.URL.Path {
				fake.patches++
				fake.issues[index].Title, fake.issues[index].Body = input.Title, input.Body
				_ = json.NewEncoder(w).Encode(fake.issues[index])
				return
			}
		}
		http.NotFound(w, r)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sub_issues"):
		if fake.refuseSubIssues {
			http.Error(w, "sub-issues unavailable", http.StatusUnprocessableEntity)
			return
		}
		var input struct {
			SubIssueID int64 `json:"sub_issue_id"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &input)
		parent, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/repos/acme/shop/issues/"), "/sub_issues"))
		fake.subIssues = append(fake.subIssues, [2]int64{int64(parent), input.SubIssueID})
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("{}"))
	case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/shop/issues":
		var input struct{ Title, Body string }
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &input)
		fake.creates++
		fake.bodies = append(fake.bodies, input.Body)
		issue := gitHubIssue{ID: int64(1100 + fake.creates), Number: 100 + fake.creates, Title: input.Title, Body: input.Body, State: "open",
			HTMLURL: "https://github.com/acme/shop/issues/" + strconv.Itoa(100+fake.creates)}
		fake.issues = append(fake.issues, issue)
		if fake.hideCreated {
			if fake.hidden == nil {
				fake.hidden = map[int]bool{}
			}
			fake.hidden[issue.Number] = true
		}
		if fake.loseAnswer {
			// GitHub created the issue but the answer never arrived.
			fake.loseAnswer = false
			http.Error(w, "gateway timeout", http.StatusGatewayTimeout)
			return
		}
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

	objectives := runs.graphs.objectives
	// A concurrent creation for the same item is refused while one is in flight.
	_, reports, _ := call(http.MethodPost, "/api/v1/objectives", `{"title":"Reports","kind":"task","product_id":"`+productID+`"}`)
	objectives.mu.Lock()
	objectives.issueInFlight = map[string]bool{reports.ID: true}
	objectives.mu.Unlock()
	if code, _, _ := call(http.MethodPost, "/api/v1/objectives/"+reports.ID+"/github-issue", `{"project_id":"`+testProjectID+`","create":true}`); code != http.StatusConflict {
		t.Fatalf("concurrent creation = %d, want 409", code)
	}
	objectives.releaseIssue(reports.ID)

	// GitHub creates the issue but the answer is lost: the reservation stays, and the retry links that issue.
	fake.mu.Lock()
	fake.loseAnswer = true
	fake.mu.Unlock()
	if code, pending, _ := call(http.MethodPost, "/api/v1/objectives/"+reports.ID+"/github-issue", `{"project_id":"`+testProjectID+`","create":true}`); code != http.StatusBadGateway {
		t.Fatalf("lost answer = %d %#v, want 502", code, pending)
	}
	if reserved, _ := objectives.get(reports.ID); reserved.GitHubIssue == nil || !reserved.GitHubIssue.Pending {
		t.Fatalf("the creation reservation was not kept: %#v", reserved.GitHubIssue)
	}
	if code, _, _ := call(http.MethodPost, "/api/v1/objectives/"+reports.ID+"/github-issue", `{"project_id":"`+testProjectID+`","number":7}`); code != http.StatusConflict {
		t.Fatalf("linking another issue over an unresolved creation = %d, want 409", code)
	}
	code, reconciled, _ := call(http.MethodPost, "/api/v1/objectives/"+reports.ID+"/github-issue", `{"project_id":"`+testProjectID+`","create":true}`)
	if code != http.StatusOK || reconciled.GitHubIssue.Pending || fake.creates != 2 || reconciled.GitHubIssue.Number != 102 {
		t.Fatalf("reconciled creation = %d %#v, creates %d", code, reconciled.GitHubIssue, fake.creates)
	}

	// After a restart the reservation is durable and no longer in flight, so a create reconciles again.
	objectives.mu.Lock()
	lost := objectives.items[couriers.ID]
	lost.GitHubIssue = &gitHubIssueLink{Repository: "acme/shop", Pending: true}
	objectives.items[couriers.ID] = lost
	objectives.mu.Unlock()
	if code, again, _ := call(http.MethodPost, "/api/v1/objectives/"+couriers.ID+"/github-issue", `{"project_id":"`+testProjectID+`","create":true}`); code != http.StatusOK ||
		fake.creates != 2 || again.GitHubIssue.Number != created.GitHubIssue.Number {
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

func TestTaskIssuesBecomeNativeSubIssuesOfTheirObjectiveIssue(t *testing.T) {
	fake := &fakeIssues{issues: []gitHubIssue{{ID: 1007, Number: 7, Title: "Checkout epic", State: "open",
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
	call := func(method, path, body string) objective {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:1234"
		server.ServeHTTP(response, request)
		var item objective
		_ = json.Unmarshal(response.Body.Bytes(), &item)
		return item
	}
	epic := call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/github-issue", `{"project_id":"`+testProjectID+`","number":7}`)
	payments := call(http.MethodPost, "/api/v1/objectives", `{"title":"Payments","kind":"task","product_id":"`+productID+`","parent_id":"`+epic.ID+`"}`)
	linked := call(http.MethodPost, "/api/v1/objectives/"+payments.ID+"/github-issue", `{"project_id":"`+testProjectID+`","create":true}`)
	if len(fake.subIssues) != 1 || fake.subIssues[0] != [2]int64{7, 1101} || linked.GitHubIssue.ParentIssue != 7 {
		t.Fatalf("sub-issue = %v, link %#v", fake.subIssues, linked.GitHubIssue)
	}
	fake.mu.Lock()
	fake.refuseSubIssues = true
	fake.mu.Unlock()
	couriers := call(http.MethodPost, "/api/v1/objectives", `{"title":"Couriers","kind":"task","product_id":"`+productID+`","parent_id":"`+epic.ID+`"}`)
	refused := call(http.MethodPost, "/api/v1/objectives/"+couriers.ID+"/github-issue", `{"project_id":"`+testProjectID+`","create":true}`)
	if refused.GitHubIssue == nil || refused.GitHubIssue.Number == 0 || refused.GitHubIssue.SubIssueProblem == "" || refused.GitHubIssue.ParentIssue != 0 {
		t.Fatalf("a refused sub-issue must keep the link and record why: %#v", refused.GitHubIssue)
	}
}
