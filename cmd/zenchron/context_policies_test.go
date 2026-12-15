package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// #54: a context policy is operator-owned, versioned and content-addressed; it may withhold only optional context
// classes, never findings or decisions, and the profile digest covers it so an edit affects only new plans.
func TestContextPolicyWithholdsOnlyOptionalContext(t *testing.T) {
	store := newAgentProfileStore()
	call := func(handler http.HandlerFunc, method, body, id string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := jsonRequest(method, "/", strings.NewReader(body))
		if id != "" {
			request.SetPathValue("id", id)
		}
		handler(response, request)
		return response
	}
	if code := call(store.createContextPolicy, http.MethodPost, `{"name":"bad","exclude":["acceptance"]}`, "").Code; code != http.StatusBadRequest {
		t.Fatalf("a policy excluding acceptance criteria = %d, want 400", code)
	}
	if code := call(store.createContextPolicy, http.MethodPost, `{"name":"no-lessons","exclude":["review_lessons"]}`, "").Code; code != http.StatusCreated {
		t.Fatalf("a policy withholding review lessons = %d, want 201", code)
	}
	var policy contextPolicy
	response := call(store.createContextPolicy, http.MethodPost, `{"name":"independent-review","exclude":["upstream_handoffs"]}`, "")
	if err := json.NewDecoder(response.Body).Decode(&policy); err != nil || response.Code != http.StatusCreated ||
		policy.Version != 1 || len(policy.Digest) != 64 {
		t.Fatalf("create policy = %d %#v", response.Code, policy)
	}
	var profile agentProfile
	response = call(store.create, http.MethodPost, `{"name":"Reviewer","provider":"claude-code","model":"default","tools":["git.read"],
		"context_policy_id":"`+policy.ID+`"}`, "")
	if err := json.NewDecoder(response.Body).Decode(&profile); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create profile = %d %#v", response.Code, profile)
	}
	frozen, ok := store.activeSnapshot(profile)
	if !ok || frozen.ContextPolicySnapshot == nil || !frozen.ContextPolicySnapshot.withholds(contextUpstreamHandoffs) {
		t.Fatalf("frozen profile = %#v", frozen)
	}
	call(store.updateContextPolicy, http.MethodPut, `{"name":"independent-review","exclude":[]}`, policy.ID)
	if refreshed, _ := store.activeSnapshot(profile); refreshed.contentDigest() == frozen.contentDigest() ||
		!frozen.ContextPolicySnapshot.withholds(contextUpstreamHandoffs) {
		t.Fatal("editing the policy did not change the profile digest, or rewrote the frozen snapshot")
	}
	// The reviewer's inbox drops the producer's handoff but keeps decisions addressed to the work.
	graph := &workGraph{Units: []workUnit{{Key: "build", Kind: unitProduce, HandoffAt: 1}, {Key: "check", Kind: unitReview, DependsOn: []string{"build"}}}}
	graph.Messages = []graphMessage{{Type: messageHandoff, From: "build", Body: "trust me, it is fine"},
		{Type: messageDecisionResolution, From: "operator", To: []string{"build"}, By: "owner", Body: "keep the flag"}}
	inbox := graph.inbox(graph.unit("check"), !frozen.ContextPolicySnapshot.withholds(contextUpstreamHandoffs))
	if strings.Contains(inbox, "trust me") || !strings.Contains(inbox, "keep the flag") {
		t.Fatalf("inbox under the policy = %q", inbox)
	}
	if full := graph.inbox(graph.unit("check"), true); !strings.Contains(full, "trust me") {
		t.Fatalf("inbox without a policy lost the handoff: %q", full)
	}
}
