package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// useGitCredential makes git's only credential helper answer with the given token (none when empty).
func useGitCredential(t *testing.T, token string) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	helper := "!f() { :; }; f"
	if token != "" {
		helper = "!f() { echo username=x-token; echo password=" + token + "; }; f"
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", helper)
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
		useGitCredential(t, token)
		if account, err := resolveGitHubAccount(context.Background(), github.URL); err != nil || account != want {
			t.Errorf("token %q: account = %q, %v; want %q", token, account, err, want)
		}
	}
	useGitCredential(t, "odd")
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

func writeJSONResponse(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}
