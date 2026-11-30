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
		"github.com/Alice/API":         true,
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
	// An exact grant wins over a wildcard even if the reported account or repo casing differs.
	if got := config.verificationCommands("github.com/Alice/API"); len(got) != 1 || got[0][0] != "go" {
		t.Fatalf("case-insensitive exact repository grant ignored: %v", got)
	}
}

func TestAccountWildcardRejectsBroaderForms(t *testing.T) {
	for _, key := range []string{"*", "github.com/*", "github.com/*/*", "github.com/alice/group/*", "github.com/al*",
		"github.com/alice/*/x", "*/alice/*", "github.com/../*", "gitlab.com/alice/*", "GITHUB.COM/alice/*",
		"github.com/alice-/*", "github.com/alice_thing/*"} {
		if _, err := loadConfigText(t, `{"repositories":{"`+key+`":{}}}`); err == nil {
			t.Errorf("wildcard %q was accepted", key)
		}
	}
}

func TestAccountWildcardRejectsAmbiguousCaseVariants(t *testing.T) {
	for _, configText := range []string{
		`{"repositories":{"github.com/alice/*":{},"github.com/ALICE/*":{}}}`,
		`{"repositories":{"github.com/alice/api":{},"github.com/ALICE/API":{}}}`,
	} {
		if _, err := loadConfigText(t, configText); err == nil {
			t.Fatalf("ambiguous case-insensitive repository grants accepted: %s", configText)
		}
	}
}

func TestAccountWildcardExactGrantAlwaysOverridesCaseVariants(t *testing.T) {
	config, err := loadConfigText(t, `{"repositories":{
		"github.com/alice/*":{"verify":[["make","test"]],"environment":{"WILD":"yes"},"read_paths":["/tmp/wild"]},
		"github.com/ALICE/Api":{"verify":[["go","test","./..."]],"environment":{"EXACT":"yes"},"read_paths":["/tmp/exact"]}}}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, locator := range []string{"github.com/alice/api", "github.com/ALICE/API", "github.com/Alice/Api"} {
		if !config.serves(locator) {
			t.Fatalf("exact repository did not match %q", locator)
		}
		if got := config.verificationCommands(locator); len(got) != 1 || got[0][0] != "go" {
			t.Fatalf("wildcard shadowed exact verify for %q: %#v", locator, got)
		}
		if got := config.readPaths(locator); len(got) != 1 || got[0] != "/tmp/exact" {
			t.Fatalf("wildcard shadowed exact read paths for %q: %#v", locator, got)
		}
	}
	if config.serves("gitlab.com/alice/api") {
		t.Fatal("GitLab repository inherited GitHub wildcard")
	}
}
