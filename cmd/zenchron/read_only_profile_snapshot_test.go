package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #960: read-only passes (story discovery, discovery resumption, acceptance checks, objective decomposition,
// repository models) must bind the active profile snapshot—freezing instruction packs, persona, and context policy
// at admission—and reject profiles whose bound records are disabled.
func TestReadOnlyPassesPinActiveProfileSnapshotAndRejectDisabledBindings(t *testing.T) {
	harness := newGraphHarness(t)
	stories := harness.store.stories
	stories.path = filepath.Join(t.TempDir(), "stories.json")
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	prod := product{
		ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: now, UpdatedAt: now,
	}
	stories.products.mu.Lock()
	stories.products.items[productID] = prod
	stories.products.mu.Unlock()
	if harness.store.graphs.objectives.products != stories.products {
		harness.store.graphs.objectives.products.mu.Lock()
		harness.store.graphs.objectives.products.items[productID] = prod
		harness.store.graphs.objectives.products.mu.Unlock()
	}

	var persona agentPersona
	resp := harness.call(http.MethodPost, "/api/v1/personas",
		`{"name":"Discovery Architect","role":"Principal Architect","responsibilities":["Verify system invariants"],"instructions":"Check assumptions","behavior":"Be concise","status":"active"}`)
	if resp.Code != http.StatusCreated || json.NewDecoder(resp.Body).Decode(&persona) != nil {
		t.Fatalf("create persona: HTTP %d", resp.Code)
	}
	var pack instructionPack
	resp = harness.call(http.MethodPost, "/api/v1/instruction-packs",
		`{"name":"discovery-rules","content":"UNIQUE-PACK-PHRASE-V1"}`)
	if resp.Code != http.StatusCreated || json.NewDecoder(resp.Body).Decode(&pack) != nil {
		t.Fatalf("create pack: HTTP %d", resp.Code)
	}
	var profile agentProfile
	resp = harness.call(http.MethodPost, "/api/v1/agents",
		`{"name":"Bound Reader","provider":"codex-cli","model":"default","tools":["git.read"],"persona_id":"`+persona.ID+
			`","instruction_pack_ids":["`+pack.ID+`"]}`)
	if resp.Code != http.StatusCreated || json.NewDecoder(resp.Body).Decode(&profile) != nil {
		t.Fatalf("create profile: HTTP %d", resp.Code)
	}

	// 1. Story discovery pins the instruction pack and persona snapshot at enqueue time, surviving later edits.
	created := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Checkout flow"}`))
	if code := harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/entries", `{"kind":"note","text":"Initial note."}`).Code; code != http.StatusCreated {
		t.Fatalf("add entry = %d", code)
	}
	reqBody := `{"agent_id":"` + profile.ID + `","project_id":"` + testProjectID + `"}`
	if code := harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discovery", reqBody).Code; code != http.StatusCreated {
		t.Fatalf("start discovery = %d", code)
	}
	// Edit pack and persona before the worker claims the queued discovery run.
	if code := harness.call(http.MethodPut, "/api/v1/instruction-packs/"+pack.ID,
		`{"name":"discovery-rules","content":"UNIQUE-PACK-PHRASE-V2"}`).Code; code != http.StatusOK {
		t.Fatalf("edit pack = %d", code)
	}
	if code := harness.call(http.MethodPut, "/api/v1/personas/"+persona.ID,
		`{"name":"Edited Architect","role":"Principal Architect","responsibilities":["Verify system invariants"],"instructions":"Updated instructions","behavior":"Be concise","status":"active"}`).Code; code != http.StatusOK {
		t.Fatalf("edit persona = %d", code)
	}
	firstCmd := harness.claim()
	if !strings.Contains(firstCmd.Profile.SystemPrompt, "UNIQUE-PACK-PHRASE-V1") || strings.Contains(firstCmd.Profile.SystemPrompt, "UNIQUE-PACK-PHRASE-V2") {
		t.Fatalf("first discovery system prompt did not pin V1 pack: %q", firstCmd.Profile.SystemPrompt)
	}
	if firstCmd.Profile.Persona == nil || firstCmd.Profile.Persona.Name != "Discovery Architect" {
		t.Fatalf("first discovery persona = %#v, want Discovery Architect", firstCmd.Profile.Persona)
	}

	// 2. Discovery resumption binds the current active snapshot and rejects disabled bindings.
	harness.report(firstCmd, workerapi.AgentRunResult{
		Status: "succeeded", BaseCommit: commit(9), Output: "Need scope answer.",
		Result: `{"decision_request":{"question":"Which region?","options":["EU","Global"]}}`,
	})
	decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+created.ID, ""))

	// Disable the bound instruction pack: resuming discovery must be rejected with 409.
	if code := harness.call(http.MethodPut, "/api/v1/instruction-packs/"+pack.ID,
		`{"name":"discovery-rules","content":"UNIQUE-PACK-PHRASE-V2","status":"disabled"}`).Code; code != http.StatusOK {
		t.Fatalf("disable pack = %d", code)
	}
	if code := harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discoveries/"+firstCmd.ID+"/decision",
		`{"resolution":"EU"}`).Code; code != http.StatusConflict {
		t.Fatalf("resume discovery with disabled pack = %d, want 409", code)
	}
	// Starting a new discovery with a disabled pack must also be rejected with 409.
	otherStory := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Other"}`))
	if code := harness.call(http.MethodPost, "/api/v1/stories/"+otherStory.ID+"/discovery", reqBody).Code; code != http.StatusConflict {
		t.Fatalf("start discovery with disabled pack = %d, want 409", code)
	}

	// Re-enable the pack and resume discovery: the resumed run must receive V2 and Edited Architect.
	if code := harness.call(http.MethodPut, "/api/v1/instruction-packs/"+pack.ID,
		`{"name":"discovery-rules","content":"UNIQUE-PACK-PHRASE-V2","status":"active"}`).Code; code != http.StatusOK {
		t.Fatalf("re-enable pack = %d", code)
	}
	if code := harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/discoveries/"+firstCmd.ID+"/decision",
		`{"resolution":"EU"}`).Code; code != http.StatusCreated {
		t.Fatalf("resume discovery with active pack = %d, want 201", code)
	}
	resumedCmd := harness.claim()
	if !strings.Contains(resumedCmd.Profile.SystemPrompt, "UNIQUE-PACK-PHRASE-V2") ||
		resumedCmd.Profile.Persona == nil || resumedCmd.Profile.Persona.Name != "Edited Architect" {
		t.Fatalf("resumed discovery prompt/persona = %q / %#v", resumedCmd.Profile.SystemPrompt, resumedCmd.Profile.Persona)
	}

	// 3. Analogous read-only entry points (repository model, decomposition, acceptance check) follow the same rule.
	if code := harness.call(http.MethodPost, "/api/v1/products/"+productID+"/repository-model", reqBody).Code; code != http.StatusCreated {
		t.Fatalf("repository model = %d", code)
	}
	repoCmd := harness.claim()
	if !strings.Contains(repoCmd.Profile.SystemPrompt, "UNIQUE-PACK-PHRASE-V2") {
		t.Fatalf("repository model system prompt missing pack: %q", repoCmd.Profile.SystemPrompt)
	}

	var obj objective
	resp = harness.call(http.MethodPost, "/api/v1/objectives",
		`{"title":"Ship billing","kind":"objective","product_id":"`+productID+`","description":"Build billing."}`)
	if resp.Code != http.StatusCreated || json.NewDecoder(resp.Body).Decode(&obj) != nil {
		t.Fatalf("create objective: HTTP %d", resp.Code)
	}
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+obj.ID+"/decomposition", reqBody).Code; code != http.StatusCreated {
		t.Fatalf("start decomposition = %d", code)
	}
	decompCmd := harness.claim()
	if !strings.Contains(decompCmd.Profile.SystemPrompt, "UNIQUE-PACK-PHRASE-V2") {
		t.Fatalf("decomposition system prompt missing pack: %q", decompCmd.Profile.SystemPrompt)
	}

	// Acceptance check requires an objective with a specification; verify on the objective itself.
	if code := harness.call(http.MethodPost, "/api/v1/objectives/"+obj.ID+"/acceptance-check", reqBody).Code; code != http.StatusCreated {
		t.Fatalf("start acceptance check = %d", code)
	}
	acceptCmd := harness.claim()
	if !strings.Contains(acceptCmd.Profile.SystemPrompt, "UNIQUE-PACK-PHRASE-V2") {
		t.Fatalf("acceptance check system prompt missing pack: %q", acceptCmd.Profile.SystemPrompt)
	}

	// Disable pack again: all three analogous read-only endpoints must reject with 409.
	if code := harness.call(http.MethodPut, "/api/v1/instruction-packs/"+pack.ID,
		`{"name":"discovery-rules","content":"UNIQUE-PACK-PHRASE-V2","status":"disabled"}`).Code; code != http.StatusOK {
		t.Fatalf("disable pack again = %d", code)
	}
	for _, endpoint := range []string{
		"/api/v1/products/" + productID + "/repository-model",
		"/api/v1/objectives/" + obj.ID + "/decomposition",
		"/api/v1/objectives/" + obj.ID + "/acceptance-check",
	} {
		if code := harness.call(http.MethodPost, endpoint, reqBody).Code; code != http.StatusConflict {
			t.Fatalf("POST %s with disabled pack = %d, want 409", endpoint, code)
		}
	}
}
