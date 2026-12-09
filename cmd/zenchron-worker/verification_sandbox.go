package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// verificationSandboxExec is the macOS Seatbelt launcher the worker wraps verification commands in.
const verificationSandboxExec = "/usr/bin/sandbox-exec"

// isolatedVerificationPrefix returns the command prefix that runs a verification command in the worker's isolated
// verification environment. On macOS a missing Seatbelt is an error, never unconfined verification; elsewhere it
// returns nil, because verification is not confined there yet (#815). The commands run the candidate's code, so they get
// the filesystem limits an agent's sandbox has: no confidential roots, no other runs' files, writes only to the run's
// worktree, its temporary directory and /dev, and the trusted Git metadata read-only. They also cannot reach the SSH
// agent or the keychain. Otherwise networking stays what it was before this sandbox (#815, #862).
func isolatedVerificationPrefix(workspace runWorkspace) ([]string, error) {
	launcher, err := verificationLauncher(runtime.GOOS, exec.LookPath)
	if launcher == "" || err != nil {
		return nil, err
	}
	profile, err := verificationProfile(workspace)
	if err != nil {
		return nil, err
	}
	return []string{launcher, "-p", profile}, nil
}

var errVerificationSandboxUnavailable = errors.New("the isolated verification environment is unavailable")

// verificationLauncher is the Seatbelt launcher on macOS, an error when macOS lacks it, and "" on other systems.
func verificationLauncher(goos string, lookPath func(string) (string, error)) (string, error) {
	if goos != "darwin" {
		return "", nil
	}
	if _, err := lookPath(verificationSandboxExec); err != nil {
		return "", fmt.Errorf("%w: %v", errVerificationSandboxUnavailable, err)
	}
	return verificationSandboxExec, nil
}

// launchdAgentSockets match the per-session launchd listener sockets, such as the SSH agent's; macOS has used both
// directories. keychainServices are the Mach services that serve keychain items.
const launchdAgentSockets = `(deny network-outbound (regex #"^/private/tmp/com\.apple\.launchd\.[^/]+/Listeners$"))
(deny network-outbound (regex #"^/private/var/run/com\.apple\.launchd\.[^/]+/Listeners$"))
`
const keychainServices = `(deny mach-lookup (global-name "com.apple.SecurityServer") (global-name-prefix "com.apple.securityd"))
`

// sshAgentSockets are the SSH agent sockets the worker sees, in its own environment and the run's.
func sshAgentSockets(environment []string) []string {
	var sockets []string
	for _, entry := range append(slices.Clone(environment), "SSH_AUTH_SOCK="+os.Getenv("SSH_AUTH_SOCK")) {
		if socket, found := strings.CutPrefix(entry, "SSH_AUTH_SOCK="); found && socket != "" {
			sockets = append(sockets, socket)
		}
	}
	return sockets
}

func quotablePath(name string) error {
	if !filepath.IsAbs(name) || strings.ContainsAny(name, "\"\\") || strings.ContainsFunc(name, isControl) {
		return fmt.Errorf("%w: %q", errUnquotablePath, name)
	}
	return nil
}

var errUnquotablePath = errors.New("path cannot be written into a sandbox profile")

// verificationProfile is the Seatbelt profile for one run's verification. In Seatbelt the last matching rule wins.
func verificationProfile(workspace runWorkspace) (string, error) {
	if workspace.tempDir == "" {
		return "", errors.New("the run has no temporary directory for its isolated verification")
	}
	var profile strings.Builder
	profile.WriteString("(version 1)\n(allow default)\n")
	own := []string{workspace.path, workspace.tempDir}
	rules := []struct {
		action, filter string
		paths          []string
	}{
		{"deny file-read*", "subpath", workspace.denyPaths},
		{"allow file-read*", "subpath", append(slices.Clone(own), workspace.readPaths...)},
		{"allow file-read*", "subpath", worktreeGitMetadata(workspace)},
		{"allow file-read-metadata", "literal", gitMetadataAncestors(workspace)},
		{"deny file-write*", "subpath", []string{"/"}},
		{"allow file-write*", "subpath", append(own, "/dev")},
		{"deny file-write*", "subpath", workspace.readPaths},
	}
	for _, rule := range rules {
		for _, path := range rule.paths {
			for _, name := range pathNames(path) {
				if err := quotablePath(name); err != nil {
					return "", err
				}
				fmt.Fprintf(&profile, "(%s (%s \"%s\"))\n", rule.action, rule.filter, name)
			}
		}
	}
	// Other runs' locations are denied last, so nothing above re-allows them.
	for _, pattern := range workspace.denyPatterns {
		for _, expression := range isolationPatternRegex(pattern) {
			fmt.Fprintf(&profile, "(deny file-read* file-write* (regex #\"%s\"))\n", expression)
		}
	}
	profile.WriteString(launchdAgentSockets + keychainServices)
	for _, socket := range sshAgentSockets(workspace.environment) {
		for _, name := range pathNames(socket) {
			if err := quotablePath(name); err != nil {
				return "", err
			}
			fmt.Fprintf(&profile, "(deny network-outbound (literal \"%s\"))\n", name)
		}
	}
	return profile.String(), nil
}

// worktreeGitMetadata is what Git in this run's worktree reads from the checkout's common Git directory: objects,
// refs, configuration, HEAD, packed refs, excludes and this worktree's own administrative directory. Hooks and
// other worktrees' directories stay unreadable. Subpath rules cover files too, so a missing entry is harmless.
func worktreeGitMetadata(workspace runWorkspace) []string {
	if workspace.checkoutGitDir == "" {
		return nil
	}
	var paths []string
	for _, name := range []string{"objects", "refs", "config", "HEAD", "packed-refs", "info",
		filepath.Join("worktrees", filepath.Base(workspace.path))} {
		paths = append(paths, filepath.Join(workspace.checkoutGitDir, name))
	}
	return paths
}

// gitMetadataAncestors are the directories above the readable Git metadata. Git resolves its paths through them, so it
// needs their metadata (existence and attributes), not their listings or contents.
func gitMetadataAncestors(workspace runWorkspace) []string {
	if workspace.checkoutGitDir == "" {
		return nil
	}
	var ancestors []string
	for directory := filepath.Join(workspace.checkoutGitDir, "worktrees"); ; directory = filepath.Dir(directory) {
		ancestors = append(ancestors, directory)
		if directory == filepath.Dir(directory) {
			return ancestors
		}
	}
}

func isControl(character rune) bool { return character < 0x20 || character == 0x7f }

// pathNames is a path under its own name and its resolved name: Seatbelt matches the resolved one.
func pathNames(path string) []string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != path {
		return []string{path, resolved}
	}
	return []string{path}
}

// isolationPatternRegex turns a runIsolationPatterns glob "dir/prefix[others]*" into anchored regular expressions for
// that entry and everything below it, under each name of dir. The "/**" companions add nothing and yield none.
func isolationPatternRegex(pattern string) []string {
	if strings.HasSuffix(pattern, "/**") || !strings.HasSuffix(pattern, "]*") {
		return nil
	}
	prefix, class, found := strings.Cut(strings.TrimSuffix(pattern, "*"), "[")
	slash := strings.LastIndex(prefix, "/")
	if !found || slash < 0 {
		return nil
	}
	var expressions []string
	for _, directory := range pathNames(prefix[:slash]) {
		expressions = append(expressions, "^"+regexp.QuoteMeta(directory+prefix[slash:])+"["+class)
	}
	return expressions
}
