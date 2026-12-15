package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Independence dimensions an EngineeringPolicy can require between a producer and its reviewer (#54). They are
// distinct on purpose: two Claude Code profiles are profile-independent but not provider- or vendor-independent.
const (
	independenceProfile      = "profile"
	independenceProvider     = "provider"
	independenceVendorFamily = "vendor_family"
)

var independenceDimensions = []string{independenceProfile, independenceProvider, independenceVendorFamily}

// vendorFamily groups providers by the model vendor behind them. A provider not listed, such as a native endpoint,
// has no known family ("") and so never counts as vendor-independent (#1021): it may serve any vendor's model.
func vendorFamily(provider string) string {
	switch provider {
	case "codex-cli":
		return "openai"
	case "claude-code":
		return "anthropic"
	}
	return ""
}

// differs reports whether a reviewer differs from an author in one independence dimension. It is the one home of the
// dimensions' meaning; an unknown dimension is never satisfied.
func differs(dimension string, author, reviewer agentProfile) bool {
	switch dimension {
	case independenceProfile:
		return reviewer.ID != "" && reviewer.ID != author.ID
	case independenceProvider:
		return reviewer.Provider != author.Provider
	case independenceVendorFamily:
		family := vendorFamily(reviewer.Provider)
		return family != "" && vendorFamily(author.Provider) != "" && family != vendorFamily(author.Provider)
	}
	return false
}

// policyObligations are what a product's plans must contain. They are compiled against every proposed plan and again
// at approval; a planner may add conservative work but can never remove an obligation, and an unmet one fails closed.
type policyObligations struct {
	// MinReviews is the number of review units each produce unit needs, 0 to 3.
	MinReviews int `json:"min_reviews"`
	// ReviewerRole, when set, requires at least one review of each produce unit by a profile whose persona has it.
	ReviewerRole string `json:"reviewer_role,omitempty"`
	// Independence lists the dimensions every required reviewer must differ from the producer in.
	Independence []string `json:"independence,omitempty"`
	// DeterministicRouting disables learned routing (#821): units routed automatically get the first eligible profile
	// by name, so the choice no longer depends on recorded outcomes.
	DeterministicRouting bool `json:"deterministic_routing,omitempty"`
}

// engineeringPolicy is the one policy system for planning: operator-owned, versioned and content-addressed, one per
// product. Approval authority is not part of it and is never granted by it.
type engineeringPolicy struct {
	ProductID   string            `json:"product_id"`
	Obligations policyObligations `json:"obligations"`
	Version     int               `json:"version"`
	Digest      string            `json:"digest"`
	UpdatedAt   time.Time         `json:"updated_at"`
	UpdatedBy   string            `json:"updated_by,omitempty"`
}

func (obligations policyObligations) digest() string {
	data, _ := json.Marshal(obligations)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (obligations policyObligations) valid() bool {
	if obligations.MinReviews < 0 || obligations.MinReviews > 3 || len(obligations.ReviewerRole) > 200 {
		return false
	}
	if (obligations.ReviewerRole != "" || len(obligations.Independence) > 0) && obligations.MinReviews == 0 {
		return false
	}
	for index, dimension := range obligations.Independence {
		if !slices.Contains(independenceDimensions, dimension) || slices.Contains(obligations.Independence[:index], dimension) {
			return false
		}
	}
	return true
}

func validStoredEngineeringPolicy(policy engineeringPolicy) bool {
	return len(policy.ProductID) == 32 && policy.Obligations.valid() && policy.Version > 0 && !policy.UpdatedAt.IsZero() &&
		policy.Digest == policy.Obligations.digest()
}

// policyFor returns the product's current policy, if any.
func (store *agentProfileStore) policyFor(productID string) (engineeringPolicy, bool) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	policy, exists := store.policies[productID]
	return policy, exists
}

// policyProblems compiles a product's policy against a plan. Each unmet obligation is named, and when no active
// profile could satisfy it the problem says so instead of leaving the plan silently unexecutable.
func (store *agentProfileStore) policyProblems(productID string, proposal planProposal, profiles map[string]agentProfile) []string {
	policy, exists := store.policyFor(productID)
	if !exists || policy.Obligations.MinReviews == 0 {
		return nil
	}
	var problems []string
	for _, producer := range proposal.Units {
		if producer.Kind != unitProduce {
			continue
		}
		made := profiles[producer.AgentID]
		qualifying := 0
		for _, review := range proposal.Units {
			if review.Kind == unitReview && len(review.DependsOn) == 1 && review.DependsOn[0] == producer.Key &&
				policy.Obligations.independent(made, profiles[review.AgentID]) {
				qualifying++
			}
		}
		if qualifying < policy.Obligations.MinReviews {
			problems = append(problems, fmt.Sprintf("engineering policy v%d requires %d review(s) of %q by reviewers %s; the plan has %d%s",
				policy.Version, policy.Obligations.MinReviews, producer.Key, policy.Obligations.describe(), qualifying,
				policy.Obligations.eligibility(made, profiles)))
		}
		if role := policy.Obligations.ReviewerRole; role != "" && !slices.ContainsFunc(proposal.Units, func(review planUnit) bool {
			reviewer := profiles[review.AgentID]
			return review.Kind == unitReview && len(review.DependsOn) == 1 && review.DependsOn[0] == producer.Key &&
				reviewer.PersonaSnapshot != nil && strings.EqualFold(reviewer.PersonaSnapshot.Role, role)
		}) {
			problems = append(problems, fmt.Sprintf("engineering policy v%d requires a review of %q by a %q", policy.Version, producer.Key, role))
		}
	}
	return append(problems, policy.reviewerProblems(proposal, profiles)...)
}

// reviewerProblems holds every review unit, including the integration review that gates publication, to the policy's
// independence (#1021): a review the policy's dimensions forbid is refused, not merely left uncounted.
func (policy engineeringPolicy) reviewerProblems(proposal planProposal, profiles map[string]agentProfile) []string {
	if len(policy.Obligations.Independence) == 0 {
		return nil
	}
	units := make(map[string]planUnit, len(proposal.Units))
	for _, unit := range proposal.Units {
		units[unit.Key] = unit
	}
	var problems []string
	for _, review := range proposal.Units {
		if review.Kind != unitReview || len(review.DependsOn) != 1 {
			continue
		}
		for _, producer := range proposal.reviewedProducers(units[review.DependsOn[0]]) {
			if !policy.Obligations.independent(profiles[producer.AgentID], profiles[review.AgentID]) {
				problems = append(problems, fmt.Sprintf("engineering policy v%d refuses %q as a review of %q: every reviewer must be %s",
					policy.Version, review.Key, producer.Key, policy.Obligations.describe()))
			}
		}
	}
	return problems
}

// independent reports whether a reviewer differs from the producer in every required dimension. A reviewer is never
// independent of a producer with the same profile.
func (obligations policyObligations) independent(producer, reviewer agentProfile) bool {
	if !differs(independenceProfile, producer, reviewer) {
		return false
	}
	for _, dimension := range obligations.Independence {
		if !differs(dimension, producer, reviewer) {
			return false
		}
	}
	return true
}

func (obligations policyObligations) describe() string {
	if len(obligations.Independence) == 0 {
		return "other than the producer's profile"
	}
	return "independent of the producer in " + strings.Join(obligations.Independence, ", ")
}

// eligibility explains when no active read-only profile could serve as a qualifying reviewer at all.
func (obligations policyObligations) eligibility(producer agentProfile, profiles map[string]agentProfile) string {
	for _, candidate := range profiles {
		if candidate.Status == "active" && !slices.Contains(candidate.Tools, "code.write") && obligations.independent(producer, candidate) {
			return ""
		}
	}
	return "; no active read-only profile qualifies, so the plan stays blocked until one exists"
}

// guidance states the obligations for the planner, so it can plan for them instead of being refused.
func (store *agentProfileStore) policyGuidance(productID string) string {
	policy, exists := store.policyFor(productID)
	if !exists || policy.Obligations.MinReviews == 0 {
		return ""
	}
	text := fmt.Sprintf("\nEngineering policy v%d (binding; a plan that does not meet it is refused): every produce unit needs %d "+
		"review unit(s) by reviewers %s", policy.Version, policy.Obligations.MinReviews, policy.Obligations.describe())
	if role := policy.Obligations.ReviewerRole; role != "" {
		text += fmt.Sprintf(", at least one of them by a profile whose persona role is %q", role)
	}
	return text + ".\n"
}

// engineeringPolicy answers GET /api/v1/products/{id}/engineering-policy for a product the caller may see.
func (store *workGraphStore) engineeringPolicy(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	if item, exists := store.objectives.products.get(id); !exists || !item.visible(accessFor(r)) {
		http.NotFound(w, r)
		return
	}
	policy, exists := store.agents.policyFor(id)
	if !exists {
		writeJSON(w, http.StatusOK, map[string]any{"product_id": id, "configured": false})
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

// saveEngineeringPolicy answers PUT /api/v1/products/{id}/engineering-policy: every save is a new version. Plans
// already approved keep executing as approved; proposals are checked against the current version at approval.
func (store *workGraphStore) saveEngineeringPolicy(w http.ResponseWriter, r *http.Request) {
	var input policyObligations
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.ReviewerRole = strings.TrimSpace(input.ReviewerRole)
	if input.Independence == nil {
		input.Independence = []string{}
	}
	if !input.valid() {
		http.Error(w, "min_reviews is 0 to 3 (and at least 1 with a reviewer_role or independence); independence may "+
			"list profile, provider and vendor_family", http.StatusBadRequest)
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	access := accessFor(r)
	if item, exists := store.objectives.products.get(id); !exists || !item.visible(access) || !item.active() {
		http.NotFound(w, r)
		return
	}
	agents := store.agents
	agents.mu.Lock()
	defer agents.mu.Unlock()
	previous, existed := agents.policies[id]
	if existed && !access.owns(previous.UpdatedBy) {
		http.Error(w, "only the policy's last editor or an administrator can change it", http.StatusForbidden)
		return
	}
	policy := engineeringPolicy{ProductID: id, Obligations: input, Version: previous.Version + 1, Digest: input.digest(),
		UpdatedAt: time.Now().UTC(), UpdatedBy: access.user}
	agents.policies[id] = policy
	if err := agents.persistLocked(); err != nil {
		if existed {
			agents.policies[id] = previous
		} else {
			delete(agents.policies, id)
		}
		http.Error(w, "could not persist the engineering policy", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}
