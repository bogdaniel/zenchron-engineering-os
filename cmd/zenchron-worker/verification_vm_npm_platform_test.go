package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #873 in the real guest (skipped without ZENCHRON_TEST_VERIFICATION_IMAGE; provisioning needs the npm registry): the
// dashboard's lockfile, cached for the guest as well as the host, installs offline in the network-less Linux guest,
// including esbuild's linux binary, which the host's install alone does not cache.
func TestVerificationVMInstallsTheGuestPlatformPackagesOffline(t *testing.T) {
	files := map[string]string{}
	for _, name := range []string{"package.json", "package-lock.json"} {
		content, err := os.ReadFile(filepath.Join("..", "..", "dashboard", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(content)
	}
	fixture := newVMFixture(t, verificationRunID, files)
	cache := filepath.Join(t.TempDir(), "npm-cache")
	if err := prepareOfflineNpmCache(context.Background(), fixture.checkout, "main", cache, true); err != nil {
		t.Fatal(err)
	}
	fixture.workspace.agentEnvironment = []string{"npm_config_cache=" + cache}
	status, err := fixture.verify(context.Background(), 10*time.Minute,
		[]string{"sh", "-c", "npm ci --no-audit --no-fund && node_modules/.bin/esbuild --version"})
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("guest npm ci = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
}
