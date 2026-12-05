package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestArchivedProductKeepsStoriesReadableButRefusesWrites(t *testing.T) {
	server := newMux()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		server.ServeHTTP(response, jsonRequest(method, path, strings.NewReader(body)))
		return response
	}
	var created product
	_ = json.NewDecoder(call(http.MethodPost, "/api/v1/products", `{"name":"Shop","repository_ids":[]}`).Body).Decode(&created)
	var item story
	_ = json.NewDecoder(call(http.MethodPost, "/api/v1/products/"+created.ID+"/stories", `{"title":"Kickoff"}`).Body).Decode(&item)
	if response := call(http.MethodPost, "/api/v1/products/"+created.ID+"/archive", ""); response.Code != http.StatusNoContent {
		t.Fatalf("archive = %d %s", response.Code, response.Body)
	}
	if code := call(http.MethodPost, "/api/v1/stories/"+item.ID+"/entries", `{"kind":"note","text":"late"}`).Code; code != http.StatusConflict {
		t.Fatalf("append to an archived product's story = %d, want 409", code)
	}
	if code := call(http.MethodPost, "/api/v1/products/"+created.ID+"/stories", `{"title":"Late"}`).Code; code != http.StatusConflict {
		t.Fatalf("new story in an archived product = %d, want 409", code)
	}
	if code := call(http.MethodGet, "/api/v1/stories/"+item.ID, "").Code; code != http.StatusOK {
		t.Fatalf("reading an archived product's story = %d, want 200", code)
	}
}
