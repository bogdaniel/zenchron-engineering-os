package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const npmLockfileName = "package-lock.json"

// errNpmCacheUnavailable fails a run whose repository declares npm dependencies that could not be cached.
var errNpmCacheUnavailable = errors.New("offline npm cache unavailable")

// prepareOfflineNpmCache fills the project's npm cache with every package the base commit's lockfiles
// name, so a sandboxed agent, which has no network, can run npm ci --offline. Only the base commit's
// package.json and lockfile are used, never the run's own changes, and npm checks every package against
// the lockfile's integrity hash. No user or project .npmrc is read, so no registry credential enters the
// cache, and install scripts do not run. A lockfile already cached is skipped.
// ponytail: a lockfile that needs a private registry cannot be cached; add per-repository registry
// configuration if one does.
//
// A repository verified in the VM also gets the Linux guest's platform-specific packages (#873): npm installs only the
// host's optional binaries, such as esbuild's, and the network-less guest cannot download its own.
func prepareOfflineNpmCache(ctx context.Context, checkout, baseCommit, cache string, forGuest bool) error {
	listing, err := gitOutput(ctx, "-C", checkout, "ls-tree", "-r", "-z", "--name-only", baseCommit)
	if err != nil {
		return fmt.Errorf("%w: list the base commit: %v", errNpmCacheUnavailable, err)
	}
	for _, name := range strings.Split(listing, "\x00") {
		if path.Base(name) != npmLockfileName || strings.Contains("/"+name, "/node_modules/") {
			continue
		}
		platforms := [][]string{nil}
		if forGuest {
			platforms = append(platforms, guestNpmPlatform)
		}
		for _, platform := range platforms {
			if err := cacheNpmLockfile(ctx, checkout, baseCommit, path.Dir(name), cache, platform); err != nil {
				return fmt.Errorf("%w: %s: %v", errNpmCacheUnavailable, name, err)
			}
		}
	}
	return nil
}

// guestNpmPlatform selects the verification VM's packages: a glibc Linux guest on the host's architecture.
var guestNpmPlatform = []string{"--os=linux", "--cpu=" + runtime.GOARCH, "--libc=glibc"}

// cacheNpmLockfile caches one lockfile's packages for the host, or for the platform its npm flags select.
func cacheNpmLockfile(ctx context.Context, checkout, baseCommit, directory, cache string, platform []string) error {
	files := map[string]string{}
	for _, name := range []string{"package.json", npmLockfileName} {
		content, err := gitOutput(ctx, "-C", checkout, "show", baseCommit+":"+path.Join(directory, name))
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		files[name] = content
	}
	digest := sha256.Sum256([]byte(files[npmLockfileName]))
	marker := filepath.Join(cache, ".zenchron-cached-"+hex.EncodeToString(digest[:]))
	if platform != nil {
		marker += "-guest"
	}
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return fmt.Errorf("create the cache: %w", err)
	}
	// Inside the project's cache, which only this project's runs may read, not the shared temporary directory.
	scratch, err := os.MkdirTemp(cache, ".provision-")
	if err != nil {
		return fmt.Errorf("create a scratch directory: %w", err)
	}
	defer os.RemoveAll(scratch)
	// Empty user and global configuration; npm refuses one file for both.
	files["empty-user.npmrc"], files["empty-global.npmrc"] = "", ""
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(scratch, name), []byte(content), 0o600); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	arguments := append([]string{"ci", "--ignore-scripts", "--no-audit", "--no-fund", "--prefer-offline",
		"--cache", cache, "--userconfig", filepath.Join(scratch, "empty-user.npmrc"),
		"--globalconfig", filepath.Join(scratch, "empty-global.npmrc")}, platform...)
	install := exec.CommandContext(ctx, "npm", arguments...)
	install.Dir, install.Env = scratch, npmProvisionEnvironment(os.Environ())
	if output, err := install.CombinedOutput(); err != nil {
		return fmt.Errorf("npm ci: %w: %s", err, strings.TrimSpace(truncateText(string(output), 2000)))
	}
	return os.WriteFile(marker, nil, 0o600)
}

// npmProvisionEnvironment drops npm settings and tokens from the worker's environment, so neither a
// registry credential nor a different cache or registry reaches the provisioning npm.
func npmProvisionEnvironment(environment []string) []string {
	var kept []string
	for _, entry := range providerEnvironment(environment) {
		if !strings.HasPrefix(strings.ToLower(entry), "npm_config_") {
			kept = append(kept, entry)
		}
	}
	return kept
}

// nodeInsideConfidentialLocation reports whether the Node.js on the worker's PATH is installed inside a
// confidential location, such as nvm's in the home directory. Node resolves its own path on start, which
// the sandbox refuses there, so sandboxed commands cannot run npm.
func nodeInsideConfidentialLocation(confidential []string) bool {
	node, err := exec.LookPath("node")
	if err != nil {
		return false
	}
	resolved, err := filepath.EvalSymlinks(node)
	if err != nil {
		return false
	}
	for _, location := range confidential {
		if strings.HasPrefix(resolved, location+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// npmOfflineEnvironment points npm in the sandbox at the project's read-only cache, offline, without
// user configuration, log files in the cache, or update checks.
func npmOfflineEnvironment(cache string) []string {
	return []string{"npm_config_cache=" + cache, "npm_config_offline=true", "npm_config_userconfig=" + os.DevNull,
		"npm_config_logs_max=0", "npm_config_update_notifier=false", "npm_config_audit=false", "npm_config_fund=false"}
}
