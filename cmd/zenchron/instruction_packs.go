package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
)

// instructionPack is a small, versioned, content-addressed set of model-visible engineering instructions that an
// agent profile references (#54). Packs are operator-owned configuration: they are created and changed only through
// this API, never from repository or candidate content, and an edit makes a new version without touching plans that
// already pinned the old one.
type instructionPack struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Content   string    `json:"content"`
	Status    string    `json:"status"`
	Version   int       `json:"version"`
	Digest    string    `json:"digest"`
	UpdatedAt time.Time `json:"updated_at"`
	CreatedBy string    `json:"created_by,omitempty"`
}

// maxProfileInstructionPacks bounds how many packs one profile may reference.
const maxProfileInstructionPacks = 4

type instructionPackInput struct {
	Name    string `json:"name"`
	Content string `json:"content"`
	Status  string `json:"status"`
}

func instructionDigest(name, content string) string {
	digest := sha256.Sum256([]byte(name + "\x00" + content))
	return hex.EncodeToString(digest[:])
}

func validInstructionPackFields(name, content, status string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= 100 && strings.TrimSpace(content) != "" && len(content) <= 20_000 &&
		(status == "active" || status == "disabled")
}

func validStoredInstructionPack(pack instructionPack) bool {
	return validInstructionPackFields(pack.Name, pack.Content, pack.Status) && pack.Version > 0 && !pack.UpdatedAt.IsZero() &&
		pack.Digest == instructionDigest(pack.Name, pack.Content)
}

func (input instructionPackInput) pack() (instructionPack, bool) {
	pack := instructionPack{Name: strings.TrimSpace(input.Name), Content: strings.TrimSpace(input.Content), Status: input.Status}
	if pack.Status == "" {
		pack.Status = "active"
	}
	pack.Digest = instructionDigest(pack.Name, pack.Content)
	return pack, validInstructionPackFields(pack.Name, pack.Content, pack.Status)
}

func (store *agentProfileStore) listInstructionPacks(w http.ResponseWriter, _ *http.Request) {
	store.mu.RLock()
	items := make([]instructionPack, 0, len(store.packs))
	for _, item := range store.packs {
		items = append(items, item)
	}
	store.mu.RUnlock()
	slices.SortFunc(items, func(a, b instructionPack) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, items)
}

func (store *agentProfileStore) createInstructionPack(w http.ResponseWriter, r *http.Request) {
	var input instructionPackInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	pack, ok := input.pack()
	if !ok {
		http.Error(w, "an instruction pack needs a name of at most 100 bytes and content of at most 20000 bytes", http.StatusBadRequest)
		return
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		http.Error(w, "could not create instruction pack id", http.StatusInternalServerError)
		return
	}
	pack.ID, pack.Version, pack.CreatedBy, pack.UpdatedAt = hex.EncodeToString(id), 1, accessFor(r).user, time.Now().UTC()
	store.mu.Lock()
	defer store.mu.Unlock()
	store.packs[pack.ID] = pack
	if err := store.persistLocked(); err != nil {
		delete(store.packs, pack.ID)
		http.Error(w, "could not persist instruction pack", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, pack)
}

func (store *agentProfileStore) updateInstructionPack(w http.ResponseWriter, r *http.Request) {
	var input instructionPackInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	pack, ok := input.pack()
	if !ok {
		http.Error(w, "an instruction pack needs a name of at most 100 bytes and content of at most 20000 bytes", http.StatusBadRequest)
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	store.mu.Lock()
	defer store.mu.Unlock()
	previous, exists := store.packs[id]
	if !exists {
		http.NotFound(w, r)
		return
	}
	if !accessFor(r).owns(previous.CreatedBy) {
		http.Error(w, "only the pack's creator or an administrator can change it", http.StatusForbidden)
		return
	}
	pack.ID, pack.CreatedBy, pack.Version, pack.UpdatedAt = id, previous.CreatedBy, previous.Version+1, time.Now().UTC()
	store.packs[id] = pack
	if err := store.persistLocked(); err != nil {
		store.packs[id] = previous
		http.Error(w, "could not persist instruction pack", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, pack)
}

// packBindingsValidLocked reports whether every referenced pack exists and is active.
func (store *agentProfileStore) packBindingsValidLocked(ids []string) bool {
	if len(ids) > maxProfileInstructionPacks {
		return false
	}
	for _, id := range ids {
		if pack, exists := store.packs[id]; !exists || pack.Status != "active" {
			return false
		}
	}
	return true
}

// packSnapshotsLocked copies the referenced packs, in the profile's order, for freezing into a plan.
func (store *agentProfileStore) packSnapshotsLocked(ids []string) []instructionPack {
	var snapshots []instructionPack
	for _, id := range ids {
		if pack, exists := store.packs[id]; exists {
			snapshots = append(snapshots, pack)
		}
	}
	return snapshots
}

// instructionText renders frozen packs for the run's system prompt.
func instructionText(packs []instructionPack) string {
	var text strings.Builder
	for _, pack := range packs {
		text.WriteString("\n\nInstruction pack " + pack.Name + " (operator-owned, digest " + pack.Digest[:12] + "):\n" + pack.Content)
	}
	return text.String()
}
