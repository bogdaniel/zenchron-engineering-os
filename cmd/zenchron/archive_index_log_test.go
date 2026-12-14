package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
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

func TestArchiveIndexPreservesCompleteFinalRecordWithoutNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json")
	store := newAgentRunStore(newWorkerRegistry(), newAgentProfileStore())
	store.path, store.archiveDir = path, path+".archive"
	old := time.Now().UTC().Add(-2 * archiveIdle)
	cost := 2.50
	graphID := "1111111111111111111111111111111a"
	runID := "a0000000000000000000000000000010"

	item := maximalAgentRun(runID)
	item.GraphID, item.Status, item.UpdatedAt = graphID, "succeeded", old
	item.Usage = &workerapi.Usage{InputTokens: 200, OutputTokens: 50, CostUSD: &cost}
	store.items[runID] = item
	if err := store.persistLocked(); err != nil {
		t.Fatal(err)
	}
	if archived, err := store.archiveSettled(map[string]bool{graphID: true}, map[string]bool{runID: true}, nil); err != nil || archived != 1 {
		t.Fatalf("archiveSettled = %d, %v", archived, err)
	}
	if _, live := store.items[runID]; live {
		t.Fatal("archived run remained live")
	}
	if _, err := os.Stat(filepath.Join(store.archiveDir, runID+".json")); err != nil {
		t.Fatalf("archived run file missing: %v", err)
	}

	// Strip only the final newline from index.jsonl, leaving the complete JSON object intact.
	indexPath := store.archiveIndexPath()
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		t.Fatalf("expected newline-terminated index, got %d bytes", len(raw))
	}
	stripped := raw[:len(raw)-1]
	if err := os.WriteFile(indexPath, stripped, 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := openAgentRunStore(path, store.registry, store.agents)
	if err != nil {
		t.Fatalf("openAgentRunStore without final newline: %v", err)
	}
	if _, exists := reopened.get(runID); !exists {
		t.Fatal("archived run lookup returned false after missing final newline")
	}
	usage := reopened.graphUsage(graphID)
	if len(usage) != 1 || usage[runID].Usage == nil || usage[runID].Usage.CostUSD == nil || *usage[runID].Usage.CostUSD != cost {
		t.Fatalf("graphUsage after missing final newline = %#v, want $%.2f", usage, cost)
	}
	summary := summarizeStoredRunUsage(reopened)
	if summary.Runs != 1 || summary.CostUSD == nil || *summary.CostUSD != cost {
		t.Fatalf("total usage after missing final newline = %#v, want $%.2f", summary, cost)
	}
	repaired, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(repaired) != len(raw) || repaired[len(repaired)-1] != '\n' {
		t.Fatalf("repaired index = %d bytes (last %q), want %d bytes ending in newline", len(repaired), repaired[len(repaired)-1:], len(raw))
	}

	// Appending a second archived run after recovery must start on a fresh line and survive another restart.
	secondCost := 1.25
	secondID := "a0000000000000000000000000000020"
	second := maximalAgentRun(secondID)
	second.GraphID, second.Status, second.UpdatedAt = graphID, "succeeded", old
	second.Usage = &workerapi.Usage{InputTokens: 100, OutputTokens: 25, CostUSD: &secondCost}
	reopened.items[secondID] = second
	if err := reopened.persistLocked(); err != nil {
		t.Fatal(err)
	}
	if archived, err := reopened.archiveSettled(map[string]bool{graphID: true}, map[string]bool{secondID: true}, nil); err != nil || archived != 1 {
		t.Fatalf("archiveSettled(second) = %d, %v", archived, err)
	}
	reopenedAgain, err := openAgentRunStore(path, store.registry, store.agents)
	if err != nil {
		t.Fatalf("openAgentRunStore after second archive: %v", err)
	}
	if total := summarizeStoredRunUsage(reopenedAgain); total.Runs != 2 || total.CostUSD == nil || *total.CostUSD != cost+secondCost {
		t.Fatalf("usage after second archive = %#v, want 2 runs and $%.2f", total, cost+secondCost)
	}
}

func TestArchiveIndexTruncatesTornAppendAndRefusesMalformedCompleteTrailer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json")
	store := newAgentRunStore(newWorkerRegistry(), newAgentProfileStore())
	store.path, store.archiveDir = path, path+".archive"
	old := time.Now().UTC().Add(-2 * archiveIdle)
	cost := 2.50
	graphID := "1111111111111111111111111111111a"
	archivedID := "a0000000000000000000000000000031"
	liveID := "a0000000000000000000000000000032"

	first := maximalAgentRun(archivedID)
	first.GraphID, first.Status, first.UpdatedAt = graphID, "succeeded", old
	first.Usage = &workerapi.Usage{InputTokens: 100, OutputTokens: 10, CostUSD: &cost}
	store.items[archivedID] = first
	if err := store.persistLocked(); err != nil {
		t.Fatal(err)
	}
	if archived, err := store.archiveSettled(map[string]bool{graphID: true}, map[string]bool{archivedID: true}, nil); err != nil || archived != 1 {
		t.Fatalf("archiveSettled(first) = %d, %v", archived, err)
	}

	// Keep a second run live and append an incomplete torn JSON fragment for it at EOF.
	live := maximalAgentRun(liveID)
	live.GraphID, live.Status, live.UpdatedAt = graphID, "succeeded", old
	live.Usage = &workerapi.Usage{InputTokens: 50, OutputTokens: 5, CostUSD: &cost}
	store.items[liveID] = live
	if err := store.persistLocked(); err != nil {
		t.Fatal(err)
	}
	indexPath := store.archiveIndexPath()
	goodBytes, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	torn := append(bytes.Clone(goodBytes), []byte(`{"id":"`+liveID+`","entry":{"graph_id":"`+graphID+`","usage":{"cost_usd":2.`)...)
	if err := os.WriteFile(indexPath, torn, 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := openAgentRunStore(path, store.registry, store.agents)
	if err != nil {
		t.Fatalf("openAgentRunStore with torn append: %v", err)
	}
	if after, err := os.ReadFile(indexPath); err != nil || !bytes.Equal(after, goodBytes) {
		t.Fatalf("index after cutting torn append = %d bytes, want %d bytes (%v)", len(after), len(goodBytes), err)
	}
	if _, ok := reopened.get(archivedID); !ok {
		t.Fatal("earlier archived run was lost when cutting torn append")
	}
	if _, isLive := reopened.items[liveID]; !isLive {
		t.Fatal("live run copy was lost when cutting torn append")
	}
	if archived, err := reopened.archiveSettled(map[string]bool{graphID: true}, map[string]bool{liveID: true}, nil); err != nil || archived != 1 {
		t.Fatalf("re-archiving live run after torn append = %d, %v", archived, err)
	}

	// A malformed complete final JSON line without a trailing newline must report an error without truncating the file.
	for _, malformed := range []string{
		`{"entry":{"graph_id":"g1"}}`,
		`{"id":"a","entry":{}}{"id":"b","entry":{}}`,
	} {
		corruptPath := filepath.Join(t.TempDir(), "index.jsonl")
		if err := os.WriteFile(corruptPath, []byte(malformed), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := loadIndexLog(corruptPath, map[string]archivedRun{}); err == nil {
			t.Fatalf("loadIndexLog accepted malformed trailer %q", malformed)
		}
		if preserved, err := os.ReadFile(corruptPath); err != nil || string(preserved) != malformed {
			t.Fatalf("malformed trailer was destroyed: got %q, want %q (%v)", string(preserved), malformed, err)
		}
	}
}
