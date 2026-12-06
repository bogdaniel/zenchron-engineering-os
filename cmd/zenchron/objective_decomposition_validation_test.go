package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestInvalidOrStaleDecompositionsCreateNothing(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Checkout","product_id":"`+productID+`"}`)
	var epic objective
	if err := json.NewDecoder(response.Body).Decode(&epic); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		return len(decodeList[objective](t, harness.call(http.MethodGet, "/api/v1/objectives", "")))
	}
	before := count()
	run := func(result string, beforeReport func()) decompositionPass {
		t.Helper()
		if code := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition",
			`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusCreated {
			t.Fatalf("request decomposition = %d", code)
		}
		command := harness.claim()
		if beforeReport != nil {
			beforeReport()
		}
		harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.", Result: result})
		count()
		current, _ := harness.store.graphs.objectives.get(epic.ID)
		return current.Decompositions[len(current.Decompositions)-1]
	}
	for name, result := range map[string]string{
		"dependency cycle": `{"decomposition":{"tasks":[{"key":"a","title":"A","depends_on":["b"]},{"key":"b","title":"B","depends_on":["a"]}]}}`,
		"blank subtask":    `{"decomposition":{"tasks":[{"key":"a","title":"A","subtasks":["   "]}]}}`,
		"repeated key":     `{"decomposition":{"tasks":[{"key":"a","title":"A"},{"key":"b","title":"B","depends_on":["a","a"]}]}}`,
	} {
		if pass := run(result, nil); pass.Status != "failed" || count() != before {
			t.Fatalf("%s: pass %#v, items %d (want %d)", name, pass, count(), before)
		}
	}
	stale := run(`{"decomposition":{"tasks":[{"key":"a","title":"A"}]}}`, func() {
		harness.call(http.MethodPatch, "/api/v1/objectives/"+epic.ID, `{"description":"Scope changed"}`)
	})
	if stale.Status != "failed" || count() != before {
		t.Fatalf("a result for a changed Objective was admitted: %#v", stale)
	}
	// An agent that finds nothing to build explains why, and that explanation is what the person sees.
	empty := func() decompositionPass {
		if code := harness.call(http.MethodPost, "/api/v1/objectives/"+epic.ID+"/decomposition",
			`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`).Code; code != http.StatusCreated {
			t.Fatalf("request decomposition = %d", code)
		}
		command := harness.claim()
		harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9),
			Output: "This repository has no shop code to build on.\n\n```zenchron-result\n{}\n```",
			Result: `{"decomposition":{"tasks":[]}}`})
		count()
		current, _ := harness.store.graphs.objectives.get(epic.ID)
		return current.Decompositions[len(current.Decompositions)-1]
	}()
	if empty.Status != "failed" || len(empty.Problems) != 1 || !strings.Contains(empty.Problems[0], "no shop code to build on") {
		t.Fatalf("empty decomposition problems = %#v", empty.Problems)
	}
	// A Task added by someone else while the pass ran does not change the Objective revision; the pass still pinned
	// the backlog it saw and is refused.
	addedMeanwhile := run(`{"decomposition":{"tasks":[{"key":"a","title":"Card payments"}]}}`, func() {
		harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Card payments","kind":"task","product_id":"`+productID+`","parent_id":"`+epic.ID+`"}`)
	})
	if addedMeanwhile.Status != "failed" || count() != before+1 {
		t.Fatalf("a result for a backlog that changed while it ran was admitted: %#v", addedMeanwhile)
	}
	// A fresh pass that repeats an existing Task is refused as a whole rather than creating a duplicate.
	duplicate := run(`{"decomposition":{"tasks":[{"key":"a","title":" card PAYMENTS "},{"key":"b","title":"Refunds"}]}}`, nil)
	if duplicate.Status != "failed" || count() != before+1 {
		t.Fatalf("a result repeating an existing Task was admitted: %#v", duplicate)
	}
}
