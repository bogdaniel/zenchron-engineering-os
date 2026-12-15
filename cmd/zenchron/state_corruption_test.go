package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// #1034 P1: every corrupted or tampered persisted state file refuses startup instead of loading partial state.
func TestCorruptPersistedStateRefusesStartup(t *testing.T) {
	stores := []struct {
		file, state string // state is a %d-version template of a valid empty file
		limit       int64
		open        func(path string) error
	}{
		{"agent-runs.json", `{"version":%d,"items":{}}`, maxAgentRunStateFileSize, func(path string) error {
			_, err := openAgentRunStore(path, newWorkerRegistry(), newAgentProfileStore())
			return err
		}},
		{"agent-runs.json.deliveries", `{"version":%d,"ids":[]}`, maxStateFileSize, func(path string) error {
			_, err := openAgentRunStore(filepath.Join(filepath.Dir(path), "agent-runs.json"), newWorkerRegistry(), newAgentProfileStore())
			return err
		}},
		{"work-graphs.json", `{"version":%d,"plans":{},"graphs":{}}`, maxGraphStateFileSize, func(path string) error {
			runs := newAgentRunStore(newWorkerRegistry(), newAgentProfileStore())
			_, err := openWorkGraphStore(path, runs, newObjectiveStore(newProductStore()), newAgentProfileStore(), newWorkflowStore())
			return err
		}},
		{"auth-sessions.json", `{"version":%d,"revoked_before":{}}`, maxStateFileSize, func(path string) error {
			_, err := loadSessionRevocations(path)
			return err
		}},
	}
	for _, store := range stores {
		valid := fmt.Sprintf(store.state, stateFileVersion)
		control := filepath.Join(t.TempDir(), store.file)
		if err := os.WriteFile(control, []byte(valid), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := store.open(control); err != nil {
			t.Fatalf("%s: a valid file must open: %v", store.file, err)
		}
		breaks := map[string]func(path string) error{
			"truncated":      writeContent(`{"version":`),
			"unknown field":  writeContent(`{"version":1,"injected":true}`),
			"two values":     writeContent(`{} {}`),
			"future version": writeContent(fmt.Sprintf(store.state, stateFileVersion+1)),
			"symlink": func(path string) error {
				target := path + ".target"
				if err := os.WriteFile(target, []byte(valid), 0o600); err != nil {
					return err
				}
				return os.Symlink(target, path)
			},
			"over the size limit": func(path string) error {
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					return err
				}
				return os.Truncate(path, store.limit+1)
			},
		}
		for name, corrupt := range breaks {
			path := filepath.Join(t.TempDir(), store.file)
			if err := corrupt(path); err != nil {
				t.Fatal(err)
			}
			if err := store.open(path); err == nil {
				t.Errorf("%s with %s was accepted at startup", store.file, name)
			}
		}
	}
}

func writeContent(content string) func(path string) error {
	return func(path string) error { return os.WriteFile(path, []byte(content), 0o600) }
}
