package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// operatorMerge merges pull request 23 through the endpoint as the signed-in operator, with a trusted approval on
// the candidate head and passing CI, and returns the response code.
func operatorMerge(t *testing.T, harness *graphHarness) int {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/repos/acme/platform"
		switch r.URL.Path {
		case base + "/pulls/23":
			_, _ = w.Write([]byte(`{"number":23,"state":"open","draft":false,"mergeable":true,"mergeable_state":"clean","head":{"sha":"` +
				commit(4) + `"},"base":{"ref":"main"}}`))
		case base + "/commits/" + commit(4) + "/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":[{"name":"go","status":"completed","conclusion":"success"}]}`))
		case base + "/commits/" + commit(4) + "/status":
			_, _ = w.Write([]byte(`{"state":"pending","statuses":[]}`))
		case base + "/pulls/23/reviews":
			_, _ = w.Write([]byte(`[{"id":1,"state":"APPROVED","commit_id":"` + commit(4) +
				`","author_association":"OWNER","submitted_at":"2026-12-06T10:00:00Z","user":{"login":"owner"}}]`))
		case base:
			_, _ = w.Write([]byte(`{"allow_squash_merge":true}`))
		case base + "/collaborators/" + localOperator + "/permission", base + "/collaborators/local%20operator/permission":
			_, _ = w.Write([]byte(`{"permission":"write"}`))
		case "/user":
			_, _ = w.Write([]byte(`{"login":"maya-operator"}`))
		case base + "/pulls/23/merge":
			_, _ = w.Write([]byte(`{"sha":"` + commit(7) + `","merged":true,"message":"merged"}`))
		default:
			t.Errorf("unexpected GitHub request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	registry := harness.store.registry
	registry.github.apiURL, registry.github.client, registry.github.token = provider.URL, provider.Client(), "token"
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/merge",
		strings.NewReader(`{"head_sha":"`+commit(4)+`"}`))
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", testProjectID)
	request.SetPathValue("number", "23")
	request = withRequestAccess(request, requestAccess{user: localOperator})
	response := httptest.NewRecorder()
	registry.mergeGitHubPullRequest(response, request)
	return response.Code
}

// #721: an operator's merge, without any delegation, is audited and delivers the objective.
func TestOperatorMergeDeliversTheObjective(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	if code := operatorMerge(t, harness); code != http.StatusOK {
		t.Fatalf("operator merge = %d", code)
	}
	audited, _ := harness.store.get(run.ID)
	if audited.MergeAudit == nil || audited.MergeAudit.By != localOperator || audited.MergeAudit.DelegatedBy != "" ||
		audited.MergeAudit.MergeCommit != commit(7) {
		t.Fatalf("operator merge audit = %#v", audited.MergeAudit)
	}
	item, _ := harness.store.graphs.objectives.get(harness.graph().ObjectiveID)
	if audited.MergeAudit.Role != legacyEngineeringBinding || audited.MergeAudit.ActorLogin != "maya-operator" ||
		audited.MergeAudit.Outcome != gitHubActionSucceeded || !strings.Contains(audited.MergeAudit.Authorization, "review 1 by owner") {
		t.Fatalf("operator merge identity = %#v", audited.MergeAudit)
	}
	if item.Status != "completed" || item.Delivery == nil || item.Delivery.MergedBy != localOperator || item.Acceptance != nil ||
		item.Delivery.MergedAs == nil || *item.Delivery.MergedAs != (gitHubActionActor{legacyEngineeringBinding, "maya-operator"}) {
		t.Fatalf("objective = %s, delivery %#v", item.Status, item.Delivery)
	}
}

// #624: a merge of an item with an open descendant is recorded as its delivery, but the item stays in progress.
func TestDeliveryKeepsAnItemWithAnOpenDescendantInProgress(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	objectives := harness.store.graphs.objectives
	id := harness.graph().ObjectiveID
	now := time.Now().UTC()
	objectives.mu.Lock()
	objectives.items["0000000000000000000000000000000c"] = objective{ID: "0000000000000000000000000000000c",
		Title: "Open child", Kind: kindTask, ParentID: id, Status: "in_progress", Revision: 1, CreatedAt: now, UpdatedAt: now}
	objectives.mu.Unlock()
	if err := harness.store.recordMerge(run.ID, mergeRecord{By: localOperator, MergeCommit: commit(8)}); err != nil {
		t.Fatal(err)
	}
	objectives.reconcileDeliveries()
	item, _ := objectives.get(id)
	if item.Delivery == nil || item.Status == "completed" {
		t.Fatalf("status %s, delivery %#v; want the merge recorded and the item in progress", item.Status, item.Delivery)
	}
}

// #721: a merge recorded before an interruption is delivered by the next reconciliation, and a scope change since
// the graph was planned means the merge delivered a different scope.
func TestReconciliationDeliversRecordedMergesOfTheCurrentScopeOnly(t *testing.T) {
	for _, scopeChanged := range []bool{false, true} {
		harness, run, _ := publishedCandidate(t, false)
		objectives := harness.store.graphs.objectives
		id := harness.graph().ObjectiveID
		if scopeChanged {
			objectives.mu.Lock()
			item := objectives.items[id]
			item.Revision++
			item.ScopeRevision = item.Revision
			objectives.items[id] = item
			objectives.mu.Unlock()
		}
		// The audit was stored, then the process stopped before reconciling.
		if err := harness.store.recordMerge(run.ID, mergeRecord{By: localOperator, MergeCommit: commit(8)}); err != nil {
			t.Fatal(err)
		}
		objectives.reconcileDeliveries()
		item, _ := objectives.get(id)
		if delivered := item.Delivery != nil && item.Status == "completed"; delivered == scopeChanged {
			t.Fatalf("scope changed %t: status %s, delivery %#v", scopeChanged, item.Status, item.Delivery)
		}
	}
}
