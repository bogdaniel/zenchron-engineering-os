package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAgentUpdatePreservesBindingsUntilDeliberatelyCleared(t *testing.T) {
	dir := t.TempDir()
	store, err := openAgentProfileStore(filepath.Join(dir, "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/instruction-packs", store.createInstructionPack)
	mux.HandleFunc("POST /api/v1/context-policies", store.createContextPolicy)
	mux.HandleFunc("GET /api/v1/agents", store.list)
	mux.HandleFunc("POST /api/v1/agents", store.create)
	mux.HandleFunc("PUT /api/v1/agents/{id}", store.update)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := jsonRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		mux.ServeHTTP(rec, req)
		return rec
	}

	packResp := call(http.MethodPost, "/api/v1/instruction-packs", `{"name":"Go rules","content":"Always run go vet."}`)
	if packResp.Code != http.StatusCreated {
		t.Fatalf("create instruction pack = %d %s", packResp.Code, packResp.Body.String())
	}
	var pack instructionPack
	if err := json.NewDecoder(packResp.Body).Decode(&pack); err != nil {
		t.Fatal(err)
	}

	policyResp := call(http.MethodPost, "/api/v1/context-policies", `{"name":"Tight context","exclude":["upstream_handoffs"]}`)
	if policyResp.Code != http.StatusCreated {
		t.Fatalf("create context policy = %d %s", policyResp.Code, policyResp.Body.String())
	}
	var policy contextPolicy
	if err := json.NewDecoder(policyResp.Body).Decode(&policy); err != nil {
		t.Fatal(err)
	}

	createBody := `{"name":"Codex Reviewer","description":"Initial","provider":"codex-cli","model":"gpt-5.4","status":"active","system_prompt":"Review carefully","goal_prompt":"Find bugs","tools":["git.read"],"instruction_pack_ids":["` + pack.ID + `"],"context_policy_id":"` + policy.ID + `"}`
	agentResp := call(http.MethodPost, "/api/v1/agents", createBody)
	if agentResp.Code != http.StatusCreated {
		t.Fatalf("create agent = %d %s", agentResp.Code, agentResp.Body.String())
	}
	var created agentProfile
	if err := json.NewDecoder(agentResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}

	// Disable omitting instruction_pack_ids and context_policy_id (as an older client or partial payload would).
	disableBody := `{"name":"Codex Reviewer","description":"Initial","provider":"codex-cli","model":"gpt-5.4","status":"disabled","system_prompt":"Review carefully","goal_prompt":"Find bugs","tools":["git.read"]}`
	disabledResp := call(http.MethodPut, "/api/v1/agents/"+created.ID, disableBody)
	if disabledResp.Code != http.StatusOK {
		t.Fatalf("disable agent = %d %s", disabledResp.Code, disabledResp.Body.String())
	}
	var disabled agentProfile
	if err := json.NewDecoder(disabledResp.Body).Decode(&disabled); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(disabled.InstructionPackIDs, []string{pack.ID}) || disabled.ContextPolicyID != policy.ID {
		t.Fatalf("disable dropped bindings: packs=%v policy=%q", disabled.InstructionPackIDs, disabled.ContextPolicyID)
	}

	// Re-enable and edit description only, still omitting bindings -> both must survive.
	enableBody := `{"name":"Codex Reviewer","description":"Updated description","provider":"codex-cli","model":"gpt-5.4","status":"active","system_prompt":"Review carefully","goal_prompt":"Find bugs","tools":["git.read"]}`
	enabledResp := call(http.MethodPut, "/api/v1/agents/"+created.ID, enableBody)
	if enabledResp.Code != http.StatusOK {
		t.Fatalf("enable agent = %d %s", enabledResp.Code, enabledResp.Body.String())
	}
	var enabled agentProfile
	if err := json.NewDecoder(enabledResp.Body).Decode(&enabled); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(enabled.InstructionPackIDs, []string{pack.ID}) || enabled.ContextPolicyID != policy.ID {
		t.Fatalf("enable/description edit dropped bindings: packs=%v policy=%q", enabled.InstructionPackIDs, enabled.ContextPolicyID)
	}

	// Verify a fresh run snapshot still receives both original bindings.
	snap, ok := store.activeSnapshot(enabled)
	if !ok || len(snap.InstructionSnapshots) != 1 || snap.InstructionSnapshots[0].ID != pack.ID ||
		snap.ContextPolicySnapshot == nil || snap.ContextPolicySnapshot.ID != policy.ID {
		t.Fatalf("activeSnapshot missing bindings: ok=%v packs=%#v policy=%#v", ok, snap.InstructionSnapshots, snap.ContextPolicySnapshot)
	}

	// Deliberately clearing bindings with explicit empty array / empty string must succeed.
	clearBody := `{"name":"Codex Reviewer","description":"Cleared","provider":"codex-cli","model":"gpt-5.4","status":"active","system_prompt":"Review carefully","goal_prompt":"Find bugs","tools":["git.read"],"instruction_pack_ids":[],"context_policy_id":""}`
	clearedResp := call(http.MethodPut, "/api/v1/agents/"+created.ID, clearBody)
	if clearedResp.Code != http.StatusOK {
		t.Fatalf("clear bindings = %d %s", clearedResp.Code, clearedResp.Body.String())
	}
	var cleared agentProfile
	if err := json.NewDecoder(clearedResp.Body).Decode(&cleared); err != nil {
		t.Fatal(err)
	}
	if len(cleared.InstructionPackIDs) != 0 || cleared.ContextPolicyID != "" {
		t.Fatalf("deliberate clear did not remove bindings: packs=%v policy=%q", cleared.InstructionPackIDs, cleared.ContextPolicyID)
	}
}
