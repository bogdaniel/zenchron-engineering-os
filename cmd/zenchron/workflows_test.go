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

func TestWorkflowCanBeReadAndSaved(t *testing.T) {
	server := newMux()
	response := httptest.NewRecorder()
	server.ServeHTTP(response, jsonRequest(http.MethodGet, "/api/v1/workflows", nil))
	var workflows []workflow
	if err := json.NewDecoder(response.Body).Decode(&workflows); err != nil {
		t.Fatalf("decode workflows: %v", err)
	}
	if response.Code != http.StatusOK || len(workflows) != 1 || len(workflows[0].Nodes) < 2 {
		t.Fatalf("workflow list = %#v (HTTP %d)", workflows, response.Code)
	}
	item := workflows[0]
	coverageBranch := false
	for _, edge := range item.Edges {
		coverageBranch = coverageBranch || edge.Source == "router" && edge.Target == "coverage"
	}
	coverageNode := false
	for _, node := range item.Nodes {
		coverageNode = coverageNode || node.ID == "coverage" && node.Type == "coverage-analyzer"
	}
	if !coverageNode || !coverageBranch {
		t.Fatalf("starter workflow missing coverage branch: nodes=%#v edges=%#v", item.Nodes, item.Edges)
	}
	item.Description = "Updated in the dashboard"
	body, err := json.Marshal(struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Status      string         `json:"status"`
		Nodes       []workflowNode `json:"nodes"`
		Edges       []workflowEdge `json:"edges"`
	}{item.Name, item.Description, item.Status, item.Nodes, item.Edges})
	if err != nil {
		t.Fatalf("encode workflow: %v", err)
	}
	response = httptest.NewRecorder()
	path := "/api/v1/workflows/" + item.ID
	server.ServeHTTP(response, jsonRequest(http.MethodPut, path, strings.NewReader(string(body))))
	var updated workflow
	if err := json.NewDecoder(response.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated workflow: %v", err)
	}
	if response.Code != http.StatusOK || updated.Version != item.Version+1 || updated.Description != item.Description {
		t.Fatalf("updated workflow = %#v (HTTP %d)", updated, response.Code)
	}
}

func TestWorkflowCreatorCanSaveButOtherUserCannotAndRevisionSurvivesReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	store, err := openWorkflowStore(path)
	if err != nil {
		t.Fatal(err)
	}
	alice := requestAccess{enforced: true, user: "alice", policy: &accessFile{Users: map[string][]string{"alice": {}}}}
	create := withRequestAccess(jsonRequest(http.MethodPost, "/api/v1/workflows",
		strings.NewReader(`{"name":"Alice workflow","description":"First revision"}`)), alice)
	createdResponse := httptest.NewRecorder()
	store.create(createdResponse, create)
	var created workflow
	if err := json.NewDecoder(createdResponse.Body).Decode(&created); err != nil || createdResponse.Code != http.StatusCreated ||
		created.CreatedBy != "alice" {
		t.Fatalf("workflow create = %#v, decode error = %v, HTTP %d", created, err, createdResponse.Code)
	}
	created.Nodes[1].Data.AgentID = strings.Repeat("a", 32)
	created.Nodes[1].Data.PersonaID = strings.Repeat("b", 32)
	created.Nodes[1].Data.Acceptance = []string{"Acceptance survives reload"}
	body, err := json.Marshal(struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Status      string         `json:"status"`
		Nodes       []workflowNode `json:"nodes"`
		Edges       []workflowEdge `json:"edges"`
	}{"Alice workflow", "Saved by creator", "active", created.Nodes, created.Edges})
	if err != nil {
		t.Fatal(err)
	}
	pathValue := "/api/v1/workflows/" + created.ID
	request := jsonRequest(http.MethodPut, pathValue, strings.NewReader(string(body)))
	request.SetPathValue("id", created.ID)
	outsider := withRequestAccess(request, requestAccess{enforced: true, user: "bob", policy: &accessFile{Users: map[string][]string{"bob": {}}}})
	forbidden := httptest.NewRecorder()
	store.save(forbidden, outsider)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("non-creator save returned HTTP %d, want forbidden", forbidden.Code)
	}

	ownerRequest := jsonRequest(http.MethodPut, pathValue, strings.NewReader(string(body)))
	ownerRequest.SetPathValue("id", created.ID)
	ownerResponse := httptest.NewRecorder()
	store.save(ownerResponse, withRequestAccess(ownerRequest, alice))
	if ownerResponse.Code != http.StatusOK {
		t.Fatalf("creator save returned HTTP %d: %s", ownerResponse.Code, ownerResponse.Body)
	}
	reloaded, err := openWorkflowStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved := reloaded.items[created.ID]; saved.Version != 2 || saved.Name != "Alice workflow" ||
		saved.Description != "Saved by creator" || saved.Status != "active" || saved.CreatedBy != "alice" {
		t.Fatalf("reloaded workflow = %#v", saved)
	}
	if node := reloaded.items[created.ID].Nodes[1].Data; node.AgentID != strings.Repeat("a", 32) ||
		node.PersonaID != strings.Repeat("b", 32) || len(node.Acceptance) != 1 ||
		node.Acceptance[0] != "Acceptance survives reload" {
		t.Fatalf("reloaded workflow node data = %#v", node)
	}
	reloaded.path = filepath.Join(t.TempDir(), "missing", "workflows.json")
	failedBody, err := json.Marshal(struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Status      string         `json:"status"`
		Nodes       []workflowNode `json:"nodes"`
		Edges       []workflowEdge `json:"edges"`
	}{"Alice workflow", "Must roll back", "draft", created.Nodes, created.Edges})
	if err != nil {
		t.Fatal(err)
	}
	failedRequest := jsonRequest(http.MethodPut, pathValue, strings.NewReader(string(failedBody)))
	failedRequest.SetPathValue("id", created.ID)
	failedResponse := httptest.NewRecorder()
	reloaded.save(failedResponse, withRequestAccess(failedRequest, alice))
	if failedResponse.Code != http.StatusInternalServerError || reloaded.items[created.ID].Version != 2 ||
		reloaded.items[created.ID].Description != "Saved by creator" || reloaded.items[created.ID].Status != "active" {
		t.Fatalf("failed save returned HTTP %d and left state %#v", failedResponse.Code, reloaded.items[created.ID])
	}
}

func TestWorkflowCreateRollsBackWhenPersistenceFails(t *testing.T) {
	store := &workflowStore{items: map[string]workflow{}, path: filepath.Join(t.TempDir(), "missing", "workflows.json")}
	request := jsonRequest(http.MethodPost, "/api/v1/workflows", strings.NewReader(
		`{"name":"Cannot persist","description":"Failure path"}`))
	response := httptest.NewRecorder()
	store.create(response, request)
	if response.Code != http.StatusInternalServerError || len(store.items) != 0 {
		t.Fatalf("failed workflow create returned HTTP %d with %d persisted items", response.Code, len(store.items))
	}
	if _, err := os.Stat(filepath.Dir(store.path)); !os.IsNotExist(err) {
		t.Fatalf("failure unexpectedly created state directory: %v", err)
	}
}

func TestWorkflowCreateStartsWithValidGraph(t *testing.T) {
	server := newMux()
	request := jsonRequest(http.MethodPost, "/api/v1/workflows", strings.NewReader(
		`{"name":"Build and test","description":"Validate changes"}`,
	))
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	var created workflow
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil {
		t.Fatalf("decode created workflow: %v", err)
	}
	if response.Code != http.StatusCreated || created.ID == "" || !validateWorkflowGraph(created.Nodes, created.Edges) {
		t.Fatalf("created workflow = %#v (HTTP %d)", created, response.Code)
	}
}

func TestWorkflowRejectsBrokenGraphAndUnknownFields(t *testing.T) {
	server := newMux()
	for _, body := range []string{
		`{
      "name":"Broken","description":"","status":"draft",
      "nodes":[{"id":"trigger","type":"trigger","position":{"x":0,"y":0},"data":{"label":"Trigger","description":""}}],
      "edges":[{"id":"edge","source":"trigger","target":"missing","label":""}]
    }`,
		`{"name":"Broken","description":"","status":"draft","nodes":[],"edges":[],"extra":true}`,
	} {
		request := jsonRequest(http.MethodPut, "/api/v1/workflows/pr-review-release", strings.NewReader(body))
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Errorf("workflow save returned HTTP %d for %s, want %d", response.Code, body, http.StatusBadRequest)
		}
	}
}
