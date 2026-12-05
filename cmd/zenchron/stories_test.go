package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type storyHarness struct {
	t     *testing.T
	store *storyStore
	mux   *http.ServeMux
}

func newStoryHarness(t *testing.T) storyHarness {
	products := newProductStore()
	now := time.Now().UTC()
	products.items[strings.Repeat("a", 32)] = product{ID: strings.Repeat("a", 32), Name: "Shop", CreatedBy: "alice",
		CreatedAt: now, UpdatedAt: now}
	products.items[strings.Repeat("b", 32)] = product{ID: strings.Repeat("b", 32), Name: "Other", CreatedBy: "bob",
		CreatedAt: now, UpdatedAt: now}
	store, err := openStoryStore(filepath.Join(t.TempDir(), "stories.json"), products)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	store.routes(mux)
	return storyHarness{t, store, mux}
}

func (h storyHarness) call(user, method, path, body string) (int, story, string) {
	h.t.Helper()
	request := withRequestAccess(jsonRequest(method, path, strings.NewReader(body)),
		requestAccess{enforced: true, user: user, policy: &accessFile{}})
	response := httptest.NewRecorder()
	h.mux.ServeHTTP(response, request)
	var item story
	_ = json.Unmarshal(response.Body.Bytes(), &item)
	return response.Code, item, response.Body.String()
}

func TestStoryKeepsAppendOnlyDiscoveryAndSurvivesRestart(t *testing.T) {
	h := newStoryHarness(t)
	shop := strings.Repeat("a", 32)
	code, created, text := h.call("alice", http.MethodPost, "/api/v1/products/"+shop+"/stories", `{"title":"Client kickoff"}`)
	if code != http.StatusCreated {
		t.Fatalf("create story = %d %s", code, text)
	}
	entries := "/api/v1/stories/" + created.ID + "/entries"
	original := "We need a branded shop with ten payment methods."
	if code, _, text = h.call("alice", http.MethodPost, entries, `{"kind":"conversation","text":"`+original+`"}`); code != http.StatusCreated {
		t.Fatalf("append conversation = %d %s", code, text)
	}
	_, withQuestion, _ := h.call("alice", http.MethodPost, entries, `{"kind":"question","text":"Which ten methods?"}`)
	question := withQuestion.Entries[1].ID
	if code, _, _ = h.call("alice", http.MethodPost, entries, `{"kind":"answer","text":"Unknown","replies_to":"`+created.ID+`"}`); code != http.StatusBadRequest {
		t.Fatalf("answer to a non-question = %d, want 400", code)
	}
	code, answered, _ := h.call("alice", http.MethodPost, entries, `{"kind":"answer","text":"Cards, PayPal, ...","replies_to":"`+question+`"}`)
	if code != http.StatusCreated || len(answered.Entries) != 3 || answered.Entries[2].Author != "alice" {
		t.Fatalf("answer = %d %#v", code, answered)
	}
	if code, _, _ = h.call("alice", http.MethodPost, entries, `{"kind":"rewrite","text":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("unknown kind = %d, want 400", code)
	}

	reopened, err := openStoryStore(h.store.path, h.store.products)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	saved := reopened.items[created.ID]
	if len(saved.Entries) != 3 || saved.Entries[0].Text != original || saved.Entries[2].RepliesTo != question {
		t.Fatalf("restored story = %#v", saved)
	}
}

func TestStoryIsHiddenOutsideItsProduct(t *testing.T) {
	h := newStoryHarness(t)
	shop := strings.Repeat("a", 32)
	_, created, _ := h.call("alice", http.MethodPost, "/api/v1/products/"+shop+"/stories", `{"title":"Private"}`)
	for _, attempt := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/products/" + shop + "/stories", ""},
		{http.MethodPost, "/api/v1/products/" + shop + "/stories", `{"title":"Intrusion"}`},
		{http.MethodGet, "/api/v1/stories/" + created.ID, ""},
		{http.MethodPost, "/api/v1/stories/" + created.ID + "/entries", `{"kind":"note","text":"x"}`},
	} {
		if code, _, _ := h.call("bob", attempt.method, attempt.path, attempt.body); code != http.StatusNotFound {
			t.Fatalf("bob %s %s = %d, want 404", attempt.method, attempt.path, code)
		}
	}
	if code, item, _ := h.call("alice", http.MethodGet, "/api/v1/stories/"+created.ID, ""); code != http.StatusOK || len(item.Entries) != 0 {
		t.Fatalf("owner read after denied append = %d %#v", code, item)
	}
}
