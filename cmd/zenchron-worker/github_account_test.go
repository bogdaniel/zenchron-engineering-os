package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// useGitCredential makes git's only credential helper answer with the given token (none when empty).
// It also serves alice/shop from bare, as serveFakeGitHub does, since both use git's environment configuration.
func useGitCredential(t *testing.T, token, bare string) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	helper := "!f() { :; }; f"
	if token != "" {
		helper = "!f() { echo username=x-token; echo password=" + token + "; }; f"
	}
	// The empty entry resets helpers inherited from repository-local configuration.
	serveFakeGitHub(t, "shop", "file://"+bare, "credential.helper", "", "credential.helper", helper)
}

func TestResolveGitHubAccountUsesTheWorkersOwnGitCredential(t *testing.T) {
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer good":
			writeJSONResponse(w, `{"login":"alice"}`)
		case "Bearer odd":
			writeJSONResponse(w, `{"login":"../bob"}`)
		default:
			http.Error(w, "bad credentials", http.StatusUnauthorized)
		}
	}))
	t.Cleanup(github.Close)
	for token, want := range map[string]string{"good": "alice", "": "", "revoked": ""} {
		useGitCredential(t, token, t.TempDir())
		if account, err := resolveGitHubAccount(context.Background(), github.URL); err != nil || account != want {
			t.Errorf("token %q: account = %q, %v; want %q", token, account, err, want)
		}
	}
	useGitCredential(t, "odd", t.TempDir())
	if account, err := resolveGitHubAccount(context.Background(), github.URL); err == nil || account != "" {
		t.Fatalf("unusable login accepted: %q, %v", account, err)
	}
}

func TestOwnAccountGrantsOnlyItsDirectGitHubRepositories(t *testing.T) {
	config := &workerConfig{unlisted: true, account: "alice"}
	for repository, want := range map[string]bool{
		"github.com/alice/shop": true, "github.com/ALICE/shop": true, "github.com/bob/shop": false,
		"github.com/alicex/shop": false, "gitlab.com/alice/shop": false, "github.com/alice/group/shop": false,
	} {
		if got := config.grants(repository); got != want {
			t.Errorf("grants(%q) = %v, want %v", repository, got, want)
		}
	}
	if !(&workerConfig{unlisted: true}).serves("gitlab.com/x/y") || (&workerConfig{unlisted: true}).grants("github.com/alice/shop") {
		t.Fatal("a worker without worker.json must serve what it finds but clone only its own account")
	}
}

func TestWorkerWithoutWorkerJSONClonesItsOwnAccountsRepository(t *testing.T) {
	serveFakeGitHub(t, "shop", "file://"+bareRepository(t))
	result := cloneRepository(context.Background(), t.TempDir(), cloneTestWorkerID, shopCommand(), &workerConfig{unlisted: true, account: "alice"})
	if result.Error != "" || len(result.Head) != 40 {
		t.Fatalf("own-account clone = %#v", result)
	}
}

// TestStartupConfigurationClonesOnlyTheDiscoveredAccount follows the worker's startup path (load worker.json,
// then discover the account) into a clone, for each way discovery can end.
func TestStartupConfigurationClonesOnlyTheDiscoveredAccount(t *testing.T) {
	bare := bareRepository(t)
	failing := false
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		writeJSONResponse(w, `{"login":"alice"}`)
	}))
	t.Cleanup(api.Close)
	startup := func(workerJSON string) *workerConfig {
		t.Helper()
		t.Setenv("ZENCHRON_WORKER_CONFIG", "")
		if workerJSON != "" {
			if _, err := loadConfigText(t, workerJSON); err != nil {
				t.Fatal(err)
			}
		}
		config, err := loadWorkerConfig()
		if err != nil {
			t.Fatal(err)
		}
		return withGitHubAccount(context.Background(), config, api.URL)
	}
	clone := func(config *workerConfig) string {
		return cloneRepository(context.Background(), t.TempDir(), cloneTestWorkerID, shopCommand(), config).Error
	}
	useGitCredential(t, "good", bare)
	if problem := clone(startup("")); problem != "" {
		t.Fatalf("no worker.json, signed in as the owner: %q", problem)
	}
	if problem := clone(startup(`{"github_account":"alice","repositories":{}}`)); problem != "" {
		t.Fatalf("pinned to the signed-in account: %q", problem)
	}
	if config := startup(`{"github_account":"bob","repositories":{}}`); config.account != "" || clone(config) == "" {
		t.Fatal("a Git sign-in to another account than the pinned one was trusted")
	}
	useGitCredential(t, "", bare)
	if problem := clone(startup("")); problem == "" {
		t.Fatal("cloned without any GitHub sign-in or worker.json grant")
	}
	useGitCredential(t, "good", bare)
	failing = true
	if problem := clone(startup("")); problem == "" {
		t.Fatal("cloned although GitHub could not confirm the account")
	}
}

func TestResolveGitHubAccountDoesNotWaitForAStalledCredentialHelper(t *testing.T) {
	useGitCredential(t, "", t.TempDir())
	// A helper whose background child keeps the output pipe open after the context ends.
	t.Setenv("GIT_CONFIG_VALUE_2", "!f() { (sleep 30) & sleep 30; }; f")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	if account, _ := resolveGitHubAccount(ctx, "http://127.0.0.1:1"); account != "" {
		t.Fatalf("stalled helper produced account %q", account)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("account discovery waited %s for a stalled credential helper", elapsed)
	}
}

func writeJSONResponse(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}
