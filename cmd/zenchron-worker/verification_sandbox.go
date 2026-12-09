package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// verificationSandboxExec is the macOS Seatbelt launcher the worker wraps verification commands in.
const verificationSandboxExec = "/usr/bin/sandbox-exec"

// isolatedVerificationPrefix returns the command prefix that runs a verification command in the worker's isolated
// verification environment, or nil where Seatbelt is unavailable. The commands run the candidate's code, so they get
// what an agent's sandbox gives plus loopback networking, which listener-based tests need: no confidential roots, no
// other runs' files, writes only to the run's worktree and temporary directory, and no network except loopback.
// Loopback stays open to every local listener: Seatbelt cannot tell which process owns a port, and its per-port
// rules proved unreliable (docs/architecture/run-loopback-networking.md).
func isolatedVerificationPrefix(workspace runWorkspace) ([]string, error) {
	if !claudeSandboxAvailable() {
		return nil, nil
	}
	profile, err := verificationProfile(workspace)
	if err != nil {
		return nil, err
	}
	return []string{verificationSandboxExec, "-p", profile}, nil
}

var errUnquotablePath = errors.New("path cannot be written into a sandbox profile")

// verificationProfile is the Seatbelt profile for one run's verification. In Seatbelt the last matching rule wins.
func verificationProfile(workspace runWorkspace) (string, error) {
	if workspace.tempDir == "" {
		return "", errors.New("the run has no temporary directory for its isolated verification")
	}
	var profile strings.Builder
	profile.WriteString("(version 1)\n(allow default)\n(deny network*)\n" +
		"(allow network-bind network-inbound (local ip \"localhost:*\"))\n" +
		"(allow network-outbound (remote ip \"localhost:*\"))\n")
	own := []string{workspace.path, workspace.tempDir}
	rules := []struct {
		action string
		paths  []string
	}{
		{"deny file-read*", workspace.denyPaths},
		{"allow file-read*", append(slices.Clone(own), workspace.readPaths...)},
		{"deny file-write*", []string{"/"}},
		{"allow file-write*", append(own, "/dev")},
		{"deny file-write*", workspace.readPaths},
	}
	for _, rule := range rules {
		for _, path := range rule.paths {
			for _, name := range pathNames(path) {
				if !filepath.IsAbs(name) || strings.ContainsAny(name, "\"\\") || strings.ContainsFunc(name, isControl) {
					return "", fmt.Errorf("%w: %q", errUnquotablePath, name)
				}
				fmt.Fprintf(&profile, "(%s (subpath \"%s\"))\n", rule.action, name)
			}
		}
	}
	// Other runs' locations are denied last, so nothing above re-allows them.
	for _, pattern := range workspace.denyPatterns {
		for _, expression := range isolationPatternRegex(pattern) {
			fmt.Fprintf(&profile, "(deny file-read* file-write* (regex #\"%s\"))\n", expression)
		}
	}
	return profile.String(), nil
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
