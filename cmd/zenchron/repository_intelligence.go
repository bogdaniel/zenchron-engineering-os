package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxArchitectureReferences   = 20
	maxIntelligenceProblems     = 10
	maxIntelligenceModules      = 60
	maxIntelligenceDependencies = 200
	maxIntelligenceHistory      = 60
)

type repositoryIntelligenceResponse struct {
	ProductID          string                   `json:"product_id"`
	GeneratedAt        time.Time                `json:"generated_at"`
	Repositories       []repositoryIntelligence `json:"repositories"`
	HiddenRepositories int                      `json:"hidden_repositories"`
}

type repositoryIntelligence struct {
	ProjectID              string                            `json:"project_id"`
	Repository             string                            `json:"repository"`
	Availability           string                            `json:"availability"`
	Freshness              string                            `json:"freshness"`
	ModelCommit            string                            `json:"model_commit,omitempty"`
	CurrentCommit          string                            `json:"current_commit,omitempty"`
	ModelRunID             string                            `json:"model_run_id,omitempty"`
	AgentName              string                            `json:"agent_name,omitempty"`
	CreatedAt              *time.Time                        `json:"created_at,omitempty"`
	Provenance             string                            `json:"provenance,omitempty"`
	LatestStatus           string                            `json:"latest_status,omitempty"`
	Problems               []string                          `json:"problems"`
	Modules                []repositoryModelModule           `json:"modules"`
	Dependencies           []repositoryModelDependency       `json:"dependencies"`
	ArchitectureReferences []repositoryArchitectureReference `json:"architecture_references"`
	History                []repositoryModelHistory          `json:"history"`
	Truncated              bool                              `json:"truncated"`
	ProblemsTruncated      bool                              `json:"problems_truncated"`
}

type repositoryModelModule struct {
	Path     string `json:"path"`
	Purpose  string `json:"purpose"`
	Language string `json:"language"`
}

type repositoryModelDependency struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type repositoryArchitectureReference struct {
	Path    string `json:"path"`
	Purpose string `json:"purpose"`
	// URL is omitted when the repository is unknown or not a host/path name, such as an SSH remote.
	URL string `json:"url,omitempty"`
}

type repositoryModelHistory struct {
	Module string `json:"module"`
	Ref    string `json:"ref"`
	Note   string `json:"note"`
}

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

	response := repositoryIntelligenceResponse{ProductID: id, GeneratedAt: time.Now().UTC(),
		Repositories: make([]repositoryIntelligence, 0, len(linked.RepositoryIDs))}
	for _, projectID := range linked.RepositoryIDs {
		repository := linked.AccessRepositories[projectID]
		if repository == "" && store.runs != nil {
			repository, _ = store.runs.registry.repositoryOf(projectID)
		}
		models := repositoryModelsForProject(linked.RepositoryModels, projectID)
		if repository == "" && len(models) > 0 {
			repository = models[len(models)-1].Repository
		}
		if repository == "" {
			// The repository is not known yet, so nothing identifies or authorizes it: it is not modelled.
			response.Repositories = append(response.Repositories, store.intelligenceForRepository(projectID, "", nil))
			continue
		}
		if !access.allows(repository) {
			response.HiddenRepositories++
			continue
		}
		response.Repositories = append(response.Repositories, store.intelligenceForRepository(projectID, repository, models))
	}
	writeJSON(w, http.StatusOK, response)
}

func repositoryModelsForProject(models []repositoryModel, projectID string) []repositoryModel {
	var result []repositoryModel
	for _, model := range models {
		if model.ProjectID == projectID {
			result = append(result, model)
		}
	}
	return result
}

func (store *objectiveStore) intelligenceForRepository(projectID, repository string, records []repositoryModel) repositoryIntelligence {
	entry := repositoryIntelligence{ProjectID: projectID, Repository: repository, Availability: "not_modelled", Freshness: "unknown",
		Problems: []string{}, Modules: []repositoryModelModule{}, Dependencies: []repositoryModelDependency{},
		ArchitectureReferences: []repositoryArchitectureReference{}, History: []repositoryModelHistory{}}
	var admitted *repositoryModel
	if len(records) > 0 {
		latest := records[len(records)-1]
		if latest.Status == "running" || latest.Status == "failed" {
			entry.Availability, entry.LatestStatus = latest.Status, latest.Status
			entry.Problems, entry.ProblemsTruncated = boundedModelProblems(latest.Problems)
		} else if latest.Status == "admitted" && latest.Model != nil {
			entry.Availability = "admitted"
		}
		for index := len(records) - 1; index >= 0; index-- {
			if records[index].Status == "admitted" && records[index].Model != nil {
				model := records[index]
				admitted = &model
				break
			}
		}
	}
	if admitted == nil {
		return entry
	}
	entry.ModelCommit, entry.ModelRunID, entry.AgentName = admitted.Commit, admitted.RunID, admitted.AgentName
	entry.CreatedAt, entry.Provenance = &admitted.CreatedAt, admitted.Provenance
	if entry.LatestStatus == "" {
		entry.Problems, entry.ProblemsTruncated = boundedModelProblems(admitted.Problems)
	}
	model := admitted.Model
	entry.Truncated = len(model.Modules) > maxIntelligenceModules ||
		len(model.Dependencies) > maxIntelligenceDependencies || len(model.History) > maxIntelligenceHistory
	for _, module := range model.Modules[:min(len(model.Modules), maxIntelligenceModules)] {
		entry.Modules = append(entry.Modules, repositoryModelModule{Path: module.Path, Purpose: module.Purpose, Language: module.Language})
	}
	for _, dependency := range model.Dependencies[:min(len(model.Dependencies), maxIntelligenceDependencies)] {
		entry.Dependencies = append(entry.Dependencies, repositoryModelDependency{From: dependency.From, To: dependency.To})
	}
	for _, change := range model.History[:min(len(model.History), maxIntelligenceHistory)] {
		entry.History = append(entry.History, repositoryModelHistory{Module: change.Module, Ref: change.Ref, Note: change.Note})
	}
	for _, module := range model.Modules {
		if !architecturePath(module.Path) {
			continue
		}
		if len(entry.ArchitectureReferences) == maxArchitectureReferences {
			entry.Truncated = true
			break
		}
		entry.ArchitectureReferences = append(entry.ArchitectureReferences, repositoryArchitectureReference{
			Path: module.Path, Purpose: module.Purpose, URL: repositoryCommitURL(repository, admitted.Commit, module.Path)})
	}
	if store.runs != nil {
		if project, online := store.runs.registry.onlineProject(projectID); online && project.Head != "" {
			entry.CurrentCommit = project.Head
			entry.Freshness = "current"
			if project.Head != admitted.Commit {
				entry.Freshness = "stale"
			}
		}
	}
	return entry
}

func boundedModelProblems(problems []string) ([]string, bool) {
	truncated := len(problems) > maxIntelligenceProblems
	if len(problems) > maxIntelligenceProblems {
		problems = problems[:maxIntelligenceProblems]
	}
	result := make([]string, len(problems))
	for index, problem := range problems {
		result[index] = truncateUTF8(problem, 300)
		truncated = truncated || len(result[index]) != len(problem)
	}
	return result, truncated
}

func architecturePath(value string) bool {
	return strings.HasPrefix(value, "docs/adr/") || strings.HasPrefix(value, "docs/specs/") ||
		strings.HasPrefix(value, "docs/architecture/")
}

// repositoryCommitURL links a file at commit on the repository's web host, or is empty when the repository is not a
// host/owner/name path (unknown, or an SSH or scheme-qualified remote).
func repositoryCommitURL(repository, commit, filePath string) string {
	if !strings.Contains(repository, "/") || strings.ContainsAny(repository, ":@") {
		return ""
	}
	segments := strings.Split(filePath, "/")
	for index := range segments {
		segments[index] = url.PathEscape(segments[index])
	}
	return fmt.Sprintf("https://%s/blob/%s/%s", repository, commit, strings.Join(segments, "/"))
}
