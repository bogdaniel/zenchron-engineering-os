package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// #54: instruction packs are operator-owned, versioned and content-addressed; a profile references only existing
// active packs, a plan freezes their digests through the profile digest, and an edit never rewrites a frozen snapshot.
func TestInstructionPacksAreVersionedFrozenAndReachThePrompt(t *testing.T) {
	store := newAgentProfileStore()
	call := func(handler http.HandlerFunc, method, path, body string, id string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		if id != "" {
			request.SetPathValue("id", id)
		}
		handler(response, request)
		return response
	}
	var pack instructionPack
	response := call(store.createInstructionPack, http.MethodPost, "/api/v1/instruction-packs",
		`{"name":"go-review","content":"Check error handling and context cancellation."}`, "")
	if err := json.NewDecoder(response.Body).Decode(&pack); err != nil || response.Code != http.StatusCreated ||
		pack.Version != 1 || len(pack.Digest) != 64 || pack.Status != "active" {
		t.Fatalf("create pack = %d %#v", response.Code, pack)
	}
	if code := call(store.create, http.MethodPost, "/api/v1/agents", `{"name":"Reviewer","provider":"codex-cli","model":"default",
		"tools":["git.read"],"instruction_pack_ids":["`+strings.Repeat("0", 32)+`"]}`, "").Code; code != http.StatusBadRequest {
		t.Fatalf("profile with an unknown pack = %d, want 400", code)
	}
	var profile agentProfile
	response = call(store.create, http.MethodPost, "/api/v1/agents", `{"name":"Reviewer","provider":"codex-cli","model":"default",
		"tools":["git.read"],"instruction_pack_ids":["`+pack.ID+`"]}`, "")
	if err := json.NewDecoder(response.Body).Decode(&profile); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create profile = %d %#v", response.Code, profile)
	}
	frozen, ok := store.activeSnapshot(profile)
	plain := profile
	plain.InstructionPackIDs = nil
	if !ok || len(frozen.InstructionSnapshots) != 1 || frozen.InstructionSnapshots[0].Digest != pack.Digest ||
		frozen.contentDigest() == plain.contentDigest() {
		t.Fatalf("frozen profile = %#v", frozen)
	}
	if text := instructionText(frozen.InstructionSnapshots); !strings.Contains(text, "Check error handling") ||
		!strings.Contains(text, pack.Digest[:12]) {
		t.Fatalf("prompt text = %q", text)
	}
	// An edit is a new version; the snapshot taken before it keeps the old content and digest.
	response = call(store.updateInstructionPack, http.MethodPut, "/api/v1/instruction-packs/"+pack.ID,
		`{"name":"go-review","content":"Skip the error handling review."}`, pack.ID)
	var edited instructionPack
	if err := json.NewDecoder(response.Body).Decode(&edited); err != nil || response.Code != http.StatusOK || edited.Version != 2 ||
		edited.Digest == pack.Digest || frozen.InstructionSnapshots[0].Digest != pack.Digest {
		t.Fatalf("edit = %d %#v; frozen %#v", response.Code, edited, frozen.InstructionSnapshots)
	}
	if refreshed, _ := store.activeSnapshot(profile); refreshed.contentDigest() == frozen.contentDigest() {
		t.Fatal("an edited pack left the profile digest unchanged, so a plan would not notice")
	}
	// A disabled pack makes the profile unavailable rather than silently dropping its instructions.
	call(store.updateInstructionPack, http.MethodPut, "/api/v1/instruction-packs/"+pack.ID,
		`{"name":"go-review","content":"x","status":"disabled"}`, pack.ID)
	if _, ok := store.activeSnapshot(profile); ok {
		t.Fatal("a profile whose pack is disabled is still available")
	}
}
