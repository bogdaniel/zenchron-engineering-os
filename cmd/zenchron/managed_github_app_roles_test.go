package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The configure command keeps its current command line for engineering and selects a role with --role.
func TestConfigureGitHubAppDefaultRoleIsEngineering(t *testing.T) {
	arguments := []string{"--app-id", "101", "--installation-id", "201", "--private-key", "/keys/app.pem"}
	role, values, err := parseConfigureGitHubAppArguments(arguments)
	if err != nil || role != gitHubRoleEngineering || values["ZENCHRON_GITHUB_APP_ID"] != "101" ||
		values["ZENCHRON_GITHUB_INSTALLATION_ID"] != "201" || values["ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH"] != "/keys/app.pem" {
		t.Fatalf("default configure = %s %v %v", role, values, err)
	}
	for _, test := range []struct {
		role gitHubRole
		key  string
	}{{gitHubRoleReview, "ZENCHRON_GITHUB_REVIEW_APP_ID"}, {gitHubRoleIntegration, "ZENCHRON_GITHUB_INTEGRATION_APP_ID"}} {
		role, values, err := parseConfigureGitHubAppArguments(append([]string{"--role", string(test.role)}, arguments...))
		if err != nil || role != test.role || values[test.key] != "101" || values["ZENCHRON_GITHUB_APP_ID"] != "" {
			t.Fatalf("--role %s = %s %v %v", test.role, role, values, err)
		}
	}
	if _, _, err := parseConfigureGitHubAppArguments(append([]string{"--role", "/sensitive/admin"}, arguments...)); err == nil ||
		strings.Contains(err.Error(), "/sensitive") {
		t.Fatalf("unknown role = %v; want a value-free refusal", err)
	}
}

// Every configured role's key is copied into the managed home; a partial role or a role sharing another's App is
// refused without echoing values.
func TestManagedGitHubAppRolesNormalizeSeparately(t *testing.T) {
	home := filepath.Join(t.TempDir(), "installation")
	engineeringKey := writeManagedAppTestKey(t, t.TempDir(), 0o600)
	reviewKey := writeManagedAppTestKey(t, t.TempDir(), 0o600)
	environment := map[string]string{
		"ZENCHRON_GITHUB_APP_ID": "101", "ZENCHRON_GITHUB_INSTALLATION_ID": "201", "ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH": engineeringKey,
		"ZENCHRON_GITHUB_REVIEW_APP_ID": "102", "ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": "202",
		"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH": reviewKey,
	}
	normalized, configured, err := normalizeManagedGitHubAppEnvironment(home, environment)
	if err != nil || !configured {
		t.Fatalf("normalize = %v %v", configured, err)
	}
	reviewPath := normalized["ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH"]
	if normalized["ZENCHRON_GITHUB_REVIEW_APP_ID"] != "102" || filepath.Dir(reviewPath) != home ||
		reviewPath == normalized["ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH"] || normalized["ZENCHRON_GITHUB_INTEGRATION_APP_ID"] != "" {
		t.Fatalf("normalized roles = %v", normalized)
	}
	for name, change := range map[string]map[string]string{
		"partial review":      {"ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": ""},
		"review shares an ID": {"ZENCHRON_GITHUB_REVIEW_APP_ID": "101"},
	} {
		changed := map[string]string{}
		for key, value := range environment {
			changed[key] = value
		}
		for key, value := range change {
			changed[key] = value
		}
		_, _, err := normalizeManagedGitHubAppEnvironment(home, changed)
		if err == nil || !strings.Contains(err.Error(), "review") || strings.Contains(err.Error(), "101") ||
			strings.Contains(err.Error(), "/") {
			t.Fatalf("%s: error = %v", name, err)
		}
	}
}

// A stopped reinstall keeps every role's saved settings over transient shell values.
func TestLaunchEnvironmentPreservesGitHubAppRoleSettings(t *testing.T) {
	userHome, managed, plist := managedGitHubAppTestSetup(t)
	t.Setenv("HOME", userHome)
	t.Setenv("ZENCHRON_MANAGED_HOME", managed)
	clearGitHubRoleEnvironment(t)
	t.Setenv("ZENCHRON_GITHUB_REVIEW_APP_ID", "999")
	t.Setenv("ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID", "998")
	t.Setenv("ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH", writeManagedAppTestKey(t, t.TempDir(), 0o600))
	contents := renderLaunchAgent("entrypoint", userHome, filepath.Join(managed, "logs"), map[string]string{
		"PATH": "/usr/bin:/bin", "ZENCHRON_GITHUB_REVIEW_APP_ID": "102", "ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": "202",
		"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH": writeManagedAppTestKey(t, t.TempDir(), 0o600),
		"ZENCHRON_GITHUB_INTEGRATION_APP_ID":          "103", "ZENCHRON_GITHUB_INTEGRATION_INSTALLATION_ID": "203",
		"ZENCHRON_GITHUB_INTEGRATION_APP_PRIVATE_KEY_PATH": writeManagedAppTestKey(t, t.TempDir(), 0o600),
	})
	if err := os.WriteFile(plist, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	environment, err := launchEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if environment["ZENCHRON_GITHUB_REVIEW_APP_ID"] != "102" || environment["ZENCHRON_GITHUB_INTEGRATION_INSTALLATION_ID"] != "203" {
		t.Fatalf("reinstall lost saved role settings: %v", environment)
	}
	for _, key := range []string{"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH", "ZENCHRON_GITHUB_INTEGRATION_APP_PRIVATE_KEY_PATH"} {
		if filepath.Dir(environment[key]) != managed {
			t.Fatalf("%s was not copied into the managed home", key)
		}
	}
}

// Status reports each role's configuration and key separately.
func TestManagedGitHubAppStatusReportsEachRole(t *testing.T) {
	userHome, managed, plist := managedGitHubAppTestSetup(t)
	t.Setenv("HOME", userHome)
	contents := renderLaunchAgent("entrypoint", userHome, filepath.Join(managed, "logs"), map[string]string{
		"ZENCHRON_GITHUB_REVIEW_APP_ID": "102", "ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": "202",
		"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH": writeManagedAppTestKey(t, t.TempDir(), 0o600),
		"ZENCHRON_GITHUB_INTEGRATION_APP_ID":          "103",
	})
	if err := os.WriteFile(plist, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	got := map[gitHubRole]managedGitHubAppRoleDiagnostic{}
	for _, diagnostic := range inspectManagedGitHubAppRoles() {
		got[diagnostic.Role] = diagnostic
	}
	if got[gitHubRoleEngineering].Configuration != "missing" || got[gitHubRoleReview].Configuration != "present" ||
		got[gitHubRoleReview].Key != "readable" || got[gitHubRoleIntegration].Configuration != "invalid" {
		t.Fatalf("role diagnostics = %#v", got)
	}
	if text := formatGitHubAppRoleDiagnostic(got[gitHubRoleReview]); !strings.Contains(text, "Review GitHub App") ||
		strings.Contains(text, "102") || strings.Contains(text, "/") {
		t.Fatalf("role status = %q", text)
	}
}

// A refused configuration leaves no key in the managed home: the merged roles, and the roles of one environment, are
// checked before any key is copied.
func TestGitHubAppConfigurationRefusesBeforeCopyingKeys(t *testing.T) {
	userHome, managed, plist := managedGitHubAppTestSetup(t)
	t.Setenv("HOME", userHome)
	contents := renderLaunchAgent("entrypoint", userHome, filepath.Join(managed, "logs"), map[string]string{
		"ZENCHRON_GITHUB_REVIEW_APP_ID": "102", "ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": "202",
		"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH": writeManagedAppTestKey(t, t.TempDir(), 0o600),
	})
	if err := os.WriteFile(plist, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	integration := map[string]string{"ZENCHRON_GITHUB_INTEGRATION_APP_ID": "0102",
		"ZENCHRON_GITHUB_INTEGRATION_INSTALLATION_ID":      "203",
		"ZENCHRON_GITHUB_INTEGRATION_APP_PRIVATE_KEY_PATH": writeManagedAppTestKey(t, t.TempDir(), 0o600)}
	if _, err := mergeConfiguredGitHubAppRole(managed, integration); err == nil || !strings.Contains(err.Error(), "share one App ID") {
		t.Fatalf("configure with the review App's ID = %v", err)
	}
	shared := map[string]string{"ZENCHRON_GITHUB_APP_ID": "101", "ZENCHRON_GITHUB_INSTALLATION_ID": "201",
		"ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH": writeManagedAppTestKey(t, t.TempDir(), 0o600),
		"ZENCHRON_GITHUB_REVIEW_APP_ID":        "101", "ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": "202",
		"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH": writeManagedAppTestKey(t, t.TempDir(), 0o600)}
	if _, _, err := normalizeManagedGitHubAppEnvironment(managed, shared); err == nil {
		t.Fatal("two roles sharing an App ID were normalized")
	}
	copied, err := filepath.Glob(filepath.Join(managed, "github-app-*.pem"))
	if err != nil || len(copied) != 0 {
		t.Fatalf("refused configuration copied keys into the managed home: %v %v", copied, err)
	}
	integration["ZENCHRON_GITHUB_INTEGRATION_APP_ID"] = "103"
	merged, err := mergeConfiguredGitHubAppRole(managed, integration)
	if err != nil || merged["ZENCHRON_GITHUB_REVIEW_APP_ID"] != "102" ||
		filepath.Dir(merged["ZENCHRON_GITHUB_INTEGRATION_APP_PRIVATE_KEY_PATH"]) != managed {
		t.Fatalf("valid integration configure = %v %v", merged, err)
	}
}

// Every role's IDs and source key are checked before any key is copied, so a later role's bad ID or key leaves no
// earlier role's key behind.
func TestManagedGitHubAppRefusesInvalidLaterRoleBeforeCopyingKeys(t *testing.T) {
	sharedKey := writeManagedAppTestKey(t, t.TempDir(), 0o600)
	if err := os.Chmod(sharedKey, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, review := range map[string][2]string{
		"bad review App ID": {"abc", writeManagedAppTestKey(t, t.TempDir(), 0o600)},
		"shared review key": {"102", sharedKey},
	} {
		home := filepath.Join(t.TempDir(), "installation")
		environment := map[string]string{
			"ZENCHRON_GITHUB_APP_ID": "101", "ZENCHRON_GITHUB_INSTALLATION_ID": "201",
			"ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH": writeManagedAppTestKey(t, t.TempDir(), 0o600),
			"ZENCHRON_GITHUB_REVIEW_APP_ID":        review[0], "ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID": "202",
			"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH": review[1],
		}
		if _, _, err := normalizeManagedGitHubAppEnvironment(home, environment); err == nil {
			t.Fatalf("%s: configuration was normalized", name)
		}
		copied, err := filepath.Glob(filepath.Join(home, "github-app-*.pem"))
		if err != nil || len(copied) != 0 {
			t.Fatalf("%s: refused configuration copied keys into the managed home: %v %v", name, copied, err)
		}
	}
}
