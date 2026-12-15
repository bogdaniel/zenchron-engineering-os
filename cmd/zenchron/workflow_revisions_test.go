package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type revisionHarness struct {
	t     *testing.T
	store *workflowStore
	id    string
}

func (h revisionHarness) saveLabel(label string, acceptance ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	item := h.store.items[h.id]
	item.Nodes = append([]workflowNode{}, item.Nodes...)
	item.Nodes[1].Data.Label = label
	item.Nodes[1].Data.Acceptance = acceptance
	body, err := json.Marshal(map[string]any{"name": item.Name, "description": item.Description, "status": item.Status,
		"nodes": item.Nodes, "edges": item.Edges})
	if err != nil {
		h.t.Fatal(err)
	}
	request := jsonRequest(http.MethodPut, "/api/v1/workflows/"+h.id, strings.NewReader(string(body)))
	request.SetPathValue("id", h.id)
	response := httptest.NewRecorder()
	h.store.save(response, request)
	return response
}

func (h revisionHarness) get(id, version string) *httptest.ResponseRecorder {
	h.t.Helper()
	target := "/api/v1/workflows/" + id + "/versions"
	request := jsonRequest(http.MethodGet, target, nil)
	request.SetPathValue("id", id)
	response := httptest.NewRecorder()
	if version == "" {
		h.store.versions(response, request)
		return response
	}
	request.SetPathValue("version", version)
	h.store.version(response, request)
	return response
}

type revisionList struct {
	Current int `json:"current"`
	Items   []struct {
		Version   int    `json:"version"`
		Name      string `json:"name"`
		NodeCount int    `json:"node_count"`
	} `json:"items"`
	Missing []struct {
		From int `json:"from"`
		To   int `json:"to"`
	} `json:"missing"`
}

func (h revisionHarness) list() revisionList {
	h.t.Helper()
	response := h.get(h.id, "")
	var list revisionList
	if err := json.NewDecoder(response.Body).Decode(&list); err != nil || response.Code != http.StatusOK {
		h.t.Fatalf("list versions: HTTP %d, %v", response.Code, err)
	}
	return list
}

func (h revisionHarness) revision(version string) workflow {
	h.t.Helper()
	response := h.get(h.id, version)
	var item workflow
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusOK {
		h.t.Fatalf("get version %s: HTTP %d, %v", version, response.Code, err)
	}
	return item
}

func newRevisionHarness(t *testing.T) revisionHarness {
	t.Helper()
	store, err := openWorkflowStore(filepath.Join(t.TempDir(), "workflows.json"))
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	store.create(response, jsonRequest(http.MethodPost, "/api/v1/workflows",
		strings.NewReader(`{"name":"Revisioned","description":"History"}`)))
	var created workflow
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create workflow: HTTP %d, %v", response.Code, err)
	}
	return revisionHarness{t: t, store: store, id: created.ID}
}

func TestWorkflowRevisionsKeepEverySavedVersion(t *testing.T) {
	h := newRevisionHarness(t)
	created := h.store.items[h.id]
	for _, label := range []string{"Second", "Third"} {
		if response := h.saveLabel(label, label+" acceptance"); response.Code != http.StatusOK {
			t.Fatalf("save %s: HTTP %d %s", label, response.Code, response.Body)
		}
	}
	list := h.list()
	if list.Current != 3 || len(list.Items) != 3 || list.Items[0].Version != 3 || list.Items[2].Version != 1 ||
		list.Items[0].NodeCount != len(created.Nodes) || len(list.Missing) != 0 {
		t.Fatalf("version list = %#v", list)
	}
	first, second := h.revision("1"), h.revision("2")
	if first.Nodes[1].Data.Label != created.Nodes[1].Data.Label || len(first.Nodes[1].Data.Acceptance) != 0 ||
		second.Nodes[1].Data.Label != "Second" || second.Nodes[1].Data.Acceptance[0] != "Second acceptance" ||
		h.revision("3").Nodes[1].Data.Label != "Third" {
		t.Fatalf("revisions = v1 %#v, v2 %#v", first.Nodes[1], second.Nodes[1])
	}
	for _, check := range []struct {
		id, version string
		status      int
	}{{h.id, "9", http.StatusNotFound}, {h.id, "0", http.StatusBadRequest}, {h.id, "x", http.StatusBadRequest},
		{"unknown", "", http.StatusNotFound}, {"unknown", "1", http.StatusNotFound}} {
		if response := h.get(check.id, check.version); response.Code != check.status {
			t.Errorf("GET %s versions/%s = HTTP %d, want %d", check.id, check.version, response.Code, check.status)
		}
	}
}

func TestWorkflowRevisionsSurviveRestartAndStayInvisibleToEarlierRelease(t *testing.T) {
	h := newRevisionHarness(t)
	for _, label := range []string{"Second", "Third"} {
		if response := h.saveLabel(label); response.Code != http.StatusOK {
			t.Fatalf("save %s: HTTP %d", label, response.Code)
		}
	}
	reopened, err := openWorkflowStore(h.store.path)
	if err != nil {
		t.Fatal(err)
	}
	h.store = reopened
	if list := h.list(); len(list.Items) != 3 || h.revision("2").Nodes[1].Data.Label != "Second" {
		t.Fatalf("history after restart = %#v", list)
	}
	// An earlier release decodes workflows.json strictly; its schema must not change (rollback safety).
	var earlier struct {
		Version int `json:"version"`
		Items   map[string]struct {
			ID, Name, Description, Status string
			Version                       int
			Nodes                         []workflowNode
			Edges                         []workflowEdge
			UpdatedAt                     string `json:"updated_at"`
			CreatedBy                     string `json:"created_by"`
			Scope                         string
		} `json:"items"`
	}
	if _, err := loadStateFile(h.store.path, &earlier); err != nil || earlier.Items[h.id].Version != 3 {
		t.Fatalf("earlier release cannot read workflows.json: %v %#v", err, earlier.Items[h.id])
	}
}

func TestWorkflowRevisionsRecordVersionsSavedBeforeHistoryExisted(t *testing.T) {
	h := newRevisionHarness(t)
	h.saveLabel("Legacy second")
	h.saveLabel("Legacy third")
	// A store written by an earlier release has no revision history at all.
	if err := os.RemoveAll(h.store.path + ".revisions"); err != nil {
		t.Fatal(err)
	}
	legacy := h.store.items[h.id]
	if list := h.list(); list.Current != 3 || len(list.Items) != 1 || len(list.Missing) != 1 ||
		list.Missing[0].From != 1 || list.Missing[0].To != 2 {
		t.Fatalf("legacy history = %#v", list)
	}
	if response := h.get(h.id, "2"); response.Code != http.StatusNotFound {
		t.Fatalf("unrecorded version returned HTTP %d", response.Code)
	}
	if response := h.saveLabel("Fourth"); response.Code != http.StatusOK {
		t.Fatalf("save after upgrade: HTTP %d", response.Code)
	}
	if kept := h.revision("3"); kept.Nodes[1].Data.Label != "Legacy third" || !kept.UpdatedAt.Equal(legacy.UpdatedAt) {
		t.Fatalf("legacy head v3 lost on first save after upgrade: %#v", kept.Nodes[1])
	}
}

func TestWorkflowRevisionHistoryFailsClosed(t *testing.T) {
	h := newRevisionHarness(t)
	h.saveLabel("Second")
	revisions := filepath.Join(h.store.path+".revisions", h.id+".json")
	write := func(content string) {
		if err := os.WriteFile(revisions, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	original, err := os.ReadFile(revisions)
	if err != nil {
		t.Fatal(err)
	}
	var state workflowRevisionState
	if err := json.Unmarshal(original, &state); err != nil || len(state.Revisions) != 1 {
		t.Fatalf("revision file = %s, %v", original, err)
	}
	descending, _ := json.Marshal(workflowRevisionState{Version: stateFileVersion,
		Revisions: []workflow{state.Revisions[0], state.Revisions[0]}})
	foreign := state.Revisions[0]
	foreign.ID = "pr-review-release"
	other, _ := json.Marshal(workflowRevisionState{Version: stateFileVersion, Revisions: []workflow{foreign}})
	diverged := h.store.items[h.id]
	diverged.Name = "Not what workflows.json holds"
	mismatch, _ := json.Marshal(workflowRevisionState{Version: stateFileVersion, Revisions: []workflow{state.Revisions[0], diverged}})
	for name, content := range map[string]string{"not json": "{", "repeated version": string(descending),
		"another workflow": string(other), "diverged current version": string(mismatch)} {
		write(content)
		if response := h.get(h.id, ""); response.Code != http.StatusInternalServerError {
			t.Errorf("%s: GET versions = HTTP %d", name, response.Code)
		}
		if response := h.saveLabel("Must not save"); response.Code != http.StatusInternalServerError ||
			h.store.items[h.id].Version != 2 {
			t.Errorf("%s: save = HTTP %d, version %d", name, response.Code, h.store.items[h.id].Version)
		}
	}
	// A recorded version above the current one means workflows.json went back behind its history: reads keep
	// serving every recorded version, and a save is refused instead of reusing a pinned version number.
	future := h.store.items[h.id]
	future.Version = 9
	future.Name = "Pinned ninth"
	ahead, _ := json.Marshal(workflowRevisionState{Version: stateFileVersion, Revisions: []workflow{state.Revisions[0], future}})
	write(string(ahead))
	if list := h.list(); list.Current != 2 || len(list.Items) != 3 || list.Items[0].Version != 9 ||
		list.Items[1].Version != 2 || h.revision("9").Name != "Pinned ninth" {
		t.Fatalf("history with a recorded future version = %#v", list)
	}
	if response := h.saveLabel("Must not save"); response.Code != http.StatusConflict || h.store.items[h.id].Version != 2 {
		t.Fatalf("save behind recorded history = HTTP %d, version %d", response.Code, h.store.items[h.id].Version)
	}
	if kept, err := os.ReadFile(revisions); err != nil || string(kept) != string(ahead) {
		t.Fatalf("refused save changed revision history: %v", err)
	}
	// History that cannot be written stops the save before workflows.json changes.
	if err := os.Remove(revisions); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(revisions, 0o700); err != nil {
		t.Fatal(err)
	}
	if response := h.saveLabel("Unrecorded"); response.Code != http.StatusInternalServerError {
		t.Fatalf("save with unwritable history = HTTP %d", response.Code)
	}
	reopened, err := openWorkflowStore(h.store.path)
	if err != nil || reopened.items[h.id].Version != 2 || reopened.items[h.id].Nodes[1].Data.Label != "Second" {
		t.Fatalf("failed save changed workflows.json: %v %#v", err, reopened.items[h.id])
	}
}

func TestWorkflowRevisionsRefuseSaveAfterMainFileRestoredFromBackup(t *testing.T) {
	h := newRevisionHarness(t)
	h.saveLabel("Second")
	backup, err := os.ReadFile(h.store.path)
	if err != nil {
		t.Fatal(err)
	}
	h.saveLabel("Third")
	h.saveLabel("Fourth")
	if err := os.WriteFile(h.store.path, backup, 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := openWorkflowStore(h.store.path)
	if err != nil {
		t.Fatal(err)
	}
	h.store = reopened
	if response := h.saveLabel("Different third"); response.Code != http.StatusConflict || h.store.items[h.id].Version != 2 {
		t.Fatalf("save after restore = HTTP %d, version %d", response.Code, h.store.items[h.id].Version)
	}
	if h.revision("3").Nodes[1].Data.Label != "Third" || h.revision("2").Nodes[1].Data.Label != "Second" ||
		h.revision("1").Version != 1 {
		t.Fatal("recorded versions changed or became unreadable after a restore")
	}
}

func TestWorkflowRevisionSurvivesMainWriteFailure(t *testing.T) {
	h := newRevisionHarness(t)
	created := h.store.items[h.id]
	saved, err := os.ReadFile(h.store.path)
	if err != nil {
		t.Fatal(err)
	}
	// A directory where workflows.json belongs makes the main write fail after history recorded v1.
	if err := os.Remove(h.store.path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(h.store.path, "blocker"), 0o700); err != nil {
		t.Fatal(err)
	}
	if response := h.saveLabel("Lost"); response.Code != http.StatusInternalServerError || h.store.items[h.id].Version != 1 {
		t.Fatalf("save with failing main write = HTTP %d, version %d", response.Code, h.store.items[h.id].Version)
	}
	if list := h.list(); len(list.Items) != 1 || list.Items[0].Version != 1 {
		t.Fatalf("history after failed main write = %#v", list)
	}
	if err := os.RemoveAll(h.store.path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.store.path, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if response := h.saveLabel("Second"); response.Code != http.StatusOK {
		t.Fatalf("save after recovery = HTTP %d", response.Code)
	}
	reopened, err := openWorkflowStore(h.store.path)
	if err != nil {
		t.Fatal(err)
	}
	h.store = reopened
	if list := h.list(); len(list.Items) != 2 || h.revision("1").Nodes[1].Data.Label != created.Nodes[1].Data.Label ||
		h.revision("2").Nodes[1].Data.Label != "Second" {
		t.Fatalf("history after recovery = %#v", list)
	}
}
