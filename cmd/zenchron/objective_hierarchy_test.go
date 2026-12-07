package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func send(t *testing.T, server http.Handler, method, target, body string) (int, objective, string) {
	t.Helper()
	response := httptest.NewRecorder()
	server.ServeHTTP(response, jsonRequest(method, target, strings.NewReader(body)))
	text := response.Body.String()
	var item objective
	_ = json.Unmarshal([]byte(text), &item)
	return response.Code, item, text
}

func TestObjectiveHierarchyPlacesTasksAndSubtasks(t *testing.T) {
	server := newMux()
	_, epic, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Checkout"}`)
	if epic.Kind != kindObjective || epic.Revision != 1 {
		t.Fatalf("default objective = %#v", epic)
	}
	code, task, text := send(t, server, http.MethodPost, "/api/v1/objectives",
		`{"title":"Payments","kind":"task","parent_id":"`+epic.ID+`"}`)
	if code != http.StatusCreated || task.ParentID != epic.ID {
		t.Fatalf("task create = %d %s", code, text)
	}
	if code, _, _ = send(t, server, http.MethodPost, "/api/v1/objectives",
		`{"title":"Card","kind":"subtask","parent_id":"`+task.ID+`"}`); code != http.StatusCreated {
		t.Fatalf("subtask create = %d", code)
	}
	if code, _, _ = send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Orphan","kind":"subtask"}`); code != http.StatusBadRequest {
		t.Fatalf("parentless subtask = %d, want 400", code)
	}
	if code, _, _ = send(t, server, http.MethodPost, "/api/v1/objectives",
		`{"title":"Bad","kind":"objective","parent_id":"`+task.ID+`"}`); code != http.StatusBadRequest {
		t.Fatalf("objective under task = %d, want 400", code)
	}
	if code, _, _ = send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Standalone","kind":"task"}`); code != http.StatusCreated {
		t.Fatalf("standalone task = %d", code)
	}
}

// #624: a parent is never reported completed while a descendant is open, whether a child is reopened, an open child
// is moved under it, or an open Subtask is added beneath a completed child.
func TestCompletedParentReopensWhenADescendantIsOpen(t *testing.T) {
	server := newMux()
	status := func(id string) string {
		t.Helper()
		response := httptest.NewRecorder()
		server.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/objectives", nil))
		var items []objective
		if err := json.Unmarshal(response.Body.Bytes(), &items); err != nil {
			t.Fatalf("list objectives: %v", err)
		}
		for _, item := range items {
			if item.ID == id {
				return item.Status
			}
		}
		t.Fatalf("objective %s is not listed", id)
		return ""
	}
	_, parent, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Parent"}`)
	_, child, _ := send(t, server, http.MethodPost, "/api/v1/objectives",
		`{"title":"Child","kind":"task","parent_id":"`+parent.ID+`"}`)
	complete := func(id string) {
		t.Helper()
		if code, _, text := send(t, server, http.MethodPatch, "/api/v1/objectives/"+id, `{"status":"completed"}`); code != http.StatusOK {
			t.Fatalf("complete %s = %d %s", id, code, text)
		}
	}
	complete(child.ID)
	complete(parent.ID)
	if code, _, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"status":"in_progress"}`); code != http.StatusOK {
		t.Fatalf("reopen child = %d", code)
	}
	if got := status(parent.ID); got == "completed" {
		t.Fatal("parent stays completed after its child was reopened")
	}

	complete(child.ID)
	complete(parent.ID)
	_, moved, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Elsewhere","kind":"task"}`)
	if code, _, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+moved.ID, `{"parent_id":"`+parent.ID+`"}`); code != http.StatusOK {
		t.Fatalf("move open task = %d", code)
	}
	if got := status(parent.ID); got == "completed" {
		t.Fatal("parent stays completed after an open child was moved under it")
	}

	complete(moved.ID)
	complete(parent.ID)
	if code, _, _ := send(t, server, http.MethodPost, "/api/v1/objectives",
		`{"title":"Late","kind":"subtask","parent_id":"`+child.ID+`"}`); code != http.StatusCreated {
		t.Fatalf("subtask create = %d", code)
	}
	if child, parent := status(child.ID), status(parent.ID); child == "completed" || parent == "completed" {
		t.Fatalf("after an open subtask was added: child %s, parent %s", child, parent)
	}
}

func TestObjectiveHierarchyRejectsCyclesCrossProductAndStaleWrites(t *testing.T) {
	server := newMux()
	_, parent, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Parent"}`)
	_, child, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Child","parent_id":"`+parent.ID+`"}`)
	if code, _, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+parent.ID,
		`{"parent_id":"`+child.ID+`"}`); code != http.StatusBadRequest {
		t.Fatalf("cycle = %d, want 400", code)
	}
	if code, _, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+parent.ID,
		`{"parent_id":"`+parent.ID+`"}`); code != http.StatusBadRequest {
		t.Fatalf("self parent = %d, want 400", code)
	}
	_, product, _ := send(t, server, http.MethodPost, "/api/v1/products", `{"name":"Shop","repository_ids":[]}`)
	if code, _, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+parent.ID,
		`{"product_id":"`+product.ID+`"}`); code != http.StatusBadRequest {
		t.Fatalf("product change splitting a child = %d, want 400", code)
	}
	code, edited, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+child.ID, `{"title":"Child v2","expected_revision":1}`)
	if code != http.StatusOK || edited.Revision != 2 {
		t.Fatalf("fresh edit = %d %#v", code, edited)
	}
	if code, _, _ = send(t, server, http.MethodPatch, "/api/v1/objectives/"+child.ID,
		`{"title":"Stale","expected_revision":1}`); code != http.StatusConflict {
		t.Fatalf("stale edit = %d, want 409", code)
	}
}

func TestObjectiveDependenciesRejectCyclesAndCrossProduct(t *testing.T) {
	server := newMux()
	_, first, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Catalog","kind":"task"}`)
	code, second, text := send(t, server, http.MethodPost, "/api/v1/objectives",
		`{"title":"Checkout","kind":"task","depends_on":["`+first.ID+`"]}`)
	if code != http.StatusCreated || len(second.DependsOn) != 1 {
		t.Fatalf("dependent create = %d %s", code, text)
	}
	if code, _, _ = send(t, server, http.MethodPatch, "/api/v1/objectives/"+first.ID,
		`{"depends_on":["`+second.ID+`"]}`); code != http.StatusBadRequest {
		t.Fatalf("dependency cycle = %d, want 400", code)
	}
	if code, _, _ = send(t, server, http.MethodPatch, "/api/v1/objectives/"+first.ID,
		`{"depends_on":["`+first.ID+`"]}`); code != http.StatusBadRequest {
		t.Fatalf("self dependency = %d, want 400", code)
	}
	_, product, _ := send(t, server, http.MethodPost, "/api/v1/products", `{"name":"Shop","repository_ids":[]}`)
	if code, _, _ = send(t, server, http.MethodPatch, "/api/v1/objectives/"+first.ID,
		`{"product_id":"`+product.ID+`"}`); code != http.StatusBadRequest {
		t.Fatalf("product move splitting a dependent = %d, want 400", code)
	}
	if code, cleared, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+second.ID,
		`{"depends_on":[]}`); code != http.StatusOK || len(cleared.DependsOn) != 0 {
		t.Fatalf("clear dependencies = %d %#v", code, cleared)
	}
}

func TestMixedHierarchyAndDependencyCyclesAreRejected(t *testing.T) {
	server := newMux()
	_, epic, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Checkout"}`)
	_, task, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Payments","kind":"task","parent_id":"`+epic.ID+`"}`)
	if code, _, text := send(t, server, http.MethodPatch, "/api/v1/objectives/"+task.ID,
		`{"depends_on":["`+epic.ID+`"]}`); code != http.StatusBadRequest {
		t.Fatalf("child depending on its parent = %d %s, want 400", code, text)
	}
	_, other, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Reports"}`)
	send(t, server, http.MethodPatch, "/api/v1/objectives/"+other.ID, `{"depends_on":["`+epic.ID+`"]}`)
	if code, _, text := send(t, server, http.MethodPatch, "/api/v1/objectives/"+task.ID,
		`{"depends_on":["`+other.ID+`"]}`); code != http.StatusBadRequest {
		t.Fatalf("child waiting on an item that waits on its parent = %d %s, want 400", code, text)
	}
	if code, _, _ := send(t, server, http.MethodPost, "/api/v1/objectives",
		`{"title":"Late","kind":"task","parent_id":"`+epic.ID+`","depends_on":["`+epic.ID+`"]}`); code != http.StatusBadRequest {
		t.Fatalf("created child depending on its parent = %d, want 400", code)
	}
}

func TestMalformedPersistedHierarchyIsRefusedAtStartup(t *testing.T) {
	record := func(id, kind, parent string) string {
		return `"` + id + `":{"id":"` + id + `","title":"t","status":"in_progress","created_at":"2026-01-01T00:00:00Z",` +
			`"updated_at":"2026-01-01T00:00:00Z","kind":"` + kind + `","parent_id":"` + parent + `","revision":1}`
	}
	a, b, c := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	deep := []string{}
	for index := 0; index <= maxHierarchyDepth; index++ {
		id := fmt.Sprintf("%032x", index+1)
		parent := ""
		if index > 0 {
			parent = fmt.Sprintf("%032x", index)
		}
		deep = append(deep, record(id, kindObjective, parent))
	}
	for name, items := range map[string]string{
		"two-item cycle":     record(a, kindObjective, b) + "," + record(b, kindObjective, a),
		"three-item cycle":   record(a, kindObjective, b) + "," + record(b, kindObjective, c) + "," + record(c, kindObjective, a),
		"parentless subtask": record(a, kindSubtask, ""),
		"too deep":           strings.Join(deep, ","),
	} {
		path := filepath.Join(t.TempDir(), "objectives.json")
		state := `{"version":` + strconv.Itoa(stateFileVersion) + `,"items":{` + items + `}}`
		if err := os.WriteFile(path, []byte(state), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openObjectiveStore(path, newProductStore()); err == nil {
			t.Fatalf("%s: malformed hierarchy loaded", name)
		}
	}
}

func TestLegacyObjectiveStateMigratesToV2(t *testing.T) {
	path := filepath.Join(t.TempDir(), "objectives.json")
	legacy := `{"version":` + strconv.Itoa(stateFileVersion) + `,"items":{"0123456789abcdef0123456789abcdef":{
		"id":"0123456789abcdef0123456789abcdef","title":"Legacy","status":"in_progress","progress":10,
		"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}}}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := openObjectiveStore(path, newProductStore())
	if err != nil {
		t.Fatalf("open legacy state: %v", err)
	}
	item, _ := store.get("0123456789abcdef0123456789abcdef")
	if item.Kind != kindObjective || item.Revision != 1 || item.ParentID != "" || item.Progress != 10 {
		t.Fatalf("migrated = %#v", item)
	}
}

// Creation and reparenting use the same depth rule as startup validation, so a hierarchy the API accepts always reloads.
func TestHierarchyDepthBoundaryMatchesStartupValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "objectives.json")
	store, err := openObjectiveStore(path, newProductStore())
	if err != nil {
		t.Fatal(err)
	}
	server := http.NewServeMux()
	server.HandleFunc("POST /api/v1/objectives", store.create)
	server.HandleFunc("PATCH /api/v1/objectives/{id}", store.update)
	parent := ""
	for level := 1; level <= maxHierarchyDepth; level++ {
		code, item, text := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Level","parent_id":"`+parent+`"}`)
		if code != http.StatusCreated {
			t.Fatalf("level %d = %d %s", level, code, text)
		}
		parent = item.ID
	}
	if code, _, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Too deep","parent_id":"`+parent+`"}`); code != http.StatusBadRequest {
		t.Fatalf("level %d = %d, want 400", maxHierarchyDepth+1, code)
	}
	// Reparenting a two-level subtree under the deepest item is refused for the same reason.
	_, root, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Subtree"}`)
	send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Leaf","parent_id":"`+root.ID+`"}`)
	if code, _, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+root.ID, `{"parent_id":"`+parent+`"}`); code != http.StatusBadRequest {
		t.Fatalf("deep reparent = %d, want 400", code)
	}
	if _, err := openObjectiveStore(path, newProductStore()); err != nil {
		t.Fatalf("a hierarchy the API accepted does not reload: %v", err)
	}
}

// #620, #624: related links inform without ordering: mutual links are allowed (no cycle check), but never the item
// itself, a missing item or another product's, and they keep an item from moving away from its related items.
func TestRelatedWorkItemsLinkWithoutOrdering(t *testing.T) {
	server := newMux()
	_, first, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Catalog","kind":"task"}`)
	code, second, text := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Search","kind":"task","related":["`+first.ID+`"]}`)
	if code != http.StatusCreated || len(second.Related) != 1 {
		t.Fatalf("related create = %d %s", code, text)
	}
	if code, linked, text := send(t, server, http.MethodPatch, "/api/v1/objectives/"+first.ID, `{"related":["`+second.ID+`"]}`); code != http.StatusOK ||
		len(linked.Related) != 1 || linked.ScopeRevision != 0 {
		t.Fatalf("mutual related link = %d %s (a link is not a scope change)", code, text)
	}
	for name, body := range map[string]string{
		"self":    `{"related":["` + first.ID + `"]}`,
		"missing": `{"related":["` + strings.Repeat("e", 32) + `"]}`,
		"twice":   `{"related":["` + second.ID + `","` + second.ID + `"]}`,
	} {
		if code, _, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+first.ID, body); code != http.StatusBadRequest {
			t.Fatalf("%s related link = %d, want 400", name, code)
		}
	}
	_, product, _ := send(t, server, http.MethodPost, "/api/v1/products", `{"name":"Shop","repository_ids":[]}`)
	if code, _, _ := send(t, server, http.MethodPatch, "/api/v1/objectives/"+first.ID, `{"product_id":"`+product.ID+`"}`); code != http.StatusBadRequest {
		t.Fatalf("moving an item away from a related one = %d, want 400", code)
	}
	// An item that names no link itself still cannot leave an item that links to it.
	_, third, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Reports","kind":"task"}`)
	send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Exports","kind":"task","related":["`+third.ID+`"]}`)
	if code, _, text := send(t, server, http.MethodPatch, "/api/v1/objectives/"+third.ID, `{"product_id":"`+product.ID+`"}`); code != http.StatusBadRequest ||
		!strings.Contains(text, "related") {
		t.Fatalf("moving an item another links to = %d %s, want 400 naming related items", code, text)
	}
}

// #624: blocked_by is derived on read from dependencies that are not completed, and a parent cannot be completed
// while a descendant is open.
func TestObjectiveBlockedByAndParentCompletion(t *testing.T) {
	server := newMux()
	_, parent, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Checkout"}`)
	_, first, _ := send(t, server, http.MethodPost, "/api/v1/objectives", `{"title":"Cart","kind":"task","parent_id":"`+parent.ID+`"}`)
	_, second, _ := send(t, server, http.MethodPost, "/api/v1/objectives",
		`{"title":"Pay","kind":"task","parent_id":"`+parent.ID+`","depends_on":["`+first.ID+`"]}`)
	blockedBy := func() map[string][]string {
		response := httptest.NewRecorder()
		server.ServeHTTP(response, jsonRequest(http.MethodGet, "/api/v1/objectives", nil))
		var items []struct {
			ID        string   `json:"id"`
			BlockedBy []string `json:"blocked_by"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &items); err != nil {
			t.Fatalf("list = %s", response.Body.String())
		}
		result := map[string][]string{}
		for _, item := range items {
			result[item.ID] = item.BlockedBy
		}
		return result
	}
	if got := blockedBy(); len(got[second.ID]) != 1 || got[second.ID][0] != first.ID || len(got[first.ID]) != 0 {
		t.Fatalf("blocked_by = %v, want Pay blocked by Cart only", got)
	}
	if code, _, text := send(t, server, http.MethodPatch, "/api/v1/objectives/"+parent.ID, `{"status":"completed"}`); code != http.StatusConflict ||
		!strings.Contains(text, "Cart") {
		t.Fatalf("completing a parent with open children = %d %s, want 409", code, text)
	}
	send(t, server, http.MethodPatch, "/api/v1/objectives/"+first.ID, `{"status":"completed"}`)
	if got := blockedBy(); len(got[second.ID]) != 0 {
		t.Fatalf("blocked_by after the dependency completed = %v", got[second.ID])
	}
	send(t, server, http.MethodPatch, "/api/v1/objectives/"+second.ID, `{"status":"completed"}`)
	if code, _, text := send(t, server, http.MethodPatch, "/api/v1/objectives/"+parent.ID, `{"status":"completed"}`); code != http.StatusOK {
		t.Fatalf("completing a parent with completed children = %d %s", code, text)
	}
}
