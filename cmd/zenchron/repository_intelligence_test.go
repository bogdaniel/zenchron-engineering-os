package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func decodeIntelligence(t *testing.T, harness *graphHarness, access requestAccess, productID string) repositoryIntelligence {
	t.Helper()
	response := harness.callAs(access, http.MethodGet, "/api/v1/products/"+productID+"/repository-intelligence", "")
	var body repositoryIntelligence
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil || response.Code != http.StatusOK {
		t.Fatalf("repository intelligence HTTP %d: %v", response.Code, err)
	}
	return body
}

func admittedModel(projectID, repository, commitSHA string, modules ...string) repositoryModel {
	result := &repositoryModelResult{}
	for _, path := range modules {
		result.Modules = append(result.Modules, struct {
			Path     string `json:"path"`
			Purpose  string `json:"purpose"`
			Language string `json:"language"`
		}{path, "Purpose of " + path, "Go"})
	}
	return repositoryModel{RunID: strings.Repeat("a", 32), AgentName: "Reviewer", ProjectID: projectID, Repository: repository,
		CreatedAt: time.Now().UTC(), Status: "admitted", Commit: commitSHA, Model: result,
		Provenance: "inferred by Reviewer from commit " + commitSHA + "; advisory, not verified by a person"}
}

// #279 A1-A4: one entry per accessible linked repository, with availability, freshness against the checkout's head
// (unknown when the checkout is offline), the model's commit and provenance, and references linked at that commit.
// A repository the caller may not access is counted, never named; an invisible product is 404.
func TestRepositoryIntelligenceProjectsLinkedRepositories(t *testing.T) {
	harness := newGraphHarness(t)
	products := harness.store.graphs.objectives.products
	offline, hidden, unmodelled := strings.Repeat("2", 32), strings.Repeat("3", 32), strings.Repeat("4", 32)
	registry := harness.store.graphs.objectives.runs.registry
	registry.projects["worker:offline"] = projectRecord{ID: offline, GitRemote: "github.com/acme/offline", Head: commit(6),
		LastSeen: time.Now().Add(-time.Hour)}
	modules := []string{"cmd/shop", "internal/pay"}
	for index := range 25 {
		modules = append(modules, "docs/adr/"+strings.Repeat("x", index+1)+".md")
	}
	admitted := admittedModel(testProjectID, "github.com/acme/platform", commit(7), modules...)
	admitted.Model.Dependencies = append(admitted.Model.Dependencies, struct {
		From string `json:"from"`
		To   string `json:"to"`
	}{"cmd/shop", "internal/pay"})
	admitted.Model.History = append(admitted.Model.History, struct {
		Module string `json:"module"`
		Ref    string `json:"ref"`
		Note   string `json:"note"`
	}{"internal/pay", "#42", "idempotency keys"})
	failed := repositoryModel{RunID: strings.Repeat("b", 32), ProjectID: testProjectID, Repository: "github.com/acme/platform",
		Status: "failed", Problems: []string{"The run did not finish: failed"}, CreatedAt: time.Now().UTC()}
	productID := strings.Repeat("f", 32)
	products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID, offline, hidden, unmodelled},
		AccessRepositories: map[string]string{testProjectID: "github.com/acme/platform", offline: "github.com/acme/offline",
			hidden: "github.com/acme/secret", unmodelled: "github.com/acme/later"},
		RepositoryModels: []repositoryModel{admitted, admittedModel(offline, "github.com/acme/offline", commit(5), "cmd/x"), failed,
			admittedModel(hidden, "github.com/acme/secret", commit(3), "cmd/secret")}}
	limited := requestAccess{enforced: true, user: "dev", repositories: []string{"github.com/acme/platform",
		"github.com/acme/offline", "github.com/acme/later"}}

	body := decodeIntelligence(t, harness, limited, productID)
	if body.HiddenRepositories != 1 || len(body.Repositories) != 3 {
		t.Fatalf("entries = %d, hidden = %d, want 3 and 1", len(body.Repositories), body.HiddenRepositories)
	}
	if raw, _ := json.Marshal(body); strings.Contains(string(raw), "secret") {
		t.Fatalf("a hidden repository is named: %s", raw)
	}
	platform, away, later := body.Repositories[0], body.Repositories[1], body.Repositories[2]
	if platform.Availability != "admitted" || platform.LatestStatus != "failed" || platform.Freshness != freshnessStale ||
		platform.ModelCommit != commit(7) || platform.CurrentCommit != commit(9) || !strings.Contains(platform.Provenance, commit(7)) ||
		len(platform.Modules) != 27 || len(platform.Dependencies) != 1 || len(platform.History) != 1 {
		t.Fatalf("platform entry = %#v", platform)
	}
	if len(platform.References) != maxArchitectureReferences || !platform.Truncated ||
		platform.References[0].URL != "https://github.com/acme/platform/blob/"+commit(7)+"/docs/adr/x.md" {
		t.Fatalf("architecture references = %#v, truncated %v", platform.References, platform.Truncated)
	}
	if away.Availability != "admitted" || away.Freshness != freshnessUnknown || away.CurrentCommit != "" || away.ModelCommit != commit(5) {
		t.Fatalf("offline checkout entry = %#v", away)
	}
	if later.Availability != "not_modelled" || later.Freshness != freshnessUnknown || later.Modules == nil {
		t.Fatalf("unmodelled entry = %#v", later)
	}

	// The checkout reaching the model's commit makes the model current.
	project := registry.projects[testWorkerID+":"+testProjectID]
	project.Head = commit(7)
	registry.projects[testWorkerID+":"+testProjectID] = project
	if entry := decodeIntelligence(t, harness, limited, productID).Repositories[0]; entry.Freshness != freshnessCurrent {
		t.Fatalf("freshness at the model's commit = %q", entry.Freshness)
	}

	// A product the caller may not see answers exactly like one that does not exist.
	outsider := requestAccess{enforced: true, user: "outsider", repositories: []string{"github.com/other/repo"}}
	for _, id := range []string{productID, strings.Repeat("9", 32)} {
		if code := harness.callAs(outsider, http.MethodGet, "/api/v1/products/"+id+"/repository-intelligence", "").Code; code != http.StatusNotFound {
			t.Fatalf("invisible product %s = %d, want 404", id, code)
		}
	}
}
