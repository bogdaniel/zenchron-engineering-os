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

func TestAgentProfileUpdateRejectsStaleExpectedVersion(t *testing.T) {
	store, err := openAgentProfileStore(filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/agents", store.create)
	mux.HandleFunc("PUT /api/v1/agents/{id}", store.update)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := jsonRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		mux.ServeHTTP(rec, req)
		return rec
	}

	createResp := call(http.MethodPost, "/api/v1/agents",
		`{"name":"Reviewer","description":"Before","provider":"codex-cli","model":"gpt-5.4","status":"active","tools":["git.read"]}`)
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", createResp.Code, createResp.Body.String())
	}
	var created agentProfile
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.Version != 1 || created.Status != "active" {
		t.Fatalf("created = %#v", created)
	}

	// B disables the profile at version 1 -> advances to version 2, disabled.
	disableResp := call(http.MethodPut, "/api/v1/agents/"+created.ID,
		`{"name":"Reviewer","description":"Before","provider":"codex-cli","model":"gpt-5.4","status":"disabled","tools":["git.read"],"expected_version":1}`)
	if disableResp.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", disableResp.Code, disableResp.Body.String())
	}
	var disabled agentProfile
	if err := json.NewDecoder(disableResp.Body).Decode(&disabled); err != nil {
		t.Fatal(err)
	}
	if disabled.Version != 2 || disabled.Status != "disabled" {
		t.Fatalf("disabled = %#v", disabled)
	}

	// Stale A saves a description edit from version 1 with status active -> must conflict (409) and keep disabled at v2.
	staleResp := call(http.MethodPut, "/api/v1/agents/"+created.ID,
		`{"name":"Reviewer","description":"Edited by A","provider":"codex-cli","model":"gpt-5.4","status":"active","tools":["git.read"],"expected_version":1}`)
	if staleResp.Code != http.StatusConflict {
		t.Fatalf("stale update = %d (%s), want 409 Conflict", staleResp.Code, staleResp.Body.String())
	}
	store.mu.RLock()
	current := store.items[created.ID]
	store.mu.RUnlock()
	if current.Version != 2 || current.Status != "disabled" || current.Description != "Before" {
		t.Fatalf("stale update mutated stored profile: %#v", current)
	}

	// Intentional re-enable after reading version 2 must succeed and advance to version 3.
	reenableResp := call(http.MethodPut, "/api/v1/agents/"+created.ID,
		`{"name":"Reviewer","description":"Re-enabled intentionally","provider":"codex-cli","model":"gpt-5.4","status":"active","tools":["git.read"],"expected_version":2}`)
	if reenableResp.Code != http.StatusOK {
		t.Fatalf("intentional re-enable = %d %s", reenableResp.Code, reenableResp.Body.String())
	}
	var reenabled agentProfile
	if err := json.NewDecoder(reenableResp.Body).Decode(&reenabled); err != nil {
		t.Fatal(err)
	}
	if reenabled.Version != 3 || reenabled.Status != "active" || reenabled.Description != "Re-enabled intentionally" {
		t.Fatalf("reenabled = %#v", reenabled)
	}

	// Two concurrent updates from version 3: exactly one wins (200, v4) and one conflicts (409).
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			body := `{"name":"Reviewer","description":"Race","provider":"codex-cli","model":"gpt-5.4","status":"active","tools":["git.read"],"expected_version":3}`
			codes[idx] = call(http.MethodPut, "/api/v1/agents/"+created.ID, body).Code
		}(i)
	}
	wg.Wait()
	if !((codes[0] == http.StatusOK && codes[1] == http.StatusConflict) || (codes[0] == http.StatusConflict && codes[1] == http.StatusOK)) {
		t.Fatalf("concurrent updates from v3 returned %v, want one 200 and one 409", codes)
	}
}
