package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// #54: a product's EngineeringPolicy compiles typed obligations against every plan. Vendor-family independence is
// not satisfied by two profiles of the same vendor, an unmet obligation is explained, and a policy tightened after a
// proposal fails that plan closed at approval.
func TestEngineeringPolicyObligationsFailPlansClosed(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	products := harness.store.graphs.objectives.products
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: harness.profile.UpdatedAt, UpdatedAt: harness.profile.UpdatedAt}
	var created objective
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Payments","product_id":"`+productID+`"}`)
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: HTTP %d, %v", response.Code, err)
	}
	harness.objectiveID = created.ID
	policyPath := "/api/v1/products/" + productID + "/engineering-policy"
	if code := harness.call(http.MethodPut, policyPath, `{"min_reviews":1,"independence":["vendor"]}`).Code; code != http.StatusBadRequest {
		t.Fatalf("unknown independence dimension = %d, want 400", code)
	}
	var policy engineeringPolicy
	response = harness.call(http.MethodPut, policyPath, `{"min_reviews":1,"independence":["vendor_family"]}`)
	if err := json.NewDecoder(response.Body).Decode(&policy); err != nil || response.Code != http.StatusOK || policy.Version != 1 ||
		len(policy.Digest) != 64 {
		t.Fatalf("save policy = %d %#v", response.Code, policy)
	}
	// Every profile in the harness is Codex: a Codex reviewer is profile-independent but not vendor-independent.
	_, result := harness.propose(harness.reviewedPlan())
	if result.StatusCode != http.StatusBadRequest {
		t.Fatalf("same-vendor review plan = HTTP %d, want 400", result.StatusCode)
	}
	body := harness.call(http.MethodPost, "/api/v1/objectives/"+harness.objectiveID+"/plans", harness.reviewedPlan()).Body.String()
	if !strings.Contains(body, "independent of the producer in vendor_family") || !strings.Contains(body, "no active read-only profile qualifies") ||
		!strings.Contains(body, `\"ui\"`) {
		t.Fatalf("refusal does not explain the obligations: %s", body)
	}
	claude := agentProfile{ID: strings.Repeat("e", 32), Name: "Claude reviewer", Provider: "claude-code", Model: "default",
		Status: "active", Tools: []string{"git.read"}, Version: 1, UpdatedAt: harness.profile.UpdatedAt}
	harness.store.agents.items[claude.ID] = claude
	plan, result := harness.propose(harness.planBody(
		unitJSON("api", unitProduce, harness.profile.ID), unitJSON("ui", unitProduce, harness.second.ID),
		unitJSON("review-api", unitReview, claude.ID, "api"), unitJSON("review-ui", unitReview, claude.ID, "ui"),
		unitJSON("integrate", unitIntegrate, "", "review-api", "review-ui"),
		unitJSON("review-all", unitReview, harness.reviewer.ID, "integrate")))
	if result.StatusCode != http.StatusCreated {
		t.Fatalf("vendor-independent plan = HTTP %d", result.StatusCode)
	}
	// The policy is tightened after the proposal: the current version decides, so approval fails closed.
	harness.call(http.MethodPut, policyPath, `{"min_reviews":2,"independence":["vendor_family"]}`)
	if _, status := harness.approve(plan.Revision); status != http.StatusConflict {
		t.Fatalf("approval under a tightened policy = HTTP %d, want 409", status)
	}
	if guidance := harness.store.agents.policyGuidance(productID); !strings.Contains(guidance, "Engineering policy v2") ||
		!strings.Contains(guidance, "2 review unit(s)") {
		t.Fatalf("planner guidance = %q", guidance)
	}
}

// #1014: under an access policy, only the policy's last editor or an administrator may save a new version. Without an
// access policy the check is open (requestAccess.owns), which docs/architecture/adr-action-scoped-autonomy.md records.
func TestEngineeringPolicyEditRefusesAnotherUserUnderAccessPolicy(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	repository := "github.com/acme/platform"
	harness.store.graphs.objectives.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, AccessRepositories: map[string]string{testProjectID: repository},
		CreatedAt: harness.profile.UpdatedAt, UpdatedAt: harness.profile.UpdatedAt}
	policy := &accessFile{Users: map[string][]string{"alice": {repository}, "bob": {repository}}}
	as := func(user string) requestAccess {
		return requestAccess{enforced: true, user: user, repositories: policy.Users[user], policy: policy}
	}
	policyPath := "/api/v1/products/" + productID + "/engineering-policy"
	if code := harness.callAs(as("alice"), http.MethodPut, policyPath, `{"min_reviews":1}`).Code; code != http.StatusOK {
		t.Fatalf("first save by alice = HTTP %d", code)
	}
	if code := harness.callAs(as("bob"), http.MethodPut, policyPath, `{"min_reviews":0}`).Code; code != http.StatusForbidden {
		t.Fatalf("save by bob over alice's policy = HTTP %d, want 403", code)
	}
	if current := harness.store.agents.policies[productID]; current.Version != 1 || current.UpdatedBy != "alice" {
		t.Fatalf("policy after the refused save = v%d by %q", current.Version, current.UpdatedBy)
	}
	if code := harness.callAs(as("alice"), http.MethodPut, policyPath, `{"min_reviews":2}`).Code; code != http.StatusOK {
		t.Fatalf("second save by alice = HTTP %d", code)
	}
}
