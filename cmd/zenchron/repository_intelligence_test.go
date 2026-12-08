package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func callRepositoryIntelligence(products *productStore, registry *workerRegistry, access requestAccess,
	productID string) *httptest.ResponseRecorder {
	runs := &agentRunStore{registry: registry, items: map[string]agentRun{}}
	if linked, exists := products.items[productID]; exists {
		for _, model := range linked.RepositoryModels {
			if model.Status == "running" {
				runs.items[model.RunID] = agentRun{ID: model.RunID, Status: "running", LeaseUntil: time.Now().Add(time.Minute)}
			}
		}
	}
	objectives := newObjectiveStore(products)
	mux := newMuxWithStores(objectives, newWorkflowStore(), newAgentProfileStore(), products, registry, runs)
	request := jsonRequest(http.MethodGet, "/api/v1/products/"+productID+"/repository-intelligence", strings.NewReader(""))
	request = withRequestAccess(request, access)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response
}

func TestRepositoryIntelligenceAccessFreshnessAndLatestStatus(t *testing.T) {
	products, registry := newProductStore(), newWorkerRegistry()
	registry.projects[testProjectID] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/platform", Head: testCommit,
		LastSeen: time.Now()}
	productID, hiddenProjectID := strings.Repeat("f", 32), strings.Repeat("e", 32)
	now := time.Now().UTC()
	model := repositoryModelResult{}
	if err := json.Unmarshal([]byte(`{"modules":[{"path":"cmd/server","purpose":"API","language":"Go"},`+
		`{"path":"docs/adr/0001-api.md","purpose":"API decision","language":"Markdown"}],`+`"dependencies":[],"history":[]}`), &model); err != nil {
		t.Fatal(err)
	}
	products.items[productID] = product{ID: productID, RepositoryIDs: []string{testProjectID, hiddenProjectID},
		AccessRepositories: map[string]string{testProjectID: "github.com/acme/platform", hiddenProjectID: "github.com/acme/secret"},
		RepositoryModels: []repositoryModel{
			{ProjectID: testProjectID, Repository: "github.com/acme/platform", Status: "admitted", RunID: "model-run",
				AgentName: "Reviewer", CreatedAt: now, Commit: testCommit, Provenance: "inferred by Reviewer from commit " + testCommit +
					"; advisory, not verified by a person", Model: &model},
			{ProjectID: testProjectID, Repository: "github.com/acme/platform", Status: "failed", RunID: "latest-run",
				Problems: []string{"The latest model run failed."}, CreatedAt: now.Add(time.Second)},
		}}
	products.items[strings.Repeat("d", 32)] = product{ID: strings.Repeat("d", 32),
		AccessRepositories: map[string]string{hiddenProjectID: "github.com/acme/secret"}}
	access := requestAccess{enforced: true, repositories: []string{"github.com/acme/platform"}}
	response := callRepositoryIntelligence(products, registry, access, productID)
	var result repositoryIntelligenceResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
		t.Fatalf("repository intelligence = HTTP %d: %s", response.Code, response.Body.String())
	}
	if result.ProductID != productID || result.GeneratedAt.IsZero() || result.HiddenRepositories != 1 || len(result.Repositories) != 1 {
		t.Fatalf("repository visibility = %#v", result)
	}
	entry := result.Repositories[0]
	if entry.Availability != "failed" || entry.LatestStatus != "failed" || entry.Freshness != "current" ||
		entry.CurrentCommit != testCommit || entry.ModelCommit != testCommit || entry.ModelRunID != "model-run" ||
		len(entry.Modules) != 2 || len(entry.ArchitectureReferences) != 1 ||
		entry.ArchitectureReferences[0].URL != "https://github.com/acme/platform/blob/"+testCommit+"/docs/adr/0001-api.md" {
		t.Fatalf("latest status/admitted model projection = %#v", entry)
	}
	if strings.Contains(response.Body.String(), "github.com/acme/secret") {
		t.Fatalf("hidden repository name leaked: %s", response.Body.String())
	}
	linked := products.items[productID]
	linked.RepositoryModels = append(linked.RepositoryModels,
		repositoryModel{ProjectID: testProjectID, Repository: "github.com/acme/platform", Status: "running", RunID: "active-run"})
	products.items[productID] = linked
	response = callRepositoryIntelligence(products, registry, access, productID)
	result = repositoryIntelligenceResponse{}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK {
		t.Fatalf("running repository intelligence = HTTP %d: %v", response.Code, err)
	}
	if result.Repositories[0].Availability != "running" || result.Repositories[0].LatestStatus != "running" ||
		result.Repositories[0].ModelRunID != "model-run" || len(result.Repositories[0].Modules) != 2 {
		t.Fatalf("running status/admitted model projection = %#v", result.Repositories[0])
	}

	registry.projects[testProjectID] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/platform",
		Head: testCommit, LastSeen: time.Now().Add(-2 * workerOnlineWindow)}
	response = callRepositoryIntelligence(products, registry, access, productID)
	result = repositoryIntelligenceResponse{}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK {
		t.Fatalf("offline repository intelligence = HTTP %d: %v", response.Code, err)
	}
	if result.Repositories[0].Freshness != "unknown" || result.Repositories[0].CurrentCommit != "" {
		t.Fatalf("offline checkout freshness = %#v", result.Repositories[0])
	}
	if denied := callRepositoryIntelligence(products, registry, access, strings.Repeat("d", 32)); denied.Code != http.StatusNotFound {
		t.Fatalf("invisible product status = %d, want 404", denied.Code)
	}
}

func TestRepositoryIntelligenceBoundsArchitectureReferences(t *testing.T) {
	products, registry := newProductStore(), newWorkerRegistry()
	productID := strings.Repeat("f", 32)
	model := &repositoryModelResult{}
	for index := 0; index < maxArchitectureReferences+1; index++ {
		model.Modules = append(model.Modules, struct {
			Path     string `json:"path"`
			Purpose  string `json:"purpose"`
			Language string `json:"language"`
		}{Path: "docs/adr/000" + string(rune('a'+index)) + ".md", Purpose: "Decision", Language: "Markdown"})
	}
	products.items[productID] = product{ID: productID, RepositoryIDs: []string{testProjectID},
		AccessRepositories: map[string]string{testProjectID: "github.com/acme/platform"},
		RepositoryModels: []repositoryModel{{ProjectID: testProjectID, Repository: "github.com/acme/platform", Status: "admitted",
			Commit: testCommit, Model: model}}}
	response := callRepositoryIntelligence(products, registry, requestAccess{}, productID)
	var result repositoryIntelligenceResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
		t.Fatalf("repository intelligence = HTTP %d: %s", response.Code, response.Body.String())
	}
	entry := result.Repositories[0]
	if len(entry.ArchitectureReferences) != maxArchitectureReferences || !entry.Truncated {
		t.Fatalf("architecture references = %d, truncated %t", len(entry.ArchitectureReferences), entry.Truncated)
	}
}

func TestRepositoryIntelligenceBoundsModelCollections(t *testing.T) {
	products, registry := newProductStore(), newWorkerRegistry()
	productID := strings.Repeat("f", 32)
	model := &repositoryModelResult{}
	for index := 0; index < maxIntelligenceModules+1; index++ {
		model.Modules = append(model.Modules, struct {
			Path     string `json:"path"`
			Purpose  string `json:"purpose"`
			Language string `json:"language"`
		}{Path: "module", Purpose: "purpose", Language: "Go"})
	}
	for index := 0; index < maxIntelligenceDependencies+1; index++ {
		model.Dependencies = append(model.Dependencies, struct {
			From string `json:"from"`
			To   string `json:"to"`
		}{From: "module", To: "module"})
	}
	for index := 0; index < maxIntelligenceHistory+1; index++ {
		model.History = append(model.History, struct {
			Module string `json:"module"`
			Ref    string `json:"ref"`
			Note   string `json:"note"`
		}{Module: "module", Ref: "#1", Note: "change"})
	}
	products.items[productID] = product{ID: productID, RepositoryIDs: []string{testProjectID},
		AccessRepositories: map[string]string{testProjectID: "github.com/acme/platform"},
		RepositoryModels: []repositoryModel{{ProjectID: testProjectID, Repository: "github.com/acme/platform", Status: "admitted",
			Commit: testCommit, Model: model}}}
	response := callRepositoryIntelligence(products, registry, requestAccess{}, productID)
	var result repositoryIntelligenceResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
		t.Fatalf("repository intelligence = HTTP %d: %s", response.Code, response.Body.String())
	}
	entry := result.Repositories[0]
	if len(entry.Modules) != maxIntelligenceModules || len(entry.Dependencies) != maxIntelligenceDependencies ||
		len(entry.History) != maxIntelligenceHistory || !entry.Truncated {
		t.Fatalf("model collections = modules %d, dependencies %d, history %d, truncated %t", len(entry.Modules),
			len(entry.Dependencies), len(entry.History), entry.Truncated)
	}
}

func TestRepositoryIntelligenceUnknownRepositoryUnlinkableSourcesAndProblemTruncation(t *testing.T) {
	products, registry := newProductStore(), newWorkerRegistry()
	productID, unknownProjectID := strings.Repeat("f", 32), strings.Repeat("e", 32)
	model := &repositoryModelResult{}
	model.Modules = append(model.Modules, struct {
		Path     string `json:"path"`
		Purpose  string `json:"purpose"`
		Language string `json:"language"`
	}{Path: "docs/adr/0001.md", Purpose: "Decision", Language: "Markdown"})
	problems := make([]string, maxIntelligenceProblems+1)
	for index := range problems {
		problems[index] = "problem"
	}
	const sshRepository = "git@github.com:acme/platform.git"
	products.items[productID] = product{ID: productID, RepositoryIDs: []string{testProjectID, unknownProjectID},
		AccessRepositories: map[string]string{testProjectID: sshRepository},
		RepositoryModels: []repositoryModel{{ProjectID: testProjectID, Repository: sshRepository, Status: "admitted",
			Commit: testCommit, Model: model, Problems: problems}}}
	access := requestAccess{enforced: true, repositories: []string{sshRepository}}
	response := callRepositoryIntelligence(products, registry, access, productID)
	var result repositoryIntelligenceResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
		t.Fatalf("repository intelligence = HTTP %d: %s", response.Code, response.Body.String())
	}
	if result.HiddenRepositories != 1 || len(result.Repositories) != 1 || strings.Contains(response.Body.String(), "\"url\"") ||
		strings.Contains(response.Body.String(), unknownProjectID) {
		t.Fatalf("restricted caller: unknown repository not hidden or SSH source linked = %s", response.Body.String())
	}
	modelled := result.Repositories[0]
	if len(modelled.ArchitectureReferences) != 1 || modelled.Truncated || !modelled.ProblemsTruncated ||
		len(modelled.Problems) != maxIntelligenceProblems {
		t.Fatalf("SSH repository projection = %#v", modelled)
	}
	response = callRepositoryIntelligence(products, registry, requestAccess{}, productID)
	result = repositoryIntelligenceResponse{}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
		result.HiddenRepositories != 0 || len(result.Repositories) != 2 {
		t.Fatalf("unrestricted repository intelligence = HTTP %d: %s", response.Code, response.Body.String())
	}
	unknown := result.Repositories[1]
	if unknown.ProjectID != unknownProjectID || unknown.Repository != "" || unknown.Availability != "not_modelled" || unknown.ModelCommit != "" ||
		unknown.Freshness != "unknown" {
		t.Fatalf("unknown repository projection = %#v", unknown)
	}
}
