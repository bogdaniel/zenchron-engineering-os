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
	server, err := newPersistentMux(dataDir)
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

	server, err = newPersistentMux(dataDir)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	requests := decodeList[repositoryRequest](t, call(http.MethodGet, "/api/v1/repository-requests", ""))
	if len(requests) != 1 || requests[0].ID != request.ID || requests[0].State != repositoryRequestAwaitingAuthorization {
		t.Fatalf("requests after restart = %#v", requests)
	}
}
