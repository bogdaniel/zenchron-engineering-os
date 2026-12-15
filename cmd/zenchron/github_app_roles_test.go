package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeRoleTestKey writes a fresh 2048-bit App key with mode 0600 and returns its path.
func writeRoleTestKey(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "app.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func clearGitHubRoleEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("ZENCHRON_GITHUB_TOKEN", "")
	for _, key := range managedGitHubAppEnvironmentKeys {
		t.Setenv(key, "")
	}
}

// Each role mints and caches its own installation token: expiring one role's token re-mints only that role.
func TestGitHubAppRolesUseSeparateTokenCaches(t *testing.T) {
	clearGitHubRoleEnvironment(t)
	mints := map[string]int{}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if installation, ok := strings.CutPrefix(r.URL.Path, "/app/installations/"); ok {
			installation = strings.TrimSuffix(installation, "/access_tokens")
			mints[installation]++
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs-` + installation + `","expires_at":"` +
				time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
			return
		}
		_, _ = w.Write([]byte(r.Header.Get("Authorization")))
	}))
	defer provider.Close()
	t.Setenv("ZENCHRON_GITHUB_APP_ID", "101")
	t.Setenv("ZENCHRON_GITHUB_INSTALLATION_ID", "201")
	t.Setenv("ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH", writeRoleTestKey(t))
	t.Setenv("ZENCHRON_GITHUB_REVIEW_APP_ID", "102")
	t.Setenv("ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID", "202")
	t.Setenv("ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH", writeRoleTestKey(t))
	t.Setenv("ZENCHRON_GITHUB_INTEGRATION_APP_ID", "103")
	t.Setenv("ZENCHRON_GITHUB_INTEGRATION_INSTALLATION_ID", "203")
	t.Setenv("ZENCHRON_GITHUB_INTEGRATION_APP_PRIVATE_KEY_PATH", writeRoleTestKey(t))
	if err := validateGitHubAppRoles(os.Getenv); err != nil {
		t.Fatalf("three distinct roles refused: %v", err)
	}
	clients := map[gitHubRole]gitHubClient{}
	for _, role := range gitHubRoles {
		client := newGitHubClientFor(role)
		client.apiURL = provider.URL
		clients[role] = client
	}
	call := func(role gitHubRole) string {
		t.Helper()
		body, err := clients[role].requestBytes(t.Context(), http.MethodGet, "/repos/acme/api", "application/json", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	for role, want := range map[gitHubRole]string{gitHubRoleEngineering: "Bearer ghs-201", gitHubRoleReview: "Bearer ghs-202",
		gitHubRoleIntegration: "Bearer ghs-203"} {
		if got := call(role); got != want {
			t.Fatalf("%s authenticated as %q, want %q", role, got, want)
		}
	}
	clients[gitHubRoleReview].appAuth.expiresAt = time.Now().Add(-time.Second)
	for _, role := range gitHubRoles {
		call(role)
	}
	if mints["201"] != 1 || mints["202"] != 2 || mints["203"] != 1 {
		t.Fatalf("token mints per installation = %v; only the expired review token may be re-minted", mints)
	}
}

// A role's cached token that GitHub refuses with 401 is dropped, so the next request re-mints instead of reusing a
// revoked token until it expires.
func TestGitHubAppTokenIsForgottenAfter401(t *testing.T) {
	clearGitHubRoleEnvironment(t)
	mints, refuse := 0, true
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app/installations/202/access_tokens" {
			mints++
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs-review","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
			return
		}
		if refuse {
			refuse = false
			http.Error(w, "Bad credentials", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer provider.Close()
	t.Setenv("ZENCHRON_GITHUB_REVIEW_APP_ID", "102")
	t.Setenv("ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID", "202")
	t.Setenv("ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH", writeRoleTestKey(t))
	client := newGitHubClientFor(gitHubRoleReview)
	client.apiURL = provider.URL
	if _, err := client.requestBytes(t.Context(), http.MethodGet, "/repos/acme/api", "application/json", nil, nil); err == nil {
		t.Fatal("a 401 was reported as success")
	}
	if _, err := client.requestBytes(t.Context(), http.MethodGet, "/repos/acme/api", "application/json", nil, nil); err != nil {
		t.Fatal(err)
	}
	if mints != 2 {
		t.Fatalf("installation-token mints = %d, want a re-mint after the 401", mints)
	}
}

// Review and integration are App-only: the personal token never authenticates them.
func TestReviewAndIntegrationNeverUsePersonalToken(t *testing.T) {
	clearGitHubRoleEnvironment(t)
	t.Setenv("ZENCHRON_GITHUB_TOKEN", "ghp_personal")
	if method := newGitHubClientFor(gitHubRoleEngineering).authenticationMethod(); method != gitHubAuthMethodPersonalToken {
		t.Fatalf("engineering lost personal-token precedence: %s", method)
	}
	for _, role := range []gitHubRole{gitHubRoleReview, gitHubRoleIntegration} {
		client := newGitHubClientFor(role)
		if client.token != "" || client.authenticationMethod() != gitHubAuthMethodMissing || client.authConfigured() {
			t.Fatalf("%s identity borrowed the personal token: %#v", role, client.authenticationMethod())
		}
	}
}

// Startup refuses a partially configured role and two roles sharing an App, an installation or a key, without
// echoing any configured value.
func TestGitHubAppRolesRefuseSharedAppOrKey(t *testing.T) {
	sharedKey := writeRoleTestKey(t)
	copiedKey := filepath.Join(t.TempDir(), "copy.pem")
	if err := os.WriteFile(copiedKey, mustReadFile(t, sharedKey), 0o600); err != nil {
		t.Fatal(err)
	}
	engineering := map[string]string{"ZENCHRON_GITHUB_APP_ID": "101", "ZENCHRON_GITHUB_INSTALLATION_ID": "201",
		"ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH": sharedKey}
	review := func(appID, installationID, keyPath string) map[string]string {
		values := map[string]string{"ZENCHRON_GITHUB_REVIEW_APP_ID": appID, "ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": installationID,
			"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH": keyPath}
		for key, value := range engineering {
			values[key] = value
		}
		return values
	}
	for name, test := range map[string]struct {
		values map[string]string
		want   string
	}{
		"partial review":                   {review("102", "", ""), "review GitHub App needs"},
		"shared App ID":                    {review("101", "202", writeRoleTestKey(t)), "share one App ID"},
		"shared installation":              {review("102", "201", writeRoleTestKey(t)), "share one installation"},
		"App ID with a leading zero":       {review("0101", "202", writeRoleTestKey(t)), "share one App ID"},
		"installation with a leading zero": {review("102", "00201", writeRoleTestKey(t)), "share one installation"},
		"shared key by copy":               {review("102", "202", copiedKey), "share one private key"},
		"partial engineering":              {map[string]string{"ZENCHRON_GITHUB_APP_ID": "101"}, "engineering GitHub App needs"},
	} {
		t.Run(name, func(t *testing.T) {
			err := validateGitHubAppRoles(func(key string) string { return test.values[key] })
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validation = %v, want %q", err, test.want)
			}
			for _, value := range []string{"101", "102", "201", "202", "/"} {
				if strings.Contains(err.Error(), value) {
					t.Fatalf("validation error exposes a configured value: %q", err)
				}
			}
		})
	}
	if err := validateGitHubAppRoles(func(key string) string { return engineering[key] }); err != nil {
		t.Fatalf("engineering alone refused: %v", err)
	}
}

// An App's actor login comes from the cached identity read: one GET /app serves repeated lookups, and the token lock is
// never held while GitHub answers.
func TestActorLoginReusesTheIdentityCacheWithoutHoldingTheTokenLock(t *testing.T) {
	auth := &gitHubAppAuth{appID: "123", installationID: "456", privateKeyPath: writeRoleTestKey(t)}
	appReads, lockedDuringRead := 0, false
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/installations/456/access_tokens" {
			if !auth.mu.TryLock() {
				lockedDuringRead = true
			} else {
				auth.mu.Unlock()
			}
		}
		switch r.URL.Path {
		case "/app":
			appReads++
			_, _ = w.Write([]byte(`{"id":123,"slug":"zenchron-review"}`))
		case "/app/installations/456/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_test","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
		case "/installation/repositories":
			_, _ = w.Write([]byte(`{"total_count":0,"repositories":[]}`))
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	client := gitHubClient{apiURL: provider.URL, client: provider.Client(), appAuth: auth}
	for range 2 {
		if login, err := client.actorLogin(t.Context()); err != nil || login != "zenchron-review[bot]" {
			t.Fatalf("actor login = %q %v", login, err)
		}
	}
	if appReads != 1 || lockedDuringRead {
		t.Fatalf("GET /app read %d times, token lock held during a read: %v", appReads, lockedDuringRead)
	}
}
