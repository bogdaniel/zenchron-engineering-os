package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRepositoryRequestValidatesAndPreviewsWithoutCreatingAnything(t *testing.T) {
	dataDir := t.TempDir()
	server, err := newPersistentMux(dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:41000"
		server.ServeHTTP(response, request)
		return response
	}
	heartbeat := `{"name":"Mac","providers":[],"projects":[]}`
	if response := call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", heartbeat); response.Code != http.StatusOK {
		t.Fatalf("heartbeat = HTTP %d %s", response.Code, response.Body.String())
	}
	for _, body := range []string{
		`{"owner":"bogdaniel","name":"bad name","worker_id":"` + testWorkerID + `"}`,
		`{"owner":"bogdaniel","name":"shop.git","worker_id":"` + testWorkerID + `"}`,
		`{"owner":"bogdaniel","name":"..","worker_id":"` + testWorkerID + `"}`,
		`{"owner":"-bad-","name":"shop","worker_id":"` + testWorkerID + `"}`,
		`{"owner":"bogdaniel","name":"shop","worker_id":"` + strings.Repeat("f", 32) + `"}`,
	} {
		if response := call(http.MethodPost, "/api/v1/repository-requests", body); response.Code != http.StatusBadRequest {
			t.Errorf("invalid request %s = HTTP %d", body, response.Code)
		}
	}
	created := call(http.MethodPost, "/api/v1/repository-requests", `{"owner":"bogdaniel","name":"zenchron-shop","worker_id":"`+testWorkerID+`"}`)
	var request repositoryRequest
	if err := json.NewDecoder(created.Body).Decode(&request); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create request: HTTP %d %v", created.Code, err)
	}
	if !request.Private || request.State != repositoryRequestAwaitingAuthorization || request.WorkerName != "Mac" ||
		request.Owner != "bogdaniel" || request.Name != "zenchron-shop" {
		t.Fatalf("request preview = %#v", request)
	}
	// No product is registered until the repository exists and is cloned.
	if listed := decodeList[product](t, call(http.MethodGet, "/api/v1/products", "")); len(listed) != 0 {
		t.Fatalf("a request registered a product: %#v", listed)
	}

	server, err = newPersistentMux(dataDir, nil)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	requests := decodeList[repositoryRequest](t, call(http.MethodGet, "/api/v1/repository-requests", ""))
	if len(requests) != 1 || requests[0].ID != request.ID || requests[0].State != repositoryRequestAwaitingAuthorization {
		t.Fatalf("requests after restart = %#v", requests)
	}
}

func TestRepositoryRequestPolicyEnforcesWorkerAndCreatorBoundaries(t *testing.T) {
	h := newAccessHarness(t)
	for _, worker := range []struct{ id, token string }{
		{aliceWorkerID, aliceToken}, {bobWorkerID, bobToken}, {sharedWorkerID, sharedToken},
	} {
		if got := h.heartbeat(worker.id, worker.token, ""); got != http.StatusOK {
			t.Fatalf("heartbeat for %s = HTTP %d", worker.id, got)
		}
	}
	create := func(login, owner, name, workerID string) *httptest.ResponseRecorder {
		return h.user(login, http.MethodPost, "/api/v1/repository-requests",
			`{"owner":"`+owner+`","name":"`+name+`","worker_id":"`+workerID+`"}`)
	}
	if r := create("alice", "bob", "wrong-owner", aliceWorkerID); r.Code != http.StatusForbidden {
		t.Fatalf("Alice submitting under Bob's account = HTTP %d: %s", r.Code, r.Body.String())
	}
	if r := create("alice", "alice", "wrong-worker", bobWorkerID); r.Code != http.StatusBadRequest {
		t.Fatalf("Alice submitting on Bob's worker = HTTP %d: %s", r.Code, r.Body.String())
	}
	for _, item := range []struct{ login, name, worker string }{
		{"alice", "alice-own", aliceWorkerID}, {"alice", "alice-shared", sharedWorkerID},
		{"bob", "bob-own", bobWorkerID},
	} {
		if r := create(item.login, item.login, item.name, item.worker); r.Code != http.StatusCreated {
			t.Fatalf("%s/%s = HTTP %d: %s", item.login, item.name, r.Code, r.Body.String())
		}
	}
	for _, item := range []struct {
		login string
		want  int
	}{{"alice", 2}, {"bob", 1}} {
		got := decodeList[repositoryRequest](t, h.user(item.login, http.MethodGet, "/api/v1/repository-requests", ""))
		if len(got) != item.want {
			t.Fatalf("%s sees %d requests, want %d: %#v", item.login, len(got), item.want, got)
		}
		for _, req := range got {
			if req.CreatedBy != item.login || req.Owner != item.login {
				t.Fatalf("%s can see request belonging to %s: %#v", item.login, req.CreatedBy, req)
			}
		}
	}
}

func TestRepositoryRequestSignedInWithoutPolicyCannotCrossAccountOrReadOthers(t *testing.T) {
	// newMux is deliberately in memory. An auth-only deployment has a login but no access policy.
	server := newMux()
	call := func(login, method, path, body string) *httptest.ResponseRecorder {
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:41000"
		if login != "" {
			request = withRequestAccess(request, requestAccess{user: login})
		}
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		return response
	}
	if r := call("", http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat",
		`{"name":"Mac","providers":[],"projects":[]}`); r.Code != http.StatusOK {
		t.Fatalf("heartbeat = HTTP %d: %s", r.Code, r.Body.String())
	}
	create := func(login, owner, name string) *httptest.ResponseRecorder {
		return call(login, http.MethodPost, "/api/v1/repository-requests",
			`{"owner":"`+owner+`","name":"`+name+`","worker_id":"`+testWorkerID+`"}`)
	}
	if r := create("alice", "bob", "other-owner"); r.Code != http.StatusForbidden {
		t.Fatalf("signed-in cross-account request = HTTP %d: %s", r.Code, r.Body.String())
	}
	for _, item := range []struct{ login, name string }{{"alice", "alice-repo"}, {"bob", "bob-repo"}} {
		if r := create(item.login, item.login, item.name); r.Code != http.StatusCreated {
			t.Fatalf("in-memory request from %s = HTTP %d: %s", item.login, r.Code, r.Body.String())
		}
	}
	for _, login := range []string{"alice", "bob"} {
		got := decodeList[repositoryRequest](t, call(login, http.MethodGet, "/api/v1/repository-requests", ""))
		if len(got) != 1 || got[0].CreatedBy != login {
			t.Fatalf("%s sees cross-account requests: %#v", login, got)
		}
	}
}
