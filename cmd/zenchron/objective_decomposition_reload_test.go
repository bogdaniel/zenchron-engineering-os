package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

// TestStoredDecompositionPassesReload proves every pass status the control plane writes survives a restart: an
// approved or proposed pass made the stored Objective invalid, so the next start failed with "invalid record".
func TestStoredDecompositionPassesReload(t *testing.T) {
	for _, status := range []string{"running", "proposed", "approved", "failed"} {
		harness := newGraphHarness(t)
		var epic objective
		if err := json.NewDecoder(harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout"}`).Body).Decode(&epic); err != nil {
			t.Fatal(err)
		}
		objectives := harness.store.graphs.objectives
		objectives.mu.Lock()
		objectives.path = filepath.Join(t.TempDir(), "objectives.json")
		item := objectives.items[epic.ID]
		item.Decompositions = []decompositionPass{{RunID: "run", Status: status}}
		objectives.items[epic.ID] = item
		err := objectives.persistLocked()
		objectives.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := openObjectiveStore(objectives.path, objectives.products); err != nil {
			t.Fatalf("reopen with a %s pass: %v", status, err)
		}
	}
}
