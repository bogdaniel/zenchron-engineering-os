package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #723: the worker applies an admitted candidate built on an older base to a run on the current base; a conflict
// with newer work stays as conflict markers for the agent, and nothing is committed or applied twice.
func TestAdmitCandidateAppliesFinishedWorkToTheCurrentBase(t *testing.T) {
	repository := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(repository, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, repository, "init", "--quiet", "-b", "main")
	runGit(t, repository, "config", "user.name", "Zenchron Test")
	runGit(t, repository, "config", "user.email", "zenchron-test@example.invalid")
	write("shop.go", "catalog\n")
	write("cart.go", "cart\n")
	runGit(t, repository, "add", ".")
	runGit(t, repository, "commit", "--quiet", "-m", "base")
	runGit(t, repository, "checkout", "--quiet", "-b", "candidate")
	write("shop.go", "catalog with search\n")
	write("search.go", "search\n")
	runGit(t, repository, "add", ".")
	runGit(t, repository, "commit", "--quiet", "-m", "search")
	candidate := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
	runGit(t, repository, "checkout", "--quiet", "main")
	write("shop.go", "catalog with filters\n")
	runGit(t, repository, "commit", "--quiet", "-am", "filters merged first")
	base := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))

	ctx := context.Background()
	conflicts, err := admitCandidate(ctx, repository, base, candidate)
	if err != nil || len(conflicts) != 1 || conflicts[0] != "shop.go" {
		t.Fatalf("admit = %v, %v; want a conflict in shop.go", conflicts, err)
	}
	shop, _ := os.ReadFile(filepath.Join(repository, "shop.go"))
	search, _ := os.ReadFile(filepath.Join(repository, "search.go"))
	if !strings.Contains(string(shop), "<<<<<<<") || !strings.Contains(string(shop), "catalog with search") ||
		!strings.Contains(string(shop), "catalog with filters") || string(search) != "search\n" {
		t.Fatalf("working tree after admission: shop.go %q, search.go %q", shop, search)
	}
	if head := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD")); head != base {
		t.Fatal("admission committed")
	}
	if unmerged := runGit(t, repository, "diff", "--name-only", "--diff-filter=U"); strings.TrimSpace(unmerged) != "" {
		t.Fatalf("the index still holds a merge in progress: %q", unmerged)
	}
	// A later attempt finds the work already in place and applies nothing again.
	if again, err := admitCandidate(ctx, repository, base, candidate); err != nil || again != nil {
		t.Fatalf("second admission = %v, %v", again, err)
	}
	if _, err := admitCandidate(ctx, t.TempDir(), base, candidate); err == nil {
		t.Fatal("admission outside a repository succeeded")
	}
}

// #723: through a whole run, the admitted candidate's changes are committed with the agent's own, so a candidate that
// needs no further change still yields a reviewable commit whose diff shows all of the admitted work.
func TestRunCommitsTheAdmittedCandidate(t *testing.T) {
	harness := newRunHarness(t, fakeChangeScript, nil)
	runGit(t, harness.repository, "checkout", "--quiet", "-b", "batch-run")
	if err := os.WriteFile(filepath.Join(harness.repository, "search.go"), []byte("search\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, harness.repository, "add", "search.go")
	runGit(t, harness.repository, "commit", "--quiet", "-m", "search")
	harness.command.AdmitCommit = strings.TrimSpace(runGit(t, harness.repository, "rev-parse", "HEAD"))
	runGit(t, harness.repository, "checkout", "--quiet", "main")

	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.result()
	if result.Status != "succeeded" || result.Diff == nil || !strings.Contains(*result.Diff, "+++ b/search.go") ||
		!strings.Contains(*result.Diff, "+changed by agent") {
		t.Fatalf("result = %s %s, diff %v", result.Status, result.Error, result.Diff)
	}
	if files := runGit(t, harness.worktree, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, "search.go") {
		t.Fatalf("the run's commit lacks the admitted file: %q", files)
	}
	if !strings.Contains(harness.eventText(), "Applied the admitted candidate") {
		t.Fatalf("events lack the admission:\n%s", harness.eventText())
	}
}
