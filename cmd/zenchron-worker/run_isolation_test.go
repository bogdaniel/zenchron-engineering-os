package main

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// deniedBy reports whether a sandbox deny pattern covers an entry of the patterns' directories. A glob
// segment is matched the way both sandboxes match one path component.
func deniedBy(patterns []string, entry string) bool {
	for _, pattern := range patterns {
		if strings.HasSuffix(pattern, "/**") {
			continue
		}
		if matched, _ := path.Match(pattern, entry); matched {
			return true
		}
	}
	return false
}

func TestRunIsolationPatternsDenyEveryOtherRunAndProjectCache(t *testing.T) {
	const root, project, run = "/var/zenchron/worktrees", "0123456789abcdef0123456789abcdef", "a0000000000000000000000000000001"
	patterns, err := runIsolationPatterns(root, project, run)
	if err != nil {
		t.Fatal(err)
	}
	caches := npmCacheRoot(root)
	for _, own := range []string{run, run + ".git", run + ".owner", run + ".owner.processes"} {
		if deniedBy(patterns, filepath.Join(root, own)) {
			t.Errorf("the run's own entry %s is denied", own)
		}
	}
	if deniedBy(patterns, filepath.Join(caches, project)) || deniedBy(patterns, root) || deniedBy(patterns, caches) {
		t.Error("the run's npm cache or an ancestor of its location is denied")
	}
	for _, other := range []string{"b0000000000000000000000000000001", "a0000000000000000000000000000002",
		"a0000000000000000000000000000001"[:31] + "f", "f0000000000000000000000000000000.git", project + ".lifecycle.lock"} {
		if !deniedBy(patterns, filepath.Join(root, other)) {
			t.Errorf("another run's entry %s is not denied", other)
		}
	}
	if !deniedBy(patterns, filepath.Join(caches, "0123456789abcdef0123456789abcdee")) {
		t.Error("another project's npm cache is not denied")
	}
	for _, pattern := range patterns {
		if !strings.HasSuffix(pattern, "/**") && !slices.Contains(patterns, pattern+"/**") {
			t.Errorf("pattern %s denies an entry but not what is below it", pattern)
		}
	}
	for _, bad := range [][3]string{{root, project, strings.ToUpper(run)}, {"/var/[x]/worktrees", project, run},
		{"relative/worktrees", project, run}, {root, "not-an-id", run}} {
		if _, err := runIsolationPatterns(bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("runIsolationPatterns(%q, %q, %q) accepted a location it cannot isolate", bad[0], bad[1], bad[2])
		}
	}
}

func TestRunRootMustBeOutsideConfidentialLocationsAndPrivate(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, outside := filepath.Join(base, "home"), filepath.Join(base, "runs")
	for _, directory := range []string{filepath.Join(home, "worktrees"), outside} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := validateRunRoot(filepath.Join(home, "worktrees"), []string{home}); err == nil {
		t.Error("a root inside a confidential location was accepted")
	}
	if err := validateRunRoot(outside, []string{home}); err != nil {
		t.Errorf("a root outside confidential locations was refused: %v", err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := validateRunRoot(link, []string{home}); err == nil {
		t.Error("a root reached through a symbolic link was accepted")
	}
	shared := filepath.Join(base, "shared")
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	// The npm cache root sits beside the root; another user's directory or link there is refused.
	elsewhere := filepath.Join(base, "elsewhere")
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	cacheLink := filepath.Join(base, "cache-link")
	if err := os.Symlink(elsewhere, cacheLink); err != nil {
		t.Fatal(err)
	}
	for _, unsafe := range []string{shared, cacheLink} {
		if err := ensurePrivateDirectory(unsafe); err == nil {
			t.Errorf("ensurePrivateDirectory accepted %s", unsafe)
		}
	}
	if err := ensurePrivateDirectory(filepath.Join(outside, "cache", "project")); err != nil {
		t.Errorf("a new private cache directory was refused: %v", err)
	}
	// A blank setting selects the default, and with it the check of the default's shared parent.
	if _, err := resolveWorktreeRoot("   ", filepath.Join(shared, "worktrees")); err == nil || !strings.Contains(err.Error(), shared) {
		t.Errorf("a blank setting skipped the default parent's check: %v", err)
	}
	t.Setenv("ZENCHRON_WORKTREES_ROOT", shared)
	if _, err := worktreeRoot(); err == nil || !strings.Contains(err.Error(), "mode 0700") {
		t.Errorf("a root other users may enter was accepted: %v", err)
	}
	t.Setenv("ZENCHRON_WORKTREES_ROOT", filepath.Join(link, "nested"))
	if root, err := worktreeRoot(); err != nil || root != filepath.Join(outside, "nested") {
		t.Errorf("worktreeRoot() = %q, %v; want the resolved, private root", root, err)
	}
}

// Agents get a Go build cache inside their own run temporary directory: the home directory's default is denied by the
// sandbox, and a shared cache would let one run's builds reach another (#815).
func TestAgentEnvironmentGivesARunPrivateGoBuildCache(t *testing.T) {
	worktree := filepath.Join(t.TempDir(), "0123456789abcdef0123456789abcdef")
	want := "GOCACHE=" + filepath.Join(runTempDirectory(worktree), "gocache")
	if environment := agentEnvironment(worktree, filepath.Join(t.TempDir(), "npm")); !slices.Contains(environment, want) {
		t.Fatalf("agent environment %v lacks %s", environment, want)
	}
}
