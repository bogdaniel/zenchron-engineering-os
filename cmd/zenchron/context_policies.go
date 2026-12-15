package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Context classes a ContextPolicy may withhold from a unit's run (#54). Context that obligations depend on (acceptance
// criteria, findings, decisions, the candidate diff and the result contract) is not a class and is always given.
const (
	contextProductContext       = "product_context"
	contextObjectiveDescription = "objective_description"
	contextUpstreamHandoffs     = "upstream_handoffs"
	contextReviewLessons        = "review_lessons"
)

var excludableContextClasses = []string{contextObjectiveDescription, contextProductContext, contextUpstreamHandoffs,
	contextReviewLessons}

// contextPolicy is a versioned, content-addressed, operator-owned rule for context selection. It grants no authority,
// and editing it affects only new plan revisions: plans freeze the version they were proposed with.
type contextPolicy struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Exclude   []string  `json:"exclude"`
	Status    string    `json:"status"`
	Version   int       `json:"version"`
	Digest    string    `json:"digest"`
	UpdatedAt time.Time `json:"updated_at"`
	CreatedBy string    `json:"created_by,omitempty"`
}

type contextPolicyInput struct {
	Name    string   `json:"name"`
	Exclude []string `json:"exclude"`
	Status  string   `json:"status"`
}

func contextPolicyDigest(name string, exclude []string) string {
	data, _ := json.Marshal(struct {
		Name    string   `json:"name"`
		Exclude []string `json:"exclude"`
	}{name, exclude})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func validContextPolicyFields(name string, exclude []string, status string) bool {
	if strings.TrimSpace(name) == "" || len(name) > 100 || (status != "active" && status != "disabled") {
		return false
	}
	for index, class := range exclude {
		if !slices.Contains(excludableContextClasses, class) || slices.Contains(exclude[:index], class) {
			return false
		}
	}
	return true
}

func validStoredContextPolicy(policy contextPolicy) bool {
	return validContextPolicyFields(policy.Name, policy.Exclude, policy.Status) && policy.Version > 0 &&
		!policy.UpdatedAt.IsZero() && policy.Digest == contextPolicyDigest(policy.Name, policy.Exclude)
}

func (input contextPolicyInput) policy() (contextPolicy, bool) {
	policy := contextPolicy{Name: strings.TrimSpace(input.Name), Exclude: slices.Clone(input.Exclude), Status: input.Status}
	if policy.Exclude == nil {
		policy.Exclude = []string{}
	}
	slices.Sort(policy.Exclude)
	if policy.Status == "" {
		policy.Status = "active"
	}
	policy.Digest = contextPolicyDigest(policy.Name, policy.Exclude)
	return policy, validContextPolicyFields(policy.Name, policy.Exclude, policy.Status)
}

// withholds reports whether a frozen policy withholds a context class; no policy withholds nothing.
func (policy *contextPolicy) withholds(class string) bool {
	return policy != nil && slices.Contains(policy.Exclude, class)
}

const contextPolicyFieldsError = "a context policy needs a name of at most 100 bytes and may exclude only " +
	"objective_description, product_context, upstream_handoffs and review_lessons"

func (store *agentProfileStore) listContextPolicies(w http.ResponseWriter, _ *http.Request) {
	store.mu.RLock()
	items := make([]contextPolicy, 0, len(store.contextPolicies))
	for _, item := range store.contextPolicies {
		items = append(items, item)
	}
	store.mu.RUnlock()
	slices.SortFunc(items, func(a, b contextPolicy) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, items)
}

func (store *agentProfileStore) createContextPolicy(w http.ResponseWriter, r *http.Request) {
	var input contextPolicyInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	policy, ok := input.policy()
	if !ok {
		http.Error(w, contextPolicyFieldsError, http.StatusBadRequest)
		return
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		http.Error(w, "could not create context policy id", http.StatusInternalServerError)
		return
	}
	policy.ID, policy.Version, policy.CreatedBy, policy.UpdatedAt = hex.EncodeToString(id), 1, accessFor(r).user, time.Now().UTC()
	store.mu.Lock()
	defer store.mu.Unlock()
	store.contextPolicies[policy.ID] = policy
	if err := store.persistLocked(); err != nil {
		delete(store.contextPolicies, policy.ID)
		http.Error(w, "could not persist context policy", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, policy)
}

func (store *agentProfileStore) updateContextPolicy(w http.ResponseWriter, r *http.Request) {
	var input contextPolicyInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	policy, ok := input.policy()
	if !ok {
		http.Error(w, contextPolicyFieldsError, http.StatusBadRequest)
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	store.mu.Lock()
	defer store.mu.Unlock()
	previous, exists := store.contextPolicies[id]
	if !exists {
		http.NotFound(w, r)
		return
	}
	if !accessFor(r).owns(previous.CreatedBy) {
		http.Error(w, "only the policy's creator or an administrator can change it", http.StatusForbidden)
		return
	}
	policy.ID, policy.CreatedBy, policy.Version, policy.UpdatedAt = id, previous.CreatedBy, previous.Version+1, time.Now().UTC()
	store.contextPolicies[id] = policy
	if err := store.persistLocked(); err != nil {
		store.contextPolicies[id] = previous
		http.Error(w, "could not persist context policy", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

// contextPolicyBindingValidLocked reports whether a profile's policy reference is empty or names an active policy.
func (store *agentProfileStore) contextPolicyBindingValidLocked(id string) bool {
	if id == "" {
		return true
	}
	policy, exists := store.contextPolicies[id]
	return exists && policy.Status == "active"
}

// contextPolicySnapshotLocked copies the referenced policy for freezing into a plan.
func (store *agentProfileStore) contextPolicySnapshotLocked(id string) *contextPolicy {
	policy, exists := store.contextPolicies[id]
	if id == "" || !exists {
		return nil
	}
	policy.Exclude = slices.Clone(policy.Exclude)
	return &policy
}
