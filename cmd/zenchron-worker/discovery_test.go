package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// #936: discovery runs before every heartbeat, so an unchanged served checkout costs at most two Git processes and an
// unserved one only the origin lookup, while every change is still seen by the next scan.
func TestDiscoveryBoundsGitProcessesAndStaysFresh(t *testing.T) {
	root := t.TempDir()
	clone := func(name, repository string) string {
		_, source, _ := staleBaseFixture(t)
		path := filepath.Join(root, name)
		if err := os.Rename(source, path); err != nil {
			t.Fatal(err)
		}
		runGit(t, path, "remote", "set-url", "origin", "https://github.com/acme/"+repository+".git")
		return path
	}
	alpha, beta := clone("alpha", "served"), clone("beta", "served")
	clone("gamma", "unserved")
	config := &workerConfig{Repositories: map[string]repositoryConfig{"github.com/acme/served": {}}}

	trace := filepath.Join(t.TempDir(), "trace")
	scan := func() (names []string, projects []discoveredProject, launches int) {
		if err := os.WriteFile(trace, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_TRACE2_EVENT", trace)
		defer os.Unsetenv("GIT_TRACE2_EVENT")
		projects, err := discoverServedProjects(root, workerTestID, config)
		if err != nil {
			t.Fatal(err)
		}
		events, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		for _, project := range projects {
			names = append(names, project.Name)
		}
		return names, projects, strings.Count(string(events), `"event":"start"`)
	}

	names, projects, launches := scan()
	// Two per served checkout, one for the unserved one.
	if !slices.Equal(names, []string{"alpha", "beta"}) || launches != 5 {
		t.Fatalf("names = %v with %d Git launches, want [alpha beta] with 5", names, launches)
	}
	head := projects[0].Head
	if head == "" {
		t.Fatal("alpha has no head")
	}

	// A checkout without origin's branch still reports its own commit.
	runGit(t, alpha, "update-ref", "-d", "refs/remotes/origin/main")
	if _, projects, _ = scan(); projects[0].Head != head {
		t.Fatalf("without origin/main, head = %q, want %q", projects[0].Head, head)
	}

	// Branch, origin, addition and removal changes all show on the next scan.
	runGit(t, alpha, "checkout", "--quiet", "-b", "next")
	runGit(t, beta, "remote", "set-url", "origin", "https://github.com/acme/unserved.git")
	clone("delta", "served")
	names, projects, _ = scan()
	if !slices.Equal(names, []string{"alpha", "delta"}) || projects[0].Branch != "next" {
		t.Fatalf("after changes, names = %v, projects = %#v", names, projects)
	}
	if err := os.RemoveAll(alpha); err != nil {
		t.Fatal(err)
	}
	if names, _, _ = scan(); !slices.Equal(names, []string{"delta"}) {
		t.Fatalf("after removal, names = %v", names)
	}
}
