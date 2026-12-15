package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// appInstallation configures client to authenticate as a GitHub App whose installation reports permissions.
func appInstallation(t *testing.T, client *gitHubClient, permissions string) *int {
	return appInstallationAnswering(t, client, http.StatusOK, permissions)
}

func appInstallationAnswering(t *testing.T, client *gitHubClient, status int, permissions string) *int {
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
		if status != http.StatusOK {
			http.Error(w, "unavailable", status)
			return
		}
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

// #720: when GitHub cannot report the permissions, they are unknown: approval goes ahead, and the outage is remembered
// briefly instead of slowing every approval.
func TestPlanApprovalProceedsWhenGitHubCannotReportPermissions(t *testing.T) {
	harness := newGraphHarness(t)
	reads := appInstallationAnswering(t, &harness.store.registry.github, http.StatusBadGateway, "")
	report := harness.store.registry.github.capabilities(t.Context())
	for _, capability := range report.Capabilities {
		if capability.State != capabilityUnknown || !strings.Contains(capability.Detail, "could not report") {
			t.Fatalf("capability while GitHub fails = %#v", capability)
		}
	}
	plan, _ := harness.propose(harness.reviewedPlan())
	response := harness.call(http.MethodPost, harness.approvePath(plan.Revision), "")
	if response.Code == http.StatusConflict && strings.Contains(response.Body.String(), "cannot be delivered") {
		t.Fatalf("approval was refused on unknown capabilities: %s", response.Body.String())
	}
	if *reads != 1 {
		t.Fatalf("GitHub was asked %d times during the failure window, want 1", *reads)
	}
}

// fakeRoleApp serves one GitHub App installation: the App, its installation permissions, token minting and the
// repositories it can reach. installationStatus other than 200 makes the installation read fail.
func fakeRoleApp(t *testing.T, appID, slug string, installationStatus int, permissions string, repositories ...string) gitHubClient {
	t.Helper()
	installationID := "9" + appID
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app":
			_, _ = w.Write([]byte(`{"id":` + appID + `,"slug":"` + slug + `"}`))
		case "/app/installations/" + installationID:
			if installationStatus != http.StatusOK {
				http.Error(w, "unavailable", installationStatus)
				return
			}
			_, _ = w.Write([]byte(`{"permissions":` + permissions + `,"repository_selection":"selected",` +
				`"html_url":"https://github.com/settings/installations/` + installationID + `"}`))
		case "/app/installations/" + installationID + "/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_secret` + appID + `","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
		case "/installation/repositories":
			if r.Header.Get("Authorization") != "Bearer ghs_secret"+appID {
				http.Error(w, "Bad credentials", http.StatusUnauthorized)
				return
			}
			items := make([]string, 0, len(repositories))
			for _, repository := range repositories {
				items = append(items, `{"full_name":"`+repository+`"}`)
			}
			_, _ = fmt.Fprintf(w, `{"total_count":%d,"repositories":[%s]}`, len(items), strings.Join(items, ","))
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	return gitHubClient{apiURL: provider.URL, client: provider.Client(),
		appAuth: &gitHubAppAuth{appID: appID, installationID: installationID, privateKeyPath: writeRoleTestKey(t)}}
}

func identityReports(t *testing.T, registry *workerRegistry) (gitHubCapabilityReport, map[gitHubRole]gitHubIdentityReport, string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/github-capabilities", nil)
	request.RemoteAddr = "127.0.0.1:50000"
	response := httptest.NewRecorder()
	registry.gitHubCapabilities(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("capabilities = %d %s", response.Code, response.Body.String())
	}
	var report gitHubCapabilityReport
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	identities := map[gitHubRole]gitHubIdentityReport{}
	for _, identity := range report.Identities {
		identities[identity.Role] = identity
	}
	return report, identities, response.Body.String()
}

// Each control-plane identity reports its actor, permissions against its role's needs, the repositories it reaches
// and the registered projects it cannot reach; review and integration fail closed.
func TestGitHubCapabilitiesReportEachIdentity(t *testing.T) {
	registry := newWorkerRegistry()
	registry.projects["api"] = projectRecord{ID: "api", Name: "API", GitRemote: "github.com/acme/api"}
	registry.projects["web"] = projectRecord{ID: "web", Name: "Web", GitRemote: "github.com/acme/web"}
	registry.github = fakeRoleApp(t, "101", "zenchron-engineering", http.StatusOK,
		`{"contents":"write","issues":"write","pull_requests":"write","checks":"read","statuses":"read"}`, "acme/api", "acme/web")
	registry.githubReview = fakeRoleApp(t, "102", "zenchron-review", http.StatusOK,
		`{"contents":"read","issues":"read","pull_requests":"write","checks":"read","statuses":"read"}`, "acme/api")
	registry.githubIntegration = gitHubClient{}

	report, identities, body := identityReports(t, registry)
	if report.AuthMethod != gitHubAuthMethodApp || len(report.Capabilities) != len(gitHubCapabilityNeeds) || len(identities) != 3 {
		t.Fatalf("top-level engineering report changed: %s", body)
	}
	engineering := identities[gitHubRoleEngineering]
	if engineering.State != "available" || engineering.ActorLogin != "zenchron-engineering[bot]" ||
		len(engineering.Repositories) != 2 || len(engineering.UnreachableProjects) != 0 || engineering.InstallationID != "9101" {
		t.Fatalf("engineering identity = %#v", engineering)
	}
	review := identities[gitHubRoleReview]
	if review.State != capabilityUnavailable || review.ActorLogin != "zenchron-review[bot]" ||
		strings.Join(review.UnreachableProjects, ",") != "github.com/acme/web" ||
		!strings.Contains(review.Fix, "Checks: Read and write") || !strings.Contains(review.ConfigureCommand, "--role review") {
		t.Fatalf("review identity = %#v", review)
	}
	integration := identities[gitHubRoleIntegration]
	if integration.State != "unconfigured" || !strings.Contains(integration.ConfigureCommand, "--role integration") {
		t.Fatalf("integration identity = %#v", integration)
	}
	for _, capability := range integration.Capabilities {
		if capability.State != capabilityUnavailable {
			t.Fatalf("unconfigured integration capability %s is %s, want unavailable", capability.Key, capability.State)
		}
	}
	for _, secret := range []string{"ghs_", "BEGIN RSA", ".pem", "eyJ"} {
		if strings.Contains(body, secret) {
			t.Fatalf("the report exposes %q: %s", secret, body)
		}
	}
}

// When GitHub cannot report a review or integration identity, or its key belongs to another App, the identity is
// unavailable, never unknown.
func TestGitHubIdentityFailsClosedWhenGitHubCannotConfirmIt(t *testing.T) {
	registry := newWorkerRegistry()
	registry.github = gitHubClient{}
	registry.githubReview = fakeRoleApp(t, "102", "zenchron-review", http.StatusBadGateway, "")
	registry.githubIntegration = fakeRoleApp(t, "103", "zenchron-integration", http.StatusOK,
		`{"contents":"write","pull_requests":"write","checks":"read","statuses":"read"}`)
	registry.githubIntegration.appAuth.appID = "104"
	registry.githubIntegration.appAuth.installationID = "9103"

	_, identities, _ := identityReports(t, registry)
	review := identities[gitHubRoleReview]
	if review.State != capabilityUnavailable || len(review.Capabilities) == 0 {
		t.Fatalf("review identity while GitHub fails = %#v", review)
	}
	for _, capability := range review.Capabilities {
		if capability.State != capabilityUnavailable {
			t.Fatalf("review capability %s is %s while GitHub cannot report it; want unavailable", capability.Key, capability.State)
		}
	}
	if integration := identities[gitHubRoleIntegration]; integration.State != capabilityUnavailable || integration.ActorLogin != "" ||
		!strings.Contains(strings.Join(integration.Failures, " "), "different GitHub App") {
		t.Fatalf("integration identity with another App's key = %#v", integration)
	}
	if engineering := identities[gitHubRoleEngineering]; engineering.State != "unconfigured" {
		t.Fatalf("engineering without a credential = %#v", engineering)
	}
}

// Merges are bound to the integration identity when it is configured, so delivery needs the merge capability from it,
// fail closed, and no longer from engineering; without it, engineering's legacy merge capability is still required.
func TestDispatchPreflightUsesMergeBoundIdentity(t *testing.T) {
	const engineeringWithoutMerge = `{"contents":"read","pull_requests":"write","checks":"read","statuses":"read"}`
	const fullMerge = `{"contents":"write","pull_requests":"write","checks":"read","statuses":"read"}`
	for name, test := range map[string]struct {
		engineering string
		integration func(t *testing.T) gitHubClient
		want        string
	}{
		"integration grants merge": {engineeringWithoutMerge, func(t *testing.T) gitHubClient {
			return fakeRoleApp(t, "303", "zenchron-integration", http.StatusOK, fullMerge)
		}, ""},
		"integration lacks merge": {fullMerge, func(t *testing.T) gitHubClient {
			return fakeRoleApp(t, "303", "zenchron-integration", http.StatusOK, engineeringWithoutMerge)
		}, "integration GitHub App cannot be confirmed to grant what merges need: Repository merge needs Contents: Read and write"},
		"integration cannot be read": {fullMerge, func(t *testing.T) gitHubClient {
			return fakeRoleApp(t, "303", "zenchron-integration", http.StatusBadGateway, "")
		}, "integration GitHub App cannot be confirmed"},
		"no integration identity": {engineeringWithoutMerge, func(*testing.T) gitHubClient { return gitHubClient{} },
			"Repository publication and merge needs Contents: Read and write"},
	} {
		t.Run(name, func(t *testing.T) {
			registry := newWorkerRegistry()
			appInstallation(t, &registry.github, test.engineering)
			registry.githubIntegration = test.integration(t)
			got := registry.dispatchPreflight(t.Context())
			if test.want == "" && got != "" || !strings.Contains(got, test.want) {
				t.Fatalf("preflight = %q, want %q", got, test.want)
			}
		})
	}
}

// A configured App ID written with a leading zero names the same App GitHub returns, so it is not a key mismatch.
func TestGitHubIdentityAcceptsAnAppIDWithALeadingZero(t *testing.T) {
	registry := newWorkerRegistry()
	registry.github = gitHubClient{}
	registry.githubReview = fakeRoleApp(t, "102", "zenchron-review", http.StatusOK,
		`{"contents":"read","issues":"read","pull_requests":"write","checks":"write","statuses":"read"}`)
	registry.githubReview.appAuth.appID = "0102"
	registry.githubIntegration = gitHubClient{}

	_, identities, _ := identityReports(t, registry)
	review := identities[gitHubRoleReview]
	if review.ActorLogin != "zenchron-review[bot]" || strings.Contains(strings.Join(review.Failures, " "), "different GitHub App") {
		t.Fatalf("review identity configured as 0102 = %#v", review)
	}
}

// A review identity whose key cannot be read, and an integration identity left unconfigured, leave a working
// engineering identity available, and the roles still pass startup validation.
func TestBrokenOrMissingRoleKeepsEngineeringWorking(t *testing.T) {
	registry := newWorkerRegistry()
	registry.projects["api"] = projectRecord{ID: "api", Name: "API", GitRemote: "github.com/acme/api"}
	registry.github = fakeRoleApp(t, "101", "zenchron-engineering", http.StatusOK,
		`{"contents":"write","issues":"write","pull_requests":"write","checks":"read","statuses":"read"}`, "acme/api")
	unreadableKey := filepath.Join(t.TempDir(), "missing.pem")
	registry.githubReview = gitHubClient{apiURL: registry.github.apiURL, client: registry.github.client,
		appAuth: &gitHubAppAuth{appID: "102", installationID: "9102", privateKeyPath: unreadableKey}}
	registry.githubIntegration = gitHubClient{}

	environment := map[string]string{"ZENCHRON_GITHUB_APP_ID": "101", "ZENCHRON_GITHUB_INSTALLATION_ID": "9101",
		"ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH": registry.github.appAuth.privateKeyPath,
		"ZENCHRON_GITHUB_REVIEW_APP_ID":        "102", "ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": "9102",
		"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH": unreadableKey}
	if err := validateGitHubAppRoles(func(key string) string { return environment[key] }); err != nil {
		t.Fatalf("an unreadable review key refused the engineering configuration: %v", err)
	}
	report, identities, body := identityReports(t, registry)
	if report.AuthMethod != gitHubAuthMethodApp || identities[gitHubRoleEngineering].State != "available" {
		t.Fatalf("engineering with a broken review role: %s", body)
	}
	if identities[gitHubRoleReview].State != capabilityUnavailable || identities[gitHubRoleIntegration].State != "unconfigured" {
		t.Fatalf("review or integration did not fail closed: %s", body)
	}
	if missing := registry.github.dispatchPreflight(context.Background()); missing != "" {
		t.Fatalf("engineering preflight with a broken review role = %q", missing)
	}
}
