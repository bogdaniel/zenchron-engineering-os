package main

import (
	"os"
	"path/filepath"
	"testing"
)

// #815: a binary rolled back past a release that added an index field still loads the index, keeping the fields it
// knows; a line without an id and a malformed line are still refused.
func TestIndexLogIgnoresUnknownFieldsButKeepsIntegrity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.jsonl")
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"id":"a","entry":{"graph_id":"g1","later_field":{"x":1}},"later_top":true}` + "\n")
	entries := map[string]archivedRun{}
	if err := loadIndexLog(path, entries); err != nil || entries["a"].GraphID != "g1" {
		t.Fatalf("entries %+v, %v", entries, err)
	}
	for _, corrupt := range []string{`{"entry":{"graph_id":"g1"}}` + "\n", `{"id":"a","entry":` + "\n"} {
		write(corrupt)
		if err := loadIndexLog(path, map[string]archivedRun{}); err == nil {
			t.Fatalf("accepted %q", corrupt)
		}
	}
}
