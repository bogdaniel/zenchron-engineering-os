package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeContents serves GitHub's contents API for a set of path@commit files; removed ones answer 404.
type fakeContents struct {
	mu    sync.Mutex
	files map[string]bool
}

func (fake *fakeContents) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/repos/acme/shop/contents/") + "@" + r.URL.Query().Get("ref")
	if !fake.files[key] {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(`{"type":"file"}`))
}

func TestDesignReferencesArePinnedVerifiedAndNeverRepointed(t *testing.T) {
	commit := strings.Repeat("a", 40)
	fake := &fakeContents{files: map[string]bool{"docs/design/checkout.md@" + commit: true}}
	github := httptest.NewServer(fake)
	t.Cleanup(github.Close)
	registry := newWorkerRegistry()
	registry.github.apiURL, registry.github.token = github.URL, "control-plane-token"
	registry.projects["worker:"+testProjectID] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/shop",
		WorkerID: testWorkerID, LastSeen: time.Now().UTC()}
	products := newProductStore()
	productID := strings.Repeat("a", 32)
	products.items[productID] = product{ID: productID, Name: "Shop", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	agents := newAgentProfileStore()
	runs, err := openAgentRunStore(filepath.Join(t.TempDir(), "runs.json"), registry, agents)
	if err != nil {
		t.Fatal(err)
	}
	server := newMuxWithStores(newObjectiveStore(products), newWorkflowStore(), agents, products, registry, runs)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := jsonRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:1234"
		server.ServeHTTP(response, request)
		return response
	}
	base := "/api/v1/products/" + productID + "/design-references"
	add := func(path, ref string) int {
		return call(http.MethodPost, base, `{"project_id":"`+testProjectID+`","path":"`+path+`","commit":"`+ref+`","title":"Checkout flow"}`).Code
	}
	// Only a file that exists at the exact commit can be referenced; paths are clean and commits are full.
	for name, code := range map[string]int{
		"missing file":   add("docs/design/missing.md", commit),
		"other commit":   add("docs/design/checkout.md", strings.Repeat("b", 40)),
		"short commit":   add("docs/design/checkout.md", "aaaaaaa"),
		"path traversal": add("../secrets.md", commit),
		"absolute path":  add("/etc/passwd", commit),
	} {
		if code != http.StatusConflict && code != http.StatusBadRequest {
			t.Errorf("%s = %d, want refusal", name, code)
		}
	}
	created := call(http.MethodPost, base, `{"project_id":"`+testProjectID+`","path":"docs/design/checkout.md","commit":"`+commit+`","title":"Checkout flow"}`)
	var reference designReference
	if err := json.NewDecoder(created.Body).Decode(&reference); err != nil || created.Code != http.StatusCreated ||
		reference.Commit != commit || !reference.Available || reference.Repository != "github.com/acme/shop" {
		t.Fatalf("add reference = %d %#v", created.Code, reference)
	}
	// The file is removed at that commit (for example, history rewritten): the reference becomes unavailable and keeps
	// its path and commit instead of following any other file.
	fake.mu.Lock()
	delete(fake.files, "docs/design/checkout.md@"+commit)
	fake.mu.Unlock()
	checked := call(http.MethodPost, base+"/"+reference.ID+"/check", "")
	var after designReference
	if err := json.NewDecoder(checked.Body).Decode(&after); err != nil || checked.Code != http.StatusOK || after.Available ||
		after.Commit != commit || after.Path != "docs/design/checkout.md" || after.Problem == "" {
		t.Fatalf("check after removal = %d %#v", checked.Code, after)
	}
	// The product record never carries references; only the access-filtered endpoint does.
	if listed := call(http.MethodGet, "/api/v1/products", "").Body.String(); strings.Contains(listed, "design_references") {
		t.Fatalf("product list discloses design references: %s", listed)
	}
	// #558: a reference may be associated with a decision recorded in this product's stories, and only with one.
	products.mu.Lock()
	otherID := strings.Repeat("c", 32)
	products.items[otherID] = product{ID: otherID, Name: "Other", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	products.mu.Unlock()
	entry := func(productID, kind string) (string, string) {
		var created story
		_ = json.NewDecoder(call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Checkout"}`).Body).Decode(&created)
		var appended story
		_ = json.NewDecoder(call(http.MethodPost, "/api/v1/stories/"+created.ID+"/entries",
			`{"kind":"`+kind+`","text":"Use a one-page checkout."}`).Body).Decode(&appended)
		if len(appended.Entries) == 0 {
			t.Fatalf("could not record a %s entry", kind)
		}
		return created.ID, appended.Entries[len(appended.Entries)-1].ID
	}
	associate := func(storyID, entryID string) *httptest.ResponseRecorder {
		return call(http.MethodPost, base, `{"project_id":"`+testProjectID+`","path":"docs/design/flow.md","commit":"`+commit+
			`","title":"Flow","decision_story_id":"`+storyID+`","decision_entry_id":"`+entryID+`"}`)
	}
	fake.mu.Lock()
	fake.files["docs/design/flow.md@"+commit] = true
	fake.mu.Unlock()
	decisionStory, decisionEntry := entry(productID, "decision")
	var associated designReference
	response := associate(decisionStory, decisionEntry)
	if err := json.NewDecoder(response.Body).Decode(&associated); err != nil || response.Code != http.StatusCreated ||
		associated.DecisionStoryID != decisionStory || associated.DecisionEntryID != decisionEntry {
		t.Fatalf("associate with a recorded decision = %d %#v", response.Code, associated)
	}
	questionStory, questionEntry := entry(productID, "question")
	otherStory, otherEntry := entry(otherID, "decision")
	for name, code := range map[string]int{
		"a question, not a decision": associate(questionStory, questionEntry).Code,
		"another product's decision": associate(otherStory, otherEntry).Code,
		"only half an association":   associate(decisionStory, "").Code,
	} {
		if code != http.StatusConflict && code != http.StatusBadRequest {
			t.Errorf("%s = %d, want refusal", name, code)
		}
	}
	// Another product cannot read this product's references by guessing its id.
	if code := call(http.MethodGet, "/api/v1/products/"+strings.Repeat("b", 32)+"/design-references", "").Code; code != http.StatusNotFound {
		t.Fatalf("unknown product references = %d, want 404", code)
	}
}
