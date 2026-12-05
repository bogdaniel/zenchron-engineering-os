package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestStoryAttachmentsAreStoredVerifiedAndScoped(t *testing.T) {
	h := newStoryHarness(t)
	shop := strings.Repeat("a", 32)
	_, created, _ := h.call("alice", http.MethodPost, "/api/v1/products/"+shop+"/stories", `{"title":"Kickoff"}`)
	upload := func(user, contentType, name string, body []byte) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/stories/"+created.ID+"/attachments", bytes.NewReader(body))
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("X-Zenchron-File-Name", name)
		request = withRequestAccess(request, requestAccess{enforced: true, user: user, policy: &accessFile{}})
		response := httptest.NewRecorder()
		h.mux.ServeHTTP(response, request)
		return response
	}
	if code := upload("alice", "application/x-msdownload", "setup.exe", []byte("MZ")).Code; code != http.StatusUnsupportedMediaType {
		t.Fatalf("executable upload = %d, want 415", code)
	}
	if code := upload("bob", "text/plain", "brief.txt", []byte("hi")).Code; code != http.StatusNotFound {
		t.Fatalf("upload outside the product = %d, want 404", code)
	}
	if code, _, _ := h.call("alice", http.MethodPost, "/api/v1/stories/"+created.ID+"/entries",
		`{"kind":"attachment","text":"forged"}`); code != http.StatusBadRequest {
		t.Fatalf("attachment entry without an upload = %d, want 400", code)
	}
	response := upload("alice", "text/plain", "../../brief.txt", []byte("Ten payment methods."))
	var stored story
	if err := json.NewDecoder(response.Body).Decode(&stored); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("upload = %d %v", response.Code, err)
	}
	entry := stored.Entries[0]
	if entry.Attachment == nil || entry.Attachment.Size != 20 || entry.Attachment.Name != "../../brief.txt" {
		t.Fatalf("attachment entry = %#v", entry)
	}
	download := func(user string) *httptest.ResponseRecorder {
		request := withRequestAccess(httptest.NewRequest(http.MethodGet, "/api/v1/stories/"+created.ID+"/attachments/"+entry.ID, nil),
			requestAccess{enforced: true, user: user, policy: &accessFile{}})
		response := httptest.NewRecorder()
		h.mux.ServeHTTP(response, request)
		return response
	}
	if got := download("alice"); got.Code != http.StatusOK || got.Body.String() != "Ten payment methods." ||
		got.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download = %d %q", got.Code, got.Body.String())
	}
	if code := download("bob").Code; code != http.StatusNotFound {
		t.Fatalf("download outside the product = %d, want 404", code)
	}
	if err := os.WriteFile(h.store.attachmentPath(created.ID, entry.ID), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := download("alice").Code; code != http.StatusConflict {
		t.Fatalf("tampered download = %d, want 409", code)
	}
	if _, err := openStoryStore(h.store.path, h.store.products); err != nil {
		t.Fatalf("reload with an attachment entry: %v", err)
	}
}
