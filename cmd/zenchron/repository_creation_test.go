package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type fakeRepositoryGitHub struct {
	login           string
	status          int
	creates         []map[string]any
	responseURL     string
	responseOwner   string
	responsePrivate *bool
}

func (fake *fakeRepositoryGitHub) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/login/oauth/access_token":
		// The exchange must name the redirect the authorization used: the app's one registered callback.
		if err := r.ParseForm(); err != nil || r.Form.Get("redirect_uri") != "http://127.0.0.1:8080"+githubOAuthCallback {
			http.Error(w, "redirect_uri mismatch", http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"access_token": "user-token"})
	case "/user":
		writeJSON(w, http.StatusOK, map[string]string{"login": fake.login})
	case "/user/repos":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		fake.creates = append(fake.creates, body)
		name := body["name"].(string)
		url := "https://github.com/" + fake.login + "/" + name
		if fake.responseURL != "" {
			url = fake.responseURL
		}
		owner := fake.login
		if fake.responseOwner != "" {
			owner = fake.responseOwner
		}
		private := body["private"].(bool)
		if fake.responsePrivate != nil {
			private = *fake.responsePrivate
		}
		writeJSON(w, fake.status, map[string]any{
			"id": 12345, "name": name, "full_name": owner + "/" + name,
			"owner": map[string]string{"login": owner}, "private": private, "html_url": url,
		})
	default:
		http.NotFound(w, r)
	}
}

type repositoryCreationHarness struct {
	t      *testing.T
	server http.Handler
	github *fakeRepositoryGitHub
}

func newRepositoryCreationHarness(t *testing.T, configured bool) *repositoryCreationHarness {
	fake := &fakeRepositoryGitHub{login: "alice", status: http.StatusCreated}
	github := httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(github.Close)
	var config *authConfig
	if configured {
		publicURL, _ := url.Parse("http://127.0.0.1:8080")
		config = &authConfig{clientID: "client", clientSecret: "secret", publicURL: publicURL,
			githubURL: github.URL, githubAPIURL: github.URL, oauthHTTPClient: github.Client()}
	}
	server, err := newPersistentMux(t.TempDir(), config)
	if err != nil {
		t.Fatal(err)
	}
	harness := &repositoryCreationHarness{t: t, server: server, github: fake}
	if r := harness.call("", http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat",
		`{"name":"Mac","providers":[],"projects":[]}`); r.Code != http.StatusOK {
		t.Fatalf("heartbeat = HTTP %d", r.Code)
	}
	return harness
}

func (h *repositoryCreationHarness) call(login, method, path, body string) *httptest.ResponseRecorder {
	request := jsonRequest(method, path, strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:41000"
	if login != "" {
		request = withRequestAccess(request, requestAccess{user: login})
	}
	response := httptest.NewRecorder()
	h.server.ServeHTTP(response, request)
	return response
}

func (h *repositoryCreationHarness) request(name string) repositoryRequest {
	response := h.call("alice", http.MethodPost, "/api/v1/repository-requests",
		`{"owner":"alice","name":"`+name+`","worker_id":"`+testWorkerID+`"}`)
	var item repositoryRequest
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
		h.t.Fatalf("create request: HTTP %d %v", response.Code, err)
	}
	return item
}

// authorize returns the callback query GitHub would send back after the owner approves.
func (h *repositoryCreationHarness) authorize(id string) string {
	response := h.call("alice", http.MethodPost, "/api/v1/repository-requests/"+id+"/authorize", "")
	var started struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(response.Body).Decode(&started); err != nil || response.Code != http.StatusOK {
		h.t.Fatalf("authorize: HTTP %d %v", response.Code, err)
	}
	parsed, err := url.Parse(started.URL)
	if err != nil || parsed.Query().Get("redirect_uri") != "http://127.0.0.1:8080"+githubOAuthCallback ||
		!strings.HasPrefix(parsed.Query().Get("state"), repositoryStatePrefix) {
		h.t.Fatalf("authorize URL = %q", started.URL)
	}
	return repositoryCreateCallback + "?state=" + url.QueryEscape(parsed.Query().Get("state")) + "&code=abc"
}

func (h *repositoryCreationHarness) only() repositoryRequest {
	items := decodeList[repositoryRequest](h.t, h.call("alice", http.MethodGet, "/api/v1/repository-requests", ""))
	if len(items) != 1 {
		h.t.Fatalf("requests = %#v", items)
	}
	return items[0]
}

func TestRepositoryCreationCreatesOncePrivatelyForTheAuthorizingOwner(t *testing.T) {
	h := newRepositoryCreationHarness(t, true)
	item := h.request("shop")
	if r := h.call("bob", http.MethodPost, "/api/v1/repository-requests/"+item.ID+"/authorize", ""); r.Code != http.StatusNotFound {
		t.Fatalf("another user authorizing = HTTP %d", r.Code)
	}
	callback := h.authorize(item.ID)
	if r := h.call("bob", http.MethodGet, callback, ""); r.Code != http.StatusBadRequest {
		t.Fatalf("callback in another user's session = HTTP %d", r.Code)
	}
	// The failed attempt consumed the state, so the owner starts again.
	callback = h.authorize(item.ID)
	if r := h.call("alice", http.MethodGet, callback, ""); r.Code != http.StatusSeeOther {
		t.Fatalf("callback = HTTP %d %s", r.Code, r.Body.String())
	}
	got := h.only()
	if got.State != repositoryRequestCreated || got.RepositoryURL != "https://github.com/alice/shop" || got.Error != "" {
		t.Fatalf("request after creation = %#v", got)
	}
	if len(h.github.creates) != 1 || h.github.creates[0]["private"] != true || h.github.creates[0]["name"] != "shop" {
		t.Fatalf("GitHub create calls = %#v", h.github.creates)
	}
	if r := h.call("alice", http.MethodGet, callback, ""); r.Code != http.StatusBadRequest {
		t.Fatalf("replayed callback = HTTP %d", r.Code)
	}
	if r := h.call("alice", http.MethodPost, "/api/v1/repository-requests/"+item.ID+"/authorize", ""); r.Code != http.StatusConflict {
		t.Fatalf("authorizing a created request = HTTP %d", r.Code)
	}
	if len(h.github.creates) != 1 {
		t.Fatalf("repository created more than once: %#v", h.github.creates)
	}
}

func TestRepositoryCreationFailsClosed(t *testing.T) {
	for _, test := range []struct {
		name, login, query, want string
		status, creates          int
	}{
		{name: "other GitHub account", login: "mallory", want: "not alice", status: http.StatusCreated},
		{name: "existing repository", login: "alice", want: "not adopted", status: http.StatusUnprocessableEntity, creates: 1},
		{name: "missing permission", login: "alice", want: "Repository creation permission", status: http.StatusForbidden, creates: 1},
		{name: "declined", login: "alice", query: "&error=access_denied", want: "declined", status: http.StatusCreated},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newRepositoryCreationHarness(t, true)
			h.github.login, h.github.status = test.login, test.status
			callback := h.authorize(h.request("shop").ID)
			if test.query != "" {
				callback = strings.Replace(callback, "&code=abc", test.query, 1)
			}
			if r := h.call("alice", http.MethodGet, callback, ""); r.Code != http.StatusSeeOther {
				t.Fatalf("callback = HTTP %d", r.Code)
			}
			got := h.only()
			if got.State != repositoryRequestFailed || got.RepositoryURL != "" || !strings.Contains(got.Error, test.want) {
				t.Fatalf("request = %#v", got)
			}
			if len(h.github.creates) != test.creates {
				t.Fatalf("GitHub create calls = %d, want %d", len(h.github.creates), test.creates)
			}
		})
	}
}

func TestRepositoryCreationNeedsSignInConfigured(t *testing.T) {
	h := newRepositoryCreationHarness(t, false)
	item := h.request("shop")
	if r := h.call("alice", http.MethodPost, "/api/v1/repository-requests/"+item.ID+"/authorize", ""); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("authorize without sign-in = HTTP %d", r.Code)
	}
}

func TestRepositoryCreationRejectsMismatchedGitHubIdentityAndVisibility(t *testing.T) {
	for _, tc := range []struct {
		name, returnedURL, returnedOwner string
		private                          *bool
	}{
		{name: "unexpected host", returnedURL: "https://example.com/alice/shop"},
		{name: "unexpected repository", returnedURL: "https://github.com/alice/another"},
		{name: "unexpected owner", returnedOwner: "mallory"},
		{name: "wrong privacy", private: func() *bool { v := false; return &v }()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRepositoryCreationHarness(t, true)
			h.github.responseURL, h.github.responseOwner, h.github.responsePrivate =
				tc.returnedURL, tc.returnedOwner, tc.private
			callback := h.authorize(h.request("shop").ID)
			if r := h.call("alice", http.MethodGet, callback, ""); r.Code != http.StatusSeeOther {
				t.Fatalf("callback = HTTP %d: %s", r.Code, r.Body.String())
			}
			got := h.only()
			if got.State != repositoryRequestFailed || got.RepositoryURL != "" || !strings.Contains(got.Error, "did not match") {
				t.Fatalf("mismatched GitHub response was trusted: %#v", got)
			}
			if len(h.github.creates) != 1 {
				t.Fatalf("GitHub create count = %d, want 1", len(h.github.creates))
			}
		})
	}
}

func TestRepositoryAuthorizationKeepsOnlyLatestLinkForRequest(t *testing.T) {
	h := newRepositoryCreationHarness(t, true)
	item := h.request("shop")
	oldCallback := h.authorize(item.ID)
	newCallback := h.authorize(item.ID)
	if r := h.call("alice", http.MethodGet, oldCallback, ""); r.Code != http.StatusBadRequest {
		t.Fatalf("old authorization link = HTTP %d", r.Code)
	}
	if r := h.call("alice", http.MethodGet, newCallback, ""); r.Code != http.StatusSeeOther {
		t.Fatalf("latest authorization link = HTTP %d: %s", r.Code, r.Body.String())
	}
	if len(h.github.creates) != 1 {
		t.Fatalf("GitHub create calls = %d, want 1", len(h.github.creates))
	}
}

func TestSignInCallbackHandsRepositoryAuthorizationsToTheirHandler(t *testing.T) {
	publicURL, _ := url.Parse("http://127.0.0.1:8080")
	config := &authConfig{clientID: "client", clientSecret: "secret", publicURL: publicURL, githubURL: "https://github.com"}
	reached := false
	handler := authHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }), config)
	request := httptest.NewRequest(http.MethodGet, githubOAuthCallback+"?state="+repositoryStatePrefix+"abc&code=xyz", nil)
	request.Host = "127.0.0.1:8080"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if want := repositoryCreateCallback + "?state=" + repositoryStatePrefix + "abc&code=xyz"; response.Code != http.StatusSeeOther ||
		response.Header().Get("Location") != want || reached {
		t.Fatalf("callback = HTTP %d to %q", response.Code, response.Header().Get("Location"))
	}
	// A sign-in state is still completed as a sign-in, not forwarded.
	request = httptest.NewRequest(http.MethodGet, githubOAuthCallback+"?state=other&code=xyz", nil)
	request.Host = "127.0.0.1:8080"
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if strings.HasPrefix(response.Header().Get("Location"), repositoryCreateCallback) {
		t.Fatal("a sign-in callback was forwarded")
	}
}
