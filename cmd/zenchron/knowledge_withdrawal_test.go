package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #824: withdrawn knowledge never takes effect in newly approved work; a security withdrawal also holds new runs of a
// graph already executing on it, while a correction lets that graph finish. History is never rewritten.
func TestKnowledgeWithdrawalGatesApprovalAndSecurityHoldsDispatch(t *testing.T) {
	harness := newGraphHarness(t)
	products := harness.store.graphs.objectives.products
	products.path = filepath.Join(t.TempDir(), "products.json")
	repository := "github.com/acme/platform"
	productID := strings.Repeat("a", 32)
	products.items[productID] = product{ID: productID, Name: "Alpha", RepositoryIDs: []string{testProjectID},
		CreatedBy: "engineer", AccessRepositories: map[string]string{testProjectID: repository},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := products.persistLocked(); err != nil {
		t.Fatal(err)
	}
	created := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Alpha work","product_id":"`+productID+`"}`)
	var item objective
	if err := json.NewDecoder(created.Body).Decode(&item); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create linked objective: HTTP %d, %v", created.Code, err)
	}
	harness.objectiveID = item.ID
	source := harness.start(harness.reviewedPlan())
	harness.handOff(harness.claimUnit("api"), commit(1), "The API implementation is ready.")
	harness.handOff(harness.claimUnit("ui"), commit(2), "The UI implementation is ready.")
	harness.verdict(harness.claimUnit("review-api"), commit(1), blockAPI)
	finding := messagesOf(harness.graph(), messageFinding)[0]
	harness.cancelGraph(source.ID)
	request := func(method, path, body, user string, admin bool) *httptest.ResponseRecorder {
		t.Helper()
		req := withRequestAccess(jsonRequest(method, path, strings.NewReader(body)), requestAccess{enforced: true,
			user: user, admin: admin, repositories: []string{repository}, policy: &accessFile{Admins: []string{"admin"}}})
		response := httptest.NewRecorder()
		harness.server.ServeHTTP(response, req)
		return response
	}
	record := func(content string) productKnowledge {
		t.Helper()
		response := request(http.MethodPost, "/api/v1/products/"+productID+"/knowledge",
			fmt.Sprintf(`{"content":%q,"graph_id":%q,"message_id":%q}`, content, source.ID, finding.ID), "engineer", false)
		var entry productKnowledge
		if err := json.NewDecoder(response.Body).Decode(&entry); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("record knowledge: HTTP %d, %v", response.Code, err)
		}
		return entry
	}
	withdraw := func(entry productKnowledge, body, user string, admin bool) *httptest.ResponseRecorder {
		return request(http.MethodPost, "/api/v1/products/"+productID+"/knowledge/"+entry.ID+"/withdraw", body, user, admin)
	}
	corrected, revised, revoked := record("Corrected note."), record("Revised note."), record("Revoked note.")

	// A proposal that froze knowledge withdrawn since cannot be approved; it stays in history as proposed.
	flow := saveCompilableWorkflow(t, harness, "Delegated flow")
	products.workflows = harness.store.graphs.workflows
	stale, response := harness.propose(`{"project_id":"` + testProjectID + `","workflow_id":"` + flow.ID + `"}`)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose: HTTP %d", response.StatusCode)
	}
	if response := withdraw(corrected, `{"reason":"Superseded."}`, "engineer", false); response.Code != http.StatusCreated ||
		!strings.Contains(response.Body.String(), `"kind":"correction"`) {
		t.Fatalf("correction withdrawal: HTTP %d %s", response.Code, response.Body.String())
	}
	if response := withdraw(revised, `{"reason":"x","kind":"other"}`, "engineer", false); response.Code != http.StatusBadRequest {
		t.Fatalf("unknown withdrawal kind: HTTP %d", response.Code)
	}
	approval := harness.call(http.MethodPost, harness.approvePath(stale.Revision), "")
	if approval.Code != http.StatusConflict || !strings.Contains(approval.Body.String(), corrected.ID) {
		t.Fatalf("approval of a plan with withdrawn knowledge: HTTP %d %s", approval.Code, approval.Body.String())
	}
	harness.store.graphs.mu.Lock()
	kept := harness.store.graphs.plans[item.ID][stale.Revision-1]
	harness.store.graphs.mu.Unlock()
	if kept.Status != planProposed || !strings.Contains(kept.ProductContext, "Corrected note.") {
		t.Fatalf("refused approval rewrote the proposal: %#v", kept)
	}
	// The delegated approval path goes through the same handler and refuses it too.
	delegation, _ := json.Marshal(planDelegation{WorkflowIDs: []string{flow.ID},
		AgentIDs: []string{harness.profile.ID, harness.second.ID, harness.reviewer.ID}, RepositoryIDs: []string{testProjectID},
		MaxParallel: 4, MaxPlansPerItem: 5, MaxRunsPerMonth: 50})
	if code := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delegation", string(delegation)).Code; code != http.StatusOK {
		t.Fatalf("delegate: HTTP %d", code)
	}
	// Without the refusal the first delegated pass queues the plan's source check; nothing may be queued.
	harness.store.graphs.approveDelegated(requestAccess{})
	harness.nothingToClaim()
	harness.store.graphs.mu.Lock()
	delegated := harness.store.graphs.plans[item.ID][stale.Revision-1]
	harness.store.graphs.mu.Unlock()
	if delegated.Status != planProposed || delegated.AutoApprovedBy != "" {
		t.Fatalf("delegated approval of a plan with withdrawn knowledge: %#v", delegated)
	}
	harness.call(http.MethodDelete, "/api/v1/products/"+productID+"/delegation", "")

	// A chain of three producers, so each withdrawal is followed by a dispatch decision.
	chain := harness.planBody(unitJSON("first", unitProduce, harness.profile.ID),
		unitJSON("second", unitProduce, harness.second.ID, "first"), unitJSON("third", unitProduce, harness.profile.ID, "second"),
		unitJSON("integrate", unitIntegrate, "", "third"), unitJSON("review-all", unitReview, harness.reviewer.ID, "integrate"))
	running := harness.start(chain)
	harness.store.graphs.mu.Lock()
	frozen := harness.store.graphs.plans[item.ID][running.PlanRevision-1].ProductContext
	harness.store.graphs.mu.Unlock()
	if strings.Contains(frozen, corrected.ID) || !strings.Contains(frozen, revised.ID) || !strings.Contains(frozen, revoked.ID) {
		t.Fatalf("new plan context: %q", frozen)
	}
	first := harness.claimUnit("first")
	if response := withdraw(revised, `{"reason":"Out of date."}`, "engineer", false); response.Code != http.StatusCreated {
		t.Fatalf("correction of running knowledge: HTTP %d", response.Code)
	}
	harness.handOff(first, commit(5), "first")
	// After a correction the graph goes on dispatching.
	if second := harness.unit("second"); second.State != unitQueued {
		t.Fatalf("correction stopped dispatch: %#v", second)
	}
	if response := withdraw(revoked, `{"reason":"Leaked a credential.","kind":"security"}`, "engineer", false); response.Code != http.StatusForbidden {
		t.Fatalf("security withdrawal by a non-administrator: HTTP %d", response.Code)
	}
	if response := withdraw(revoked, `{"reason":"Leaked a credential.","kind":"security"}`, "admin", true); response.Code != http.StatusCreated {
		t.Fatalf("security withdrawal: HTTP %d", response.Code)
	}
	// The run queued before the security withdrawal is not leased, and a change request cannot requeue held work.
	harness.nothingToClaim()
	changes := harness.call(http.MethodPost, "/api/v1/agent-runs/"+first.ID+"/request-changes", harness.currentReviewBody(first.ID, "Again."))
	if changes.Code != http.StatusConflict || !strings.Contains(changes.Body.String(), "security") {
		t.Fatalf("change request on a held graph: HTTP %d %s", changes.Code, changes.Body.String())
	}
	harness.nothingToClaim()
	if third := harness.unit("third"); third.State != unitWaiting || !strings.Contains(third.Reason, revoked.ID) ||
		!strings.Contains(third.Reason, "security") {
		t.Fatalf("held unit: %#v", third)
	}
	if first, second := harness.unit("first"), harness.unit("second"); first.State != unitCompleted || second.State != unitQueued {
		t.Fatalf("recorded work was rewritten: %#v %#v", first, second)
	}
	view := request(http.MethodGet, "/api/v1/products/"+productID+"/environment", "", "engineer", false).Body.String()
	if !strings.Contains(view, `"kind":"correction"`) || !strings.Contains(view, `"kind":"security"`) ||
		!strings.Contains(view, "Leaked a credential.") || !strings.Contains(view, "Revoked note.") {
		t.Fatalf("environment does not show both withdrawals: %s", view)
	}
}
