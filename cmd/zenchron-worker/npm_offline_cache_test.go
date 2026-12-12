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
	if err := prepareOfflineNpmCache(context.Background(), checkout, "main", cache, false); err != nil {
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
	if err := prepareOfflineNpmCache(context.Background(), checkout, "main", cache, false); !errors.Is(err, errNpmCacheUnavailable) ||
		!strings.Contains(err.Error(), "web/package-lock.json") {
		t.Errorf("a lockfile npm cannot install gave %v, want an unavailable cache naming it", err)
	}
}

// #873: a repository verified in the VM also caches the Linux guest's platform packages, so the network-less guest's
// npm ci finds optional binaries such as esbuild's; a host-only repository caches only the host's.
func TestOfflineNpmCacheAlsoCachesTheGuestPlatformForVMVerification(t *testing.T) {
	checkout, _, _ := newRunCheckout(t)
	for name, content := range map[string]string{"package.json": `{"name":"fixture","version":"1.0.0"}`,
		"package-lock.json": emptyLockfile} {
		if err := os.WriteFile(filepath.Join(checkout, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, checkout, "add", ".")
	runGit(t, checkout, "commit", "-m", "lockfile")
	// npm is the external tool here: a stand-in records how it is called.
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	if err := os.WriteFile(filepath.Join(bin, "npm"), []byte("#!/bin/sh\necho \"$*\" >> "+calls+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, forGuest := range []bool{false, true} {
		cache := filepath.Join(t.TempDir(), "cache")
		os.Remove(calls)
		if err := prepareOfflineNpmCache(context.Background(), checkout, "main", cache, forGuest); err != nil {
			t.Fatal(err)
		}
		recorded, _ := os.ReadFile(calls)
		lines := strings.Split(strings.TrimSpace(string(recorded)), "\n")
		guestCalls := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "--os=linux") }) >= 0
		markers, _ := filepath.Glob(filepath.Join(cache, ".zenchron-cached-*"))
		if forGuest && (len(lines) != 2 || !guestCalls || len(markers) != 2) ||
			!forGuest && (len(lines) != 1 || guestCalls || len(markers) != 1) {
			t.Fatalf("for guest %v: npm calls %q, markers %v", forGuest, lines, markers)
		}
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
