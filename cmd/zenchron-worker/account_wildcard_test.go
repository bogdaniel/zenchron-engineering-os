package main

import (
	"os"
	"path/filepath"
	"testing"
)

func loadConfigText(t *testing.T, content string) (*workerConfig, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZENCHRON_WORKER_CONFIG", path)
	return loadWorkerConfig()
}

func TestAccountWildcardServesOnlyThatAccountsDirectRepositories(t *testing.T) {
	config, err := loadConfigText(t, `{"repositories":{
		"github.com/alice/*":{"verify":[["make","test"]]},
		"github.com/alice/api":{"verify":[["go","vet","./..."]]}}}`)
	if err != nil {
		t.Fatal(err)
	}
	for repository, want := range map[string]bool{
		"github.com/alice/new-shop":   true,
		"github.com/Alice/new-shop":   true, // GitHub account names are case-insensitive
		"github.com/alice/api":        true,
		"github.com/alicex/shop":      false,
		"github.com/bob/shop":         false,
		"gitlab.com/alice/shop":       false,
		"github.com/alice/group/shop": false,
		"github.com/alice/../bob/x":   false,
	} {
		if got := config.serves(repository); got != want {
			t.Errorf("serves(%q) = %v, want %v", repository, got, want)
		}
	}
	// A repository's own entry keeps its configuration; others under the account use the wildcard's.
	if got := config.verificationCommands("github.com/alice/api"); len(got) != 1 || got[0][0] != "go" {
		t.Fatalf("listed repository verify = %v", got)
	}
	if got := config.verificationCommands("github.com/alice/new-shop"); len(got) != 1 || got[0][0] != "make" {
		t.Fatalf("wildcard repository verify = %v", got)
	}
}

func TestAccountWildcardRejectsBroaderForms(t *testing.T) {
	for _, key := range []string{"*", "github.com/*", "github.com/*/*", "github.com/alice/group/*", "github.com/al*",
		"github.com/alice/*/x", "*/alice/*", "github.com/../*"} {
		if _, err := loadConfigText(t, `{"repositories":{"`+key+`":{}}}`); err == nil {
			t.Errorf("wildcard %q was accepted", key)
		}
	}
}
