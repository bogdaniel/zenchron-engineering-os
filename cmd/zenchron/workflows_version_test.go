package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestWorkflowSaveRejectsStaleExpectedVersion(t *testing.T) {
	store, err := openWorkflowStore(filepath.Join(t.TempDir(), "workflows.json"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/workflows", store.create)
	mux.HandleFunc("PUT /api/v1/workflows/{id}", store.save)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := jsonRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		mux.ServeHTTP(rec, req)
		return rec
	}

	createResp := call(http.MethodPost, "/api/v1/workflows", `{"name":"Release","description":"Original","scope":"engineering"}`)
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", createResp.Code, createResp.Body.String())
	}
	var created workflow
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}

	makeBody := func(name, description string, expected int) string {
		nodes, _ := json.Marshal(created.Nodes)
		edges, _ := json.Marshal(created.Edges)
		return `{"name":"` + name + `","description":"` + description + `","status":"draft","nodes":` + string(nodes) +
			`,"edges":` + string(edges) + `,"expected_version":` + string(rune('0'+expected)) + `}`
	}

	// B edits description from version 1 -> advances to version 2.
	respB := call(http.MethodPut, "/api/v1/workflows/"+created.ID, makeBody("Release", "Edited by B", 1))
	if respB.Code != http.StatusOK {
		t.Fatalf("save B = %d %s", respB.Code, respB.Body.String())
	}
	var savedB workflow
	if err := json.NewDecoder(respB.Body).Decode(&savedB); err != nil {
		t.Fatal(err)
	}
	if savedB.Version != 2 || savedB.Description != "Edited by B" {
		t.Fatalf("savedB = %#v", savedB)
	}

	// Stale A renames from version 1 with old description -> must fail with 409 and preserve B's v2 definition.
	respA := call(http.MethodPut, "/api/v1/workflows/"+created.ID, makeBody("Renamed by A", "Original", 1))
	if respA.Code != http.StatusConflict {
		t.Fatalf("stale save A = %d (%s), want 409 Conflict", respA.Code, respA.Body.String())
	}
	store.mu.RLock()
	current := store.items[created.ID]
	store.mu.RUnlock()
	if current.Version != 2 || current.Name != "Release" || current.Description != "Edited by B" {
		t.Fatalf("stale save mutated workflow: %#v", current)
	}

	// Two concurrent saves from version 2: exactly one wins (200, v3) and one conflicts (409).
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			codes[idx] = call(http.MethodPut, "/api/v1/workflows/"+created.ID, makeBody("Concurrent", "Edited by B", 2)).Code
		}(i)
	}
	wg.Wait()
	if !((codes[0] == http.StatusOK && codes[1] == http.StatusConflict) || (codes[0] == http.StatusConflict && codes[1] == http.StatusOK)) {
		t.Fatalf("concurrent saves from v2 returned %v, want one 200 and one 409", codes)
	}
}
