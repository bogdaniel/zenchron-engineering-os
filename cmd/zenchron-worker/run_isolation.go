package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// isolationIDAlphabet is the alphabet of run and project IDs, the only names the worker creates in the
// worktrees root and the npm cache root besides this run's own entries. Only the worker creates entries
// there: a sandboxed agent can write only inside its worktree and the temporary directory.
const isolationIDAlphabet = "0123456789abcdef"

// runTempDirectory is the run's own temporary directory, the only place outside its worktree the sandbox
// lets it write. Its name starts with the run ID, so other runs' patterns deny it.
func runTempDirectory(worktree string) string { return worktree + ".tmp" }

// artifactWorkspace is the sandbox of a test or refutation agent, which writes its artifacts and nothing else (#1040). It
// writes only its artifact directory and that directory's temporary directory. The candidate checkout, its Git metadata
// included, is readable but never writable; protected locations such as the oracle store are neither readable nor
// writable. Other runs' locations are denied through denyPatterns, as for every run. Seatbelt enforces these rules on
// macOS only: elsewhere verification is unconfined (#815), so this workspace is not isolation there.
// ponytail: the candidate's Git directory is read-only with the rest of the checkout; a run that must write Git metadata
// needs its own owner.
func artifactWorkspace(artifactDir, candidate string, protected, denyPatterns []string) (runWorkspace, error) {
	for _, path := range append([]string{artifactDir, candidate}, protected...) {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return runWorkspace{}, fmt.Errorf("%w: %q is not a clean absolute path", errUnsafeRunLocation, path)
		}
	}
	temporary := runTempDirectory(artifactDir)
	if overlapping(artifactDir, candidate) || overlapping(temporary, candidate) {
		return runWorkspace{}, fmt.Errorf("%w: the artifact directory %q overlaps the candidate checkout %q",
			errUnsafeRunLocation, artifactDir, candidate)
	}
	for _, location := range protected {
		if overlapping(artifactDir, location) || overlapping(temporary, location) || overlapping(candidate, location) {
			return runWorkspace{}, fmt.Errorf("%w: a protected location %q overlaps the artifact workspace",
				errUnsafeRunLocation, location)
		}
	}
	return runWorkspace{path: artifactDir, tempDir: temporary, readPaths: []string{candidate},
		denyPaths: slices.Clone(protected), denyPatterns: slices.Clone(denyPatterns)}, nil
}

// overlapping reports whether one path is the other or lies inside it.
func overlapping(left, right string) bool {
	return strings.HasPrefix(left+string(filepath.Separator), right+string(filepath.Separator)) ||
		strings.HasPrefix(right+string(filepath.Separator), left+string(filepath.Separator))
}

// runGoCache is the Go build cache inside a run's temporary directory.
func runGoCache(temporary string) string { return filepath.Join(temporary, "gocache") }

// agentEnvironment is what the provider's environment adds for a run: its own Git directory, its own
// temporary directory, and the project's offline npm cache.
func agentEnvironment(worktree, npmCache string) []string {
	temporary := runTempDirectory(worktree)
	// Go's build cache defaults to the home directory, which the sandbox denies; inside the run's own temporary directory
	// it is writable, private to the run and removed with it, so agents can run go build and go test (#815).
	environment := append(agentGitEnvironment(worktree), "TMPDIR="+temporary, "TMP="+temporary, "TEMP="+temporary,
		"GOCACHE="+runGoCache(temporary))
	return append(environment, npmOfflineEnvironment(npmCache)...)
}

// ensurePrivateDirectory creates a directory the worker writes and grants to the sandbox, and refuses it
// when another user owns it, may enter it, or replaced it with a symbolic link.
func ensurePrivateDirectory(directory string) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", directory, err)
	}
	return requirePrivateDirectory(directory)
}

// errUnsafeRunLocation refuses a run whose location the sandbox rules cannot isolate.
var errUnsafeRunLocation = errors.New("unsafe run location")

// npmCacheRoot holds one offline npm cache per project, beside the worktrees root. It must not be inside
// the root: Seatbelt cannot evaluate deny patterns for nested directories ("too many levels of backtracking").
func npmCacheRoot(root string) string { return root + "-npm-caches" }

// runIsolationPatterns returns sandbox deny patterns that cover every run location in the worktrees root
// except this run's (its worktree, Git directory, and ownership files all start with the run ID), and
// every project's npm cache except this project's. Both sandboxes evaluate the patterns when a path is
// opened, so a run location created after the run started is denied too. The root itself stays readable,
// which Git and npm need to resolve the worktree's path, so the names in it can be listed. Neither sandbox
// supports a negated character class, so each pattern lists the other ID characters at one position.
func runIsolationPatterns(root, projectID, runID string) ([]string, error) {
	if !validID(projectID) || !validID(runID) || projectID != strings.ToLower(projectID) || runID != strings.ToLower(runID) {
		return nil, fmt.Errorf("%w: invalid project or run id", errUnsafeRunLocation)
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || strings.ContainsAny(root, "*?[]{}\\!") {
		return nil, fmt.Errorf("%w: the worktrees root %q is not a clean absolute path without glob characters",
			errUnsafeRunLocation, root)
	}
	return append(otherIDPatterns(root, runID), otherIDPatterns(npmCacheRoot(root), projectID)...), nil
}

// otherIDPatterns matches every entry of directory, and everything below it, whose name starts like an ID
// but not like id: it agrees with id up to some position and has another ID character there.
func otherIDPatterns(directory, id string) []string {
	patterns := make([]string, 0, 2*len(id))
	for position, character := range id {
		others := strings.ReplaceAll(isolationIDAlphabet, string(character), "")
		pattern := filepath.Join(directory, id[:position]+"["+others+"]*")
		patterns = append(patterns, pattern, pattern+"/**")
	}
	return patterns
}

// validateRunRoot refuses a worktrees root inside a confidential location: the sandboxes could not let a
// run resolve its own path there without opening the location, and neither can express that live.
func validateRunRoot(root string, confidential []string) error {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("%w: resolve the worktrees root: %v", errUnsafeRunLocation, err)
	}
	if resolved != root {
		return fmt.Errorf("%w: the worktrees root %q is reached through a symbolic link; use %q", errUnsafeRunLocation, root, resolved)
	}
	for _, location := range confidential {
		if strings.HasPrefix(root+string(filepath.Separator), location+string(filepath.Separator)) {
			return fmt.Errorf("%w: the worktrees root %q is inside the confidential location %q; "+
				"set ZENCHRON_WORKTREES_ROOT outside home directories, checkouts, and CLI configuration", errUnsafeRunLocation, root, location)
		}
	}
	return nil
}
