package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func (h storyHarness) list(user, path string) (int, []story) {
	h.t.Helper()
	request := withRequestAccess(jsonRequest(http.MethodGet, path, nil),
		requestAccess{enforced: true, user: user, policy: &accessFile{}})
	response := httptest.NewRecorder()
	h.mux.ServeHTTP(response, request)
	var items []story
	_ = json.Unmarshal(response.Body.Bytes(), &items)
	return response.Code, items
}

func TestStorySearchMatchesTitleOrEntryTextWithinVisibleProduct(t *testing.T) {
	h := newStoryHarness(t)
	shop, other := strings.Repeat("a", 32), strings.Repeat("b", 32)
	_, kickoff, _ := h.call("alice", http.MethodPost, "/api/v1/products/"+shop+"/stories", `{"title":"Client Kickoff"}`)
	_, payments, _ := h.call("alice", http.MethodPost, "/api/v1/products/"+shop+"/stories", `{"title":"Payments"}`)
	h.call("alice", http.MethodPost, "/api/v1/stories/"+payments.ID+"/entries", `{"kind":"note","text":"Courier cost calculation"}`)
	h.call("bob", http.MethodPost, "/api/v1/products/"+other+"/stories", `{"title":"Kickoff elsewhere"}`)
	base := "/api/v1/products/" + shop + "/stories?q="
	for query, want := range map[string]string{"%20kickoff%20": kickoff.ID, "COURIER": payments.ID} {
		if code, items := h.list("alice", base+query); code != http.StatusOK || len(items) != 1 || items[0].ID != want {
			t.Fatalf("search %q = %d %#v, want only %s", query, code, items, want)
		}
	}
	if code, items := h.list("alice", base+"refund"); code != http.StatusOK || len(items) != 0 {
		t.Fatalf("search without a match = %d %#v", code, items)
	}
	if code, _ := h.list("alice", base+strings.Repeat("x", maxStorySearch+1)); code != http.StatusBadRequest {
		t.Fatalf("overlong search = %d, want 400", code)
	}
	if code, _ := h.list("alice", "/api/v1/products/"+other+"/stories?q=kickoff"); code != http.StatusNotFound {
		t.Fatalf("search of another person's product = %d, want 404", code)
	}
}

func TestStoryRenameNeedsCurrentRevisionAndKeepsEntries(t *testing.T) {
	h := newStoryHarness(t)
	_, created, _ := h.call("alice", http.MethodPost, "/api/v1/products/"+strings.Repeat("a", 32)+"/stories", `{"title":"Kickoff"}`)
	_, withEntry, _ := h.call("alice", http.MethodPost, "/api/v1/stories/"+created.ID+"/entries", `{"kind":"note","text":"Original words"}`)
	path := "/api/v1/stories/" + created.ID
	if created.Revision != 1 {
		t.Fatalf("new story revision = %d, want 1", created.Revision)
	}
	if code, _, _ := h.call("alice", http.MethodPatch, path, `{"title":"  ","expected_revision":1}`); code != http.StatusBadRequest {
		t.Fatalf("blank title = %d, want 400", code)
	}
	code, renamed, text := h.call("alice", http.MethodPatch, path, `{"title":" Client kickoff ","expected_revision":1}`)
	if code != http.StatusOK || renamed.Title != "Client kickoff" || renamed.Revision != 2 {
		t.Fatalf("rename = %d %s", code, text)
	}
	if !reflect.DeepEqual(renamed.Entries, withEntry.Entries) {
		t.Fatalf("rename changed entries: %#v", renamed.Entries)
	}
	if code, _, _ := h.call("alice", http.MethodPatch, path, `{"title":"Stale","expected_revision":1}`); code != http.StatusConflict {
		t.Fatalf("stale rename = %d, want 409", code)
	}
	if code, _, _ := h.call("bob", http.MethodPatch, path, `{"title":"Theirs","expected_revision":2}`); code != http.StatusNotFound {
		t.Fatalf("rename by someone who cannot see the product = %d, want 404", code)
	}
	reopened, err := openStoryStore(h.store.path, h.store.products)
	if err != nil || reopened.items[created.ID].Title != "Client kickoff" || reopened.items[created.ID].Revision != 2 {
		t.Fatalf("reopened = %v %#v", err, reopened.items[created.ID])
	}
}
