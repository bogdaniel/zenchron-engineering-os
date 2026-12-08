package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const emptyLockfile = `{"name":"fixture","version":"1.0.0","lockfileVersion":3,"requires":true,
"packages":{"":{"name":"fixture","version":"1.0.0"}}}`

func TestOfflineNpmCacheIsPreparedFromTheBaseCommitOnly(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is not installed")
	}
	checkout, worktree, _ := newRunCheckout(t)
	for path, content := range map[string]string{"web/package.json": `{"name":"fixture","version":"1.0.0"}`,
		"web/package-lock.json": emptyLockfile, "node_modules/dep/package-lock.json": "not json"} {
		full := filepath.Join(checkout, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, checkout, "add", "-f", ".")
	runGit(t, checkout, "commit", "-m", "lockfiles")
	// The run's own lockfile is not what the cache is prepared from.
	if err := os.WriteFile(filepath.Join(worktree, "package-lock.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A registry setting in the worker's environment must not reach the provisioning npm.
	t.Setenv("NPM_CONFIG_REGISTRY", "http://127.0.0.1:9/unreachable")
	cache := filepath.Join(t.TempDir(), "cache")
	if err := prepareOfflineNpmCache(context.Background(), checkout, "main", cache); err != nil {
		t.Fatal(err)
	}
	markers, _ := filepath.Glob(filepath.Join(cache, ".zenchron-cached-*"))
	if len(markers) != 1 {
		t.Fatalf("cache markers = %v, want one for web/package-lock.json", markers)
	}

	if err := os.WriteFile(filepath.Join(checkout, "web", "package-lock.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, checkout, "commit", "-am", "broken lockfile")
	if err := prepareOfflineNpmCache(context.Background(), checkout, "main", cache); !errors.Is(err, errNpmCacheUnavailable) ||
		!strings.Contains(err.Error(), "web/package-lock.json") {
		t.Errorf("a lockfile npm cannot install gave %v, want an unavailable cache naming it", err)
	}
}

func TestNpmEnvironmentsCarryNoRegistrySettingsOrCredentials(t *testing.T) {
	provision := npmProvisionEnvironment([]string{"PATH=/bin", "NPM_CONFIG_REGISTRY=http://example.invalid",
		"npm_config__authToken=secret", "NPM_TOKEN=secret", "HOME=/home/user"})
	if !slices.Contains(provision, "PATH=/bin") || strings.Contains(strings.Join(provision, " "), "secret") ||
		strings.Contains(strings.Join(provision, " "), "REGISTRY") {
		t.Errorf("provisioning environment = %v", provision)
	}
	offline := strings.Join(npmOfflineEnvironment("/cache/project"), " ")
	for _, want := range []string{"npm_config_cache=/cache/project", "npm_config_offline=true", "npm_config_userconfig=" + os.DevNull} {
		if !strings.Contains(offline, want) {
			t.Errorf("offline environment %q lacks %s", offline, want)
		}
	}
}
