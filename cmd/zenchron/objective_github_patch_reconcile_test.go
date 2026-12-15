package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// #945: a successful GitHub PATCH followed by a failed local snapshot save must reconcile on retry, refresh, or
// restart without a second PATCH or false conflict, while keeping genuinely different intervening edits visible.
func TestResolveGitHubPatchPersistenceFailureReconcilesWithoutFalseConflict(t *testing.T) {
	setup := func(t *testing.T, onPatch func()) (issueSyncCall, *objectiveStore, *fakeIssues, string, string, string) {
		t.Helper()
		fake := &fakeIssues{}
		github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fake.ServeHTTP(w, r)
			if r.Method == http.MethodPatch && onPatch != nil {
				onPatch()
			}
		}))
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
		dir := t.TempDir()
		runs, err := openAgentRunStore(filepath.Join(dir, "runs.json"), registry, agents)
		if err != nil {
			t.Fatal(err)
		}
		objectivesPath := filepath.Join(dir, "objectives.json")
		objectives, err := openObjectiveStore(objectivesPath, products)
		if err != nil {
			t.Fatal(err)
		}
		server := newMuxWithStores(objectives, newWorkflowStore(), agents, products, registry, runs)
		call := func(method, path, body, remote string) (int, objective, string) {
			response := httptest.NewRecorder()
			request := jsonRequest(method, path, strings.NewReader(body))
			request.RemoteAddr = remote
			server.ServeHTTP(response, request)
			var item objective
			_ = json.Unmarshal(response.Body.Bytes(), &item)
			return response.Code, item, response.Body.String()
		}
		return call, objectives, fake, productID, objectivesPath, dir
	}

	// Subtest 1: retry resolve after post-PATCH persistence failure reconciles cleanly with zero extra PATCHes.
	t.Run("retry resolve reconciles", func(t *testing.T) {
		var objectives *objectiveStore
		var badPath string
		var failNext atomic.Bool
		call, store, fake, productID, goodPath, _ := setup(t, func() {
			if failNext.Swap(false) {
				objectives.mu.Lock()
				objectives.path = badPath
				objectives.mu.Unlock()
			}
		})
		objectives = store
		badPath = t.TempDir()

		_, item, _ := call(http.MethodPost, "/api/v1/objectives",
			`{"title":"Couriers","kind":"task","description":"Quote rates.","product_id":"`+productID+`"}`, localClient)
		base := "/api/v1/objectives/" + item.ID + "/github-issue"
		code, created, text := call(http.MethodPost, base, `{"project_id":"`+testProjectID+`","create":true}`, localClient)
		if code != http.StatusOK || created.Revision != 2 {
			t.Fatalf("create = %d %s (rev %d)", code, text, created.Revision)
		}
		// Edit task to revision 3 ("New rates.").
		patchBody, _ := json.Marshal(map[string]any{
			"title": "Couriers", "description": "New rates.", "status": "on_track", "progress": 0, "expected_revision": created.Revision,
		})
		code, edited, text := call(http.MethodPatch, "/api/v1/objectives/"+item.ID, string(patchBody), localClient)
		if code != http.StatusOK || edited.Revision != 3 {
			t.Fatalf("edit task = %d %s (rev %d)", code, text, edited.Revision)
		}
		editIssueOnGitHub(fake, created.GitHubIssue.Number, "Couriers", "first")
		code, conflicted, text := call(http.MethodPost, base+"/refresh", "", localClient)
		if code != http.StatusOK || conflicted.GitHubIssue.SyncState != issueTextConflict {
			t.Fatalf("refresh = %d %s", code, text)
		}

		// Trigger post-PATCH persistence failure.
		failNext.Store(true)
		resolveBody, _ := json.Marshal(map[string]any{
			"keep": "zenchron", "expected_revision": conflicted.Revision,
			"expected_github_title": conflicted.GitHubIssue.GitHubTitle,
			"expected_github_body":  conflicted.GitHubIssue.GitHubBody,
		})
		code, _, text = call(http.MethodPost, base+"/resolve", string(resolveBody), localClient)
		if code != http.StatusInternalServerError || fake.patches != 1 {
			t.Fatalf("failed-save resolve = %d %q, patches=%d; want 500 and 1 patch", code, text, fake.patches)
		}

		// Restore persistence and retry with the same resolve request.
		objectives.mu.Lock()
		objectives.path = goodPath
		objectives.mu.Unlock()
		code, reconciled, text := call(http.MethodPost, base+"/resolve", string(resolveBody), localClient)
		if code != http.StatusOK || fake.patches != 1 || reconciled.GitHubIssue.SyncState != issueTextInSync ||
			reconciled.GitHubIssue.PublishedRevision != 3 {
			t.Fatalf("retry after restore = %d %q, patches=%d, link=%+v; want 200 in_sync pubRev=3 patches=1",
				code, text, fake.patches, reconciled.GitHubIssue)
		}
	})

	// Subtest 2: restart + refresh reconciles cleanly; a genuinely different intervening edit stays a conflict.
	t.Run("restart refresh reconciles and intervening edit stays conflict", func(t *testing.T) {
		var objectives *objectiveStore
		var badPath string
		var failNext atomic.Bool
		call, store, fake, productID, goodPath, _ := setup(t, func() {
			if failNext.Swap(false) {
				objectives.mu.Lock()
				objectives.path = badPath
				objectives.mu.Unlock()
			}
		})
		objectives = store
		badPath = t.TempDir()

		_, item, _ := call(http.MethodPost, "/api/v1/objectives",
			`{"title":"Couriers","kind":"task","description":"Quote rates.","product_id":"`+productID+`"}`, localClient)
		base := "/api/v1/objectives/" + item.ID + "/github-issue"
		code, created, _ := call(http.MethodPost, base, `{"project_id":"`+testProjectID+`","create":true}`, localClient)
		if code != http.StatusOK {
			t.Fatalf("create = %d", code)
		}
		patchBody, _ := json.Marshal(map[string]any{
			"title": "Couriers", "description": "New rates.", "status": "on_track", "progress": 0, "expected_revision": created.Revision,
		})
		code, edited, _ := call(http.MethodPatch, "/api/v1/objectives/"+item.ID, string(patchBody), localClient)
		if code != http.StatusOK || edited.Revision != 3 {
			t.Fatalf("edit = %d rev=%d", code, edited.Revision)
		}
		editIssueOnGitHub(fake, created.GitHubIssue.Number, "Couriers", "first")
		call(http.MethodPost, base+"/refresh", "", localClient)

		failNext.Store(true)
		code, _, _ = call(http.MethodPost, base+"/resolve", `{"keep":"zenchron"}`, localClient)
		if code != http.StatusInternalServerError || fake.patches != 1 {
			t.Fatalf("failed-save resolve = %d, patches=%d", code, fake.patches)
		}

		// Reopen store from disk (simulating restart) and check intervening edit vs exact match.
		reopened, err := openObjectiveStore(goodPath, objectives.products)
		if err != nil {
			t.Fatalf("reopen store: %v", err)
		}
		reopened.runs = objectives.runs
		reloaded, exists := reopened.get(item.ID)
		if !exists || reloaded.GitHubIssue == nil || reloaded.GitHubIssue.PendingWriteHash == "" {
			t.Fatalf("reopened item missing pending_write_hash: %+v", reloaded.GitHubIssue)
		}

		// Case A: someone made a genuinely different edit on GitHub after our PATCH -> stays conflict for review.
		editIssueOnGitHub(fake, created.GitHubIssue.Number, "Couriers", "genuinely different edit")
		objectives.mu.Lock()
		objectives.path = goodPath
		objectives.mu.Unlock()
		code, afterDiff, _ := call(http.MethodPost, base+"/refresh", "", localClient)
		if code != http.StatusOK || afterDiff.GitHubIssue.SyncState != issueTextConflict ||
			afterDiff.GitHubIssue.GitHubBody != "genuinely different edit" {
			t.Fatalf("intervening edit after failed save = %d %+v, want conflict showing intervening edit", code, afterDiff.GitHubIssue)
		}

		// Case B: when GitHub holds the exact intended payload, refresh reconciles to in_sync at rev 3.
		editIssueOnGitHub(fake, created.GitHubIssue.Number, edited.Title, issueBody(edited))
		code, reconciled, _ := call(http.MethodPost, base+"/refresh", "", localClient)
		if code != http.StatusOK || reconciled.GitHubIssue.SyncState != issueTextInSync ||
			reconciled.GitHubIssue.PublishedRevision != 3 || fake.patches != 1 {
			t.Fatalf("refresh matching pending write = %d %+v patches=%d, want in_sync pubRev=3 patches=1",
				code, reconciled.GitHubIssue, fake.patches)
		}
	})
}
