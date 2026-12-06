package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// appInstallation configures client to authenticate as a GitHub App whose installation reports permissions.
func appInstallation(t *testing.T, client *gitHubClient, permissions string) *int {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "app.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	reads := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/installations/456" || r.Method != http.MethodGet {
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		reads++
		_, _ = w.Write([]byte(`{"permissions":` + permissions + `,"repository_selection":"selected",` +
			`"html_url":"https://github.com/settings/installations/456"}`))
	}))
	t.Cleanup(provider.Close)
	client.apiURL, client.client, client.token = provider.URL, provider.Client(), ""
	client.appAuth = &gitHubAppAuth{appID: "123", installationID: "456", privateKeyPath: keyPath}
	return &reads
}

// #720: each capability is verified, unavailable with an actionable explanation, or unknown when it cannot be read.
func TestGitHubCapabilitiesDistinguishVerifiedUnavailableAndUnknown(t *testing.T) {
	client := gitHubClient{}
	if report := client.capabilities(t.Context()); report.AuthMethod != gitHubAuthMethodMissing ||
		report.Capabilities[0].State != capabilityUnknown {
		t.Fatalf("no credential: %#v", report)
	}
	client.token = "ghp_test"
	if report := client.capabilities(t.Context()); report.Capabilities[4].State != capabilityUnknown ||
		!strings.Contains(report.Capabilities[4].Detail, "personal access token") {
		t.Fatalf("personal token: %#v", report.Capabilities[4])
	}
	reads := appInstallation(t, &client, `{"contents":"write","issues":"write","pull_requests":"write","metadata":"read"}`)
	report := client.capabilities(t.Context())
	states := map[string]gitHubCapability{}
	for _, capability := range report.Capabilities {
		states[capability.Key] = capability
	}
	if states["publication"].State != capabilityVerified || states["pull_requests"].State != capabilityVerified ||
		states["checks"].State != capabilityUnavailable || states["statuses"].State != capabilityUnavailable ||
		!strings.Contains(states["checks"].Detail, "Grant Checks: Read-only") ||
		report.SettingsURL != "https://github.com/settings/installations/456" || report.RepositorySelection != "selected" {
		t.Fatalf("app report = %#v", report)
	}
	encoded, _ := json.Marshal(report)
	if strings.Contains(string(encoded), "ghs_") || strings.Contains(string(encoded), "BEGIN RSA") {
		t.Fatalf("the report exposes a credential: %s", encoded)
	}
	if missing := client.dispatchPreflight(t.Context()); !strings.Contains(missing, "CI verification needs Checks: Read-only") ||
		strings.Contains(missing, "Issue synchronization") {
		t.Fatalf("preflight = %q", missing)
	}
	if *reads != 1 {
		t.Fatalf("GitHub was asked %d times within the cache window, want 1", *reads)
	}
}

// #720: approving a plan GitHub verifiably cannot deliver is refused before anything is dispatched.
func TestPlanApprovalRefusesWhenTheAppLacksADeliveryPermission(t *testing.T) {
	harness := newGraphHarness(t)
	appInstallation(t, &harness.store.registry.github, `{"contents":"write","pull_requests":"write","statuses":"read"}`)
	plan, _ := harness.propose(harness.reviewedPlan())
	response := harness.call(http.MethodPost, harness.approvePath(plan.Revision), "")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "Checks: Read-only") {
		t.Fatalf("approval without Checks = %d %s", response.Code, response.Body.String())
	}
	if runs := harness.runCount(); runs != 0 {
		t.Fatalf("%d runs were queued for an undeliverable plan", runs)
	}
}
