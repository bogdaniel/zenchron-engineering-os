package main

import (
	"cmp"
	"net/http"
	"strings"
	"time"
)

// maxArchitectureReferences bounds the architecture documents one repository entry lists.
const maxArchitectureReferences = 20

// architectureDocumentPrefixes are the repository-model module paths listed as architecture references.
var architectureDocumentPrefixes = []string{"docs/adr/", "docs/specs/", "docs/architecture/"}

// Repository freshness: whether the admitted model still describes the checkout's reported head.
const (
	freshnessCurrent = "current"
	freshnessStale   = "stale"
	freshnessUnknown = "unknown"
)

// repositoryIntelligence is the read projection of a product's repository models (#279): one entry per linked
// repository the caller may access, built from product.RepositoryModels alone. It stores nothing.
type repositoryIntelligence struct {
	ProductID          string                        `json:"product_id"`
	GeneratedAt        time.Time                     `json:"generated_at"`
	Repositories       []repositoryIntelligenceEntry `json:"repositories"`
	HiddenRepositories int                           `json:"hidden_repositories"`
}

type repositoryIntelligenceEntry struct {
	ProjectID     string                   `json:"project_id"`
	Repository    string                   `json:"repository"`
	Availability  string                   `json:"availability"`
	LatestStatus  string                   `json:"latest_status,omitempty"`
	Freshness     string                   `json:"freshness"`
	ModelCommit   string                   `json:"model_commit,omitempty"`
	CurrentCommit string                   `json:"current_commit,omitempty"`
	ModelRunID    string                   `json:"model_run_id,omitempty"`
	AgentName     string                   `json:"agent_name,omitempty"`
	CreatedAt     *time.Time               `json:"created_at,omitempty"`
	Provenance    string                   `json:"provenance,omitempty"`
	Problems      []string                 `json:"problems"`
	Modules       []intelligenceModule     `json:"modules"`
	Dependencies  []intelligenceDependency `json:"dependencies"`
	References    []architectureReference  `json:"architecture_references"`
	History       []intelligenceChange     `json:"history"`
	Truncated     bool                     `json:"truncated"`
}

type intelligenceModule struct {
	Path     string `json:"path"`
	Purpose  string `json:"purpose"`
	Language string `json:"language"`
}

type intelligenceDependency struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type architectureReference struct {
	Path    string `json:"path"`
	Purpose string `json:"purpose"`
	URL     string `json:"url"`
}

type intelligenceChange struct {
	Module string `json:"module"`
	Ref    string `json:"ref"`
	Note   string `json:"note"`
}

// repositoryIntelligence answers GET /api/v1/products/{id}/repository-intelligence. A product the caller may not see
// is 404; a repository the caller may not access is counted in hidden_repositories and never named.
func (store *objectiveStore) repositoryIntelligence(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	linked, exists := store.products.get(id)
	if !exists || !linked.visible(access) {
		http.NotFound(w, r)
		return
	}
	store.admitRepositoryModels(id)
	linked, _ = store.products.get(id)
	response := repositoryIntelligence{ProductID: id, GeneratedAt: time.Now().UTC(), Repositories: []repositoryIntelligenceEntry{}}
	for _, projectID := range linked.RepositoryIDs {
		project, online := store.knownProject(projectID)
		repository := cmp.Or(linked.AccessRepositories[projectID], project.GitRemote, latestRecordRepository(linked, projectID))
		if !access.allows(repository) {
			response.HiddenRepositories++
			continue
		}
		head := ""
		if online {
			head = project.Head
		}
		response.Repositories = append(response.Repositories, intelligenceEntry(linked, projectID, repository, head))
	}
	writeJSON(w, http.StatusOK, response)
}

// knownProject returns a registered checkout of the project and whether it is online now.
func (store *objectiveStore) knownProject(id string) (projectRecord, bool) {
	if store.runs == nil {
		return projectRecord{}, false
	}
	if project, online := store.runs.registry.onlineProject(id); online {
		return project, true
	}
	registry := store.runs.registry
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	for _, project := range registry.projects {
		if project.ID == id {
			return project, false
		}
	}
	return projectRecord{}, false
}

func latestRecordRepository(linked product, projectID string) string {
	for index := len(linked.RepositoryModels) - 1; index >= 0; index-- {
		if linked.RepositoryModels[index].ProjectID == projectID {
			return linked.RepositoryModels[index].Repository
		}
	}
	return ""
}

// intelligenceEntry describes one repository from its latest model record and its latest admitted model. head is the
// online checkout's reported head, or "" when the checkout is offline or reported none: freshness is then unknown.
func intelligenceEntry(linked product, projectID, repository, head string) repositoryIntelligenceEntry {
	entry := repositoryIntelligenceEntry{ProjectID: projectID, Repository: repository, Availability: "not_modelled",
		Freshness: freshnessUnknown, Problems: []string{}, Modules: []intelligenceModule{},
		Dependencies: []intelligenceDependency{}, References: []architectureReference{}, History: []intelligenceChange{}}
	var latest, admitted *repositoryModel
	for index := len(linked.RepositoryModels) - 1; index >= 0; index-- {
		model := &linked.RepositoryModels[index]
		if model.ProjectID != projectID {
			continue
		}
		latest = cmp.Or(latest, model)
		if admitted == nil && model.Status == "admitted" && model.Model != nil {
			admitted = model
		}
	}
	if latest == nil {
		return entry
	}
	entry.Availability = latest.Status
	entry.Problems = append(entry.Problems, latest.Problems...)
	if admitted == nil {
		entry.ModelRunID, entry.AgentName, entry.CreatedAt = latest.RunID, latest.AgentName, &latest.CreatedAt
		return entry
	}
	if latest != admitted {
		entry.Availability, entry.LatestStatus = "admitted", latest.Status
	}
	entry.ModelCommit, entry.ModelRunID, entry.AgentName = admitted.Commit, admitted.RunID, admitted.AgentName
	entry.CreatedAt, entry.Provenance = &admitted.CreatedAt, admitted.Provenance
	if head != "" {
		entry.CurrentCommit = head
		entry.Freshness = map[bool]string{true: freshnessCurrent, false: freshnessStale}[head == admitted.Commit]
	}
	for _, module := range admitted.Model.Modules {
		entry.Modules = append(entry.Modules, intelligenceModule(module))
		if !isArchitectureDocument(module.Path) {
			continue
		}
		if len(entry.References) == maxArchitectureReferences {
			entry.Truncated = true
			continue
		}
		entry.References = append(entry.References, architectureReference{Path: module.Path, Purpose: module.Purpose,
			URL: "https://" + repository + "/blob/" + admitted.Commit + "/" + module.Path})
	}
	for _, dependency := range admitted.Model.Dependencies {
		entry.Dependencies = append(entry.Dependencies, intelligenceDependency(dependency))
	}
	for _, change := range admitted.Model.History {
		entry.History = append(entry.History, intelligenceChange(change))
	}
	return entry
}

func isArchitectureDocument(path string) bool {
	for _, prefix := range architectureDocumentPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}
