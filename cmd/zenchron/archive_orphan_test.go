package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #977: a marked archive restored without its index.jsonl refuses to open instead of losing its archived records; one
// whose records are all still live, as after a stop before the log was first created, opens.
func TestArchiveWithoutItsIndexLogRefusesToOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json")
	store := newAgentRunStore(newWorkerRegistry(), newAgentProfileStore())
	store.path, store.archiveDir = path, path+".archive"
	id, graph := "a0000000000000000000000000000001", "1111111111111111111111111111111a"
	item := maximalAgentRun(id)
	item.GraphID, item.Status, item.UpdatedAt = graph, "succeeded", time.Now().UTC().Add(-2*archiveIdle)
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		t.Fatal(err)
	}
	stillLive, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if archived, err := store.archiveSettled(map[string]bool{graph: true}, map[string]bool{id: true}, nil); err != nil || archived != 1 {
		t.Fatalf("archive = %d, %v", archived, err)
	}
	if err := os.Remove(filepath.Join(store.archiveDir, "index.jsonl")); err != nil {
		t.Fatal(err)
	}
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "restore index.jsonl") {
			t.Fatalf("%s without their index log opened: %v", what, err)
		}
	}
	_, err = openAgentRunStore(path, store.registry, store.agents)
	refused("runs", err)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, err = openAgentRunStore(path, store.registry, store.agents)
	refused("runs with no live state", err)
	if err := os.WriteFile(path, stillLive, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openAgentRunStore(path, store.registry, store.agents); err != nil {
		t.Fatalf("archive whose only record is still live: %v", err)
	}

	for what, record := range map[string]string{"graphs": graph + ".json", "plans": filepath.Join("plans", graph+"-1.json")} {
		path := filepath.Join(t.TempDir(), "work-graphs.json")
		file := filepath.Join(path+".archive", record)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := markLegacyIndex(filepath.Dir(file)); err != nil {
			t.Fatal(err)
		}
		_, err := openWorkGraphStore(path, nil, nil, nil, nil)
		refused(what, err)
	}
}
