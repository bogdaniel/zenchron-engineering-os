package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type agentProfile struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Description     string        `json:"description"`
	Provider        string        `json:"provider"`
	Model           string        `json:"model"`
	Status          string        `json:"status"`
	SystemPrompt    string        `json:"system_prompt"`
	GoalPrompt      string        `json:"goal_prompt"`
	Tools           []string      `json:"tools"`
	PersonaID       string        `json:"persona_id,omitempty"`
	PersonaSnapshot *agentPersona `json:"persona_snapshot,omitempty"`
	// InstructionPackIDs reference operator-owned instruction packs; InstructionSnapshots freezes them into a plan (#54).
	InstructionPackIDs   []string          `json:"instruction_pack_ids,omitempty"`
	InstructionSnapshots []instructionPack `json:"instruction_snapshots,omitempty"`
	// ContextPolicyID references an operator-owned context policy; ContextPolicySnapshot freezes it into a plan (#54).
	ContextPolicyID       string         `json:"context_policy_id,omitempty"`
	ContextPolicySnapshot *contextPolicy `json:"context_policy_snapshot,omitempty"`
	Version               int            `json:"version"`
	UpdatedAt             time.Time      `json:"updated_at"`
	// CreatedBy is the GitHub login that created the profile under an access policy. Every signed-in
	// user may read and run a profile; only its creator or an administrator may change it.
	CreatedBy string `json:"created_by,omitempty"`
}

type agentProfileInput struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Provider     string   `json:"provider"`
	Model        string   `json:"model"`
	Status       string   `json:"status"`
	SystemPrompt string   `json:"system_prompt"`
	GoalPrompt   string   `json:"goal_prompt"`
	Tools        []string `json:"tools"`
	PersonaID    string   `json:"persona_id,omitempty"`
	// InstructionPackIDs and ContextPolicyID are pointers so PUT distinguishes omitted fields
	// (preserve existing bindings) from explicit [] or "" (clear bindings deliberately, #948).
	InstructionPackIDs *[]string `json:"instruction_pack_ids,omitempty"`
	ContextPolicyID    *string   `json:"context_policy_id,omitempty"`
	// ExpectedVersion, when sent on PUT, must match the stored version or the stale replacement is rejected (#951).
	ExpectedVersion *int `json:"expected_version,omitempty"`
}

type agentProfileStore struct {
	mu       sync.RWMutex
	items    map[string]agentProfile
	personas map[string]agentPersona
	packs    map[string]instructionPack
	// contextPolicies are operator-owned context selection rules.
	contextPolicies map[string]contextPolicy
	// policies holds each product's engineering policy, keyed by product ID (#54).
	policies map[string]engineeringPolicy
	path     string
}

const maxAgentTools = 6

func newAgentProfileStore() *agentProfileStore {
	return &agentProfileStore{items: make(map[string]agentProfile), personas: make(map[string]agentPersona),
		packs: make(map[string]instructionPack), contextPolicies: make(map[string]contextPolicy),
		policies: make(map[string]engineeringPolicy)}
}

func openAgentProfileStore(path string) (*agentProfileStore, error) {
	store := newAgentProfileStore()
	store.path = path
	var state struct {
		Version  int                          `json:"version"`
		Items    map[string]agentProfile      `json:"items"`
		Personas map[string]agentPersona      `json:"personas,omitempty"`
		Packs    map[string]instructionPack   `json:"instruction_packs,omitempty"`
		Policies map[string]contextPolicy     `json:"context_policies,omitempty"`
		Rules    map[string]engineeringPolicy `json:"engineering_policies,omitempty"`
	}
	exists, err := loadStateFile(path, &state)
	if err != nil {
		return nil, fmt.Errorf("load agent profiles: %w", err)
	}
	if !exists {
		return store, nil
	}
	if state.Version != stateFileVersion || state.Items == nil {
		return nil, fmt.Errorf("load agent profiles: unsupported or invalid state")
	}
	if state.Personas == nil {
		state.Personas = make(map[string]agentPersona)
	}
	for id, item := range state.Personas {
		if id != item.ID || !validStoredPersona(item) {
			return nil, fmt.Errorf("load agent profiles: invalid persona record %q", id)
		}
	}
	for id, item := range state.Packs {
		if id != item.ID || !validStoredInstructionPack(item) {
			return nil, fmt.Errorf("load agent profiles: invalid instruction pack %q", id)
		}
	}
	for id, item := range state.Policies {
		if id != item.ID || !validStoredContextPolicy(item) {
			return nil, fmt.Errorf("load agent profiles: invalid context policy %q", id)
		}
	}
	for id, item := range state.Rules {
		if id != item.ProductID || !validStoredEngineeringPolicy(item) {
			return nil, fmt.Errorf("load agent profiles: invalid engineering policy %q", id)
		}
	}
	for id, item := range state.Items {
		if id != item.ID || !validStoredAgentProfile(item) || item.PersonaID != "" && state.Personas[item.PersonaID].ID == "" {
			return nil, fmt.Errorf("load agent profiles: invalid record %q", id)
		}
	}
	store.items = state.Items
	store.personas = state.Personas
	if state.Packs != nil {
		store.packs = state.Packs
	}
	if state.Policies != nil {
		store.contextPolicies = state.Policies
	}
	if state.Rules != nil {
		store.policies = state.Rules
	}
	return store, nil
}

func (store *agentProfileStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	return writeStateFile(store.path, struct {
		Version  int                          `json:"version"`
		Items    map[string]agentProfile      `json:"items"`
		Personas map[string]agentPersona      `json:"personas,omitempty"`
		Packs    map[string]instructionPack   `json:"instruction_packs,omitempty"`
		Policies map[string]contextPolicy     `json:"context_policies,omitempty"`
		Rules    map[string]engineeringPolicy `json:"engineering_policies,omitempty"`
	}{stateFileVersion, store.items, store.personas, store.packs, store.contextPolicies, store.policies})
}

func validStoredAgentProfile(item agentProfile) bool {
	id, err := hex.DecodeString(item.ID)
	if err != nil || len(id) != 16 || item.ID != strings.ToLower(item.ID) || item.Version < 1 ||
		strings.TrimSpace(item.Name) == "" || len(item.Name) > 100 || len(item.Description) > 500 ||
		!validAgentProvider(item.Provider) || !validAgentModel(item.Model) ||
		(item.Status != "active" && item.Status != "disabled") || len(item.SystemPrompt) > 20_000 ||
		len(item.GoalPrompt) > 5_000 || item.UpdatedAt.IsZero() || !validAgentTools(item.Tools) {
		return false
	}
	return true
}

func validAgentProvider(provider string) bool {
	return provider != "" && provider == strings.TrimSpace(provider) && len(provider) <= 100
}

func validAgentModel(model string) bool {
	return model != "" && model == strings.TrimSpace(model) && len(model) <= 200
}

func validAgentTools(tools []string) bool {
	if len(tools) > maxAgentTools {
		return false
	}
	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if !validAgentTool(tool) || seen[tool] {
			return false
		}
		seen[tool] = true
	}
	return true
}

func validAgentTool(tool string) bool {
	switch tool {
	case "code.search", "code.write", "docs.search", "git.diff", "git.read", "tests.run":
		return true
	default:
		return false
	}
}

func (store *agentProfileStore) list(w http.ResponseWriter, _ *http.Request) {
	store.mu.RLock()
	items := make([]agentProfile, 0, len(store.items))
	for _, item := range store.items {
		items = append(items, item)
	}
	store.mu.RUnlock()
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	writeJSON(w, http.StatusOK, items)
}

func (store *agentProfileStore) create(w http.ResponseWriter, r *http.Request) {
	var input agentProfileInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	profile, ok := input.profile(w)
	if !ok {
		return
	}
	if !store.validPersonaBinding(profile.PersonaID) {
		http.Error(w, "persona_id must name an active saved persona", http.StatusBadRequest)
		return
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		http.Error(w, "could not create agent profile id", http.StatusInternalServerError)
		return
	}
	profile.ID = hex.EncodeToString(idBytes)
	profile.Version = 1
	profile.CreatedBy = accessFor(r).user
	profile.UpdatedAt = time.Now().UTC()
	store.mu.Lock()
	if !store.contextPolicyBindingValidLocked(profile.ContextPolicyID) {
		store.mu.Unlock()
		http.Error(w, "context_policy_id must name an active context policy", http.StatusBadRequest)
		return
	}
	if !store.packBindingsValidLocked(profile.InstructionPackIDs) {
		store.mu.Unlock()
		http.Error(w, "instruction_pack_ids must name at most 4 active instruction packs", http.StatusBadRequest)
		return
	}
	if !store.personaBindingValidLocked(profile.PersonaID) {
		store.mu.Unlock()
		http.Error(w, "persona_id must name an active saved persona", http.StatusBadRequest)
		return
	}
	store.items[profile.ID] = profile
	if err := store.persistLocked(); err != nil {
		delete(store.items, profile.ID)
		store.mu.Unlock()
		http.Error(w, "could not persist agent profile", http.StatusInternalServerError)
		return
	}
	store.mu.Unlock()
	writeJSON(w, http.StatusCreated, profile)
}

func (store *agentProfileStore) update(w http.ResponseWriter, r *http.Request) {
	var input agentProfileInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	profile, ok := input.profile(w)
	if !ok {
		return
	}
	if !store.validPersonaBinding(profile.PersonaID) {
		http.Error(w, "persona_id must name an active saved persona", http.StatusBadRequest)
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 16 {
		http.Error(w, "agent profile id must be 32 hexadecimal characters", http.StatusBadRequest)
		return
	}
	store.mu.Lock()
	previous, exists := store.items[id]
	if !exists {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if !accessFor(r).owns(previous.CreatedBy) {
		store.mu.Unlock()
		http.Error(w, "only the profile's creator or an administrator can change it", http.StatusForbidden)
		return
	}
	if input.ExpectedVersion != nil && *input.ExpectedVersion != previous.Version {
		store.mu.Unlock()
		http.Error(w, fmt.Sprintf("agent profile changed since version %d was read (current version %d); reload and retry",
			*input.ExpectedVersion, previous.Version), http.StatusConflict)
		return
	}
	if input.InstructionPackIDs == nil {
		profile.InstructionPackIDs = slices.Clone(previous.InstructionPackIDs)
	}
	if input.ContextPolicyID == nil {
		profile.ContextPolicyID = previous.ContextPolicyID
	}
	if (profile.ContextPolicyID != previous.ContextPolicyID || profile.Status == "active") && !store.contextPolicyBindingValidLocked(profile.ContextPolicyID) {
		store.mu.Unlock()
		http.Error(w, "context_policy_id must name an active context policy", http.StatusBadRequest)
		return
	}
	if (!slices.Equal(profile.InstructionPackIDs, previous.InstructionPackIDs) || profile.Status == "active") && !store.packBindingsValidLocked(profile.InstructionPackIDs) {
		store.mu.Unlock()
		http.Error(w, "instruction_pack_ids must name at most 4 active instruction packs", http.StatusBadRequest)
		return
	}
	if !store.personaBindingValidLocked(profile.PersonaID) {
		store.mu.Unlock()
		http.Error(w, "persona_id must name an active saved persona", http.StatusBadRequest)
		return
	}
	profile.ID, profile.CreatedBy = id, previous.CreatedBy
	profile.Version = previous.Version + 1
	profile.UpdatedAt = time.Now().UTC()
	store.items[id] = profile
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		store.mu.Unlock()
		http.Error(w, "could not persist agent profile", http.StatusInternalServerError)
		return
	}
	store.mu.Unlock()
	writeJSON(w, http.StatusOK, profile)
}

func (store *agentProfileStore) validPersonaBinding(id string) bool {
	if id == "" {
		return true
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	return store.personaBindingValidLocked(id)
}

func (store *agentProfileStore) personaBindingValidLocked(id string) bool {
	if id == "" {
		return true
	}
	persona, exists := store.personas[id]
	return exists && persona.Status == "active"
}

func (store *agentProfileStore) snapshot(profile agentProfile) agentProfile {
	profile.Tools = append([]string{}, profile.Tools...)
	store.mu.RLock()
	profile.InstructionSnapshots = store.packSnapshotsLocked(profile.InstructionPackIDs)
	profile.ContextPolicySnapshot = store.contextPolicySnapshotLocked(profile.ContextPolicyID)
	store.mu.RUnlock()
	if profile.PersonaID == "" {
		return profile
	}
	store.mu.RLock()
	persona, exists := store.personas[profile.PersonaID]
	store.mu.RUnlock()
	if exists {
		persona.Responsibilities = append([]string{}, persona.Responsibilities...)
		profile.PersonaSnapshot = &persona
	}
	return profile
}

func (store *agentProfileStore) activeSnapshot(profile agentProfile) (agentProfile, bool) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	if profile.Status != "active" {
		return agentProfile{}, false
	}
	if profile.PersonaID != "" {
		persona, exists := store.personas[profile.PersonaID]
		if !exists || persona.Status != "active" {
			return agentProfile{}, false
		}
		persona.Responsibilities = append([]string{}, persona.Responsibilities...)
		profile.PersonaSnapshot = &persona
	}
	if !store.packBindingsValidLocked(profile.InstructionPackIDs) || !store.contextPolicyBindingValidLocked(profile.ContextPolicyID) {
		return agentProfile{}, false
	}
	profile.InstructionSnapshots = store.packSnapshotsLocked(profile.InstructionPackIDs)
	profile.ContextPolicySnapshot = store.contextPolicySnapshotLocked(profile.ContextPolicyID)
	profile.Tools = append([]string{}, profile.Tools...)
	return profile, true
}

func (input agentProfileInput) profile(w http.ResponseWriter) (agentProfile, bool) {
	profile := agentProfile{
		Name: strings.TrimSpace(input.Name), Description: strings.TrimSpace(input.Description),
		Provider: strings.TrimSpace(input.Provider), Model: strings.TrimSpace(input.Model),
		Status: input.Status, SystemPrompt: strings.TrimSpace(input.SystemPrompt),
		GoalPrompt: strings.TrimSpace(input.GoalPrompt), Tools: append([]string{}, input.Tools...),
		PersonaID: strings.ToLower(strings.TrimSpace(input.PersonaID)),
	}
	if input.ContextPolicyID != nil {
		profile.ContextPolicyID = strings.ToLower(strings.TrimSpace(*input.ContextPolicyID))
	}
	if input.InstructionPackIDs != nil {
		for _, id := range *input.InstructionPackIDs {
			if id = strings.ToLower(strings.TrimSpace(id)); !slices.Contains(profile.InstructionPackIDs, id) {
				profile.InstructionPackIDs = append(profile.InstructionPackIDs, id)
			}
		}
	}
	if profile.Status == "" {
		profile.Status = "active"
	}
	if profile.Name == "" || len(profile.Name) > 100 || len(profile.Description) > 500 ||
		!validAgentProvider(profile.Provider) || !validAgentModel(profile.Model) ||
		(profile.Status != "active" && profile.Status != "disabled") ||
		len(profile.SystemPrompt) > 20_000 || len(profile.GoalPrompt) > 5_000 || !validAgentTools(profile.Tools) {
		http.Error(w, "invalid agent profile fields or unsupported tools", http.StatusBadRequest)
		return agentProfile{}, false
	}
	return profile, true
}
