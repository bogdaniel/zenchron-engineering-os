package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// fakeGitHubRepository serves a local bare repository for https://github.com/alice/<name>.git.
func fakeGitHubRepository(t *testing.T, name string) {
	t.Helper()
	source := t.TempDir()
	runGit(t, source, "init", "--quiet", "-b", "main")
	runGit(t, source, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "init")
	bare := filepath.Join(t.TempDir(), name+".git")
	runGit(t, source, "clone", "--quiet", "--bare", source, bare)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+bare+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/alice/"+name+".git")
}

func TestCloneRepositoryClonesOnlyTheRequestedRepositoryWithoutOverwriting(t *testing.T) {
	fakeGitHubRepository(t, "shop")
	root := t.TempDir()
	command := workerapi.CloneCommand{RequestID: strings.Repeat("a", 32), Owner: "alice", Name: "shop"}
	if problem := cloneRepository(context.Background(), root, command, nil); problem != "" {
		t.Fatalf("clone: %s", problem)
	}
	projects, err := discoverProjects(root, strings.Repeat("b", 32))
	if err != nil || len(projects) != 1 || projects[0].Remote != "github.com/alice/shop" || projects[0].Name != "shop" {
		t.Fatalf("projects after clone = %#v %v", projects, err)
	}
	// Repeating the command for the same repository is not an error and changes nothing.
	if problem := cloneRepository(context.Background(), root, command, nil); problem != "" {
		t.Fatalf("repeat clone: %s", problem)
	}

	other := t.TempDir()
	if err := os.Mkdir(filepath.Join(other, "shop"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "shop", "keep.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if problem := cloneRepository(context.Background(), other, command, nil); !strings.Contains(problem, "nothing was overwritten") {
		t.Fatalf("clone over an existing folder = %q", problem)
	}
	if data, err := os.ReadFile(filepath.Join(other, "shop", "keep.txt")); err != nil || string(data) != "mine" {
		t.Fatalf("existing folder changed: %q %v", data, err)
	}
}

func TestCloneRepositoryRefusesUnservedInvalidAndFailedClones(t *testing.T) {
	fakeGitHubRepository(t, "shop")
	root := t.TempDir()
	id := strings.Repeat("a", 32)
	config := &workerConfig{Repositories: map[string]repositoryConfig{"github.com/alice/other": {}}}
	if problem := cloneRepository(context.Background(), root, workerapi.CloneCommand{RequestID: id, Owner: "alice", Name: "shop"}, config); !strings.Contains(problem, "worker.json") {
		t.Fatalf("unserved repository = %q", problem)
	}
	for _, name := range []string{"..", ".git", "a/b", "shop.git"} {
		if problem := cloneRepository(context.Background(), root, workerapi.CloneCommand{RequestID: id, Owner: "alice", Name: name}, nil); problem != "the clone command is invalid" {
			t.Fatalf("name %q = %q", name, problem)
		}
	}
	// No repository is served for "missing", so git fails and nothing is left behind.
	t.Setenv("GIT_CONFIG_KEY_0", "url.file:///nonexistent/missing.git.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/alice/missing.git")
	results := runClones(context.Background(), root, []workerapi.CloneCommand{{RequestID: id, Owner: "alice", Name: "missing"}}, nil)
	if len(results) != 1 || !strings.HasPrefix(results[0].Error, "git clone failed") {
		t.Fatalf("failed clone results = %#v", results)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("failed clone left files: %v", entries)
	}
}
