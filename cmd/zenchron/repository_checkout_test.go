package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func (h *repositoryCreationHarness) created(name string) repositoryRequest {
	if r := h.call("alice", http.MethodGet, h.authorize(h.request(name).ID), ""); r.Code != http.StatusSeeOther {
		h.t.Fatalf("callback = HTTP %d", r.Code)
	}
	return h.only()
}

func (h *repositoryCreationHarness) heartbeat(body string) []workerapi.CloneCommand {
	response := h.call("", http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body)
	var reply workerapi.HeartbeatReply
	if err := json.NewDecoder(response.Body).Decode(&reply); err != nil || response.Code != http.StatusOK {
		h.t.Fatalf("heartbeat: HTTP %d %v", response.Code, err)
	}
	return reply.Clones
}

const checkoutHeartbeat = `{"name":"Mac","providers":[],"projects":[{"id":"cccccccccccccccccccccccccccccccc","name":"shop","branch":"main","git_remote":"github.com/alice/shop"}]}`

func TestCreatedRepositoryIsClonedThenRegisteredAsAProduct(t *testing.T) {
	h := newRepositoryCreationHarness(t, true)
	item := h.created("shop")
	if item.State != repositoryRequestCreated || item.GitHubID == 0 {
		t.Fatalf("created request = %#v", item)
	}
	clones := h.heartbeat(`{"name":"Mac","providers":[],"projects":[]}`)
	if len(clones) != 1 || clones[0].RequestID != item.ID || clones[0].Owner != "alice" || clones[0].Name != "shop" {
		t.Fatalf("clone commands = %#v", clones)
	}
	if got := h.only(); got.State != repositoryRequestCloning {
		t.Fatalf("state after command = %q", got.State)
	}
	if clones := h.heartbeat(checkoutHeartbeat); len(clones) != 0 {
		t.Fatalf("clone commands after checkout = %#v", clones)
	}
	got := h.only()
	if got.State != repositoryRequestRegistered || got.ProductID == "" {
		t.Fatalf("request after checkout = %#v", got)
	}
	products := decodeList[product](t, h.call("alice", http.MethodGet, "/api/v1/products", ""))
	if len(products) != 1 || products[0].ID != got.ProductID || products[0].Name != "shop" ||
		len(products[0].RepositoryIDs) != 1 || products[0].RepositoryIDs[0] != strings.Repeat("c", 32) {
		t.Fatalf("registered products = %#v", products)
	}
	// Later heartbeats neither re-register nor re-clone.
	h.heartbeat(checkoutHeartbeat)
	if products := decodeList[product](t, h.call("alice", http.MethodGet, "/api/v1/products", "")); len(products) != 1 {
		t.Fatalf("products after another heartbeat = %#v", products)
	}
}

func TestRepositoryCheckoutFailuresAreRecordedNotRetried(t *testing.T) {
	h := newRepositoryCreationHarness(t, true)
	item := h.created("shop")
	h.heartbeat(`{"name":"Mac","providers":[],"projects":[]}`)
	clones := h.heartbeat(`{"name":"Mac","providers":[],"projects":[],"clone_results":[{"request_id":"` + item.ID + `","error":"git clone failed: denied"}]}`)
	got := h.only()
	if len(clones) != 0 || got.State != repositoryRequestCloneFailed || !strings.Contains(got.Error, "denied") {
		t.Fatalf("after clone failure: clones %#v request %#v", clones, got)
	}

	h = newRepositoryCreationHarness(t, true)
	if r := h.call("alice", http.MethodPost, "/api/v1/products", `{"name":"shop","repository_ids":[]}`); r.Code != http.StatusCreated {
		t.Fatalf("create same-named product = HTTP %d", r.Code)
	}
	h.created("shop")
	h.heartbeat(checkoutHeartbeat)
	got = h.only()
	if got.State != repositoryRequestRegistrationFailed || got.ProductID != "" || !strings.Contains(got.Error, "already exists") {
		t.Fatalf("after name conflict: %#v", got)
	}
}
