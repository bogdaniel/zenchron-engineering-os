package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const maxRepositoryModels = 5

// repositoryModel is a revision-bound, provenance-carrying description of one product repository (#57): its modules,
// the dependencies between them, the tests that cover them and how to build and test. Every fact is inferred by a
// read-only agent from the exact commit it read; it is advisory planning context, never authority.
type repositoryModel struct {
	RunID      string    `json:"run_id"`
	AgentName  string    `json:"agent_name"`
	ProjectID  string    `json:"project_id"`
	Repository string    `json:"repository"`
	CreatedAt  time.Time `json:"created_at"`
	Status     string    `json:"status"`
	Problems   []string  `json:"problems,omitempty"`
	// Commit is the exact commit the agent read; Provenance says how the facts were obtained.
	Commit     string                 `json:"commit,omitempty"`
	Provenance string                 `json:"provenance,omitempty"`
	Model      *repositoryModelResult `json:"model,omitempty"`
	// Stale is computed on read: the checkout has moved past Commit, so the facts may no longer hold.
	Stale bool `json:"stale,omitempty"`
	// CurrentCommit is the checkout's head when Stale is reported.
	CurrentCommit string `json:"current_commit,omitempty"`
}

type repositoryModelResult struct {
	Modules []struct {
		Path     string `json:"path"`
		Purpose  string `json:"purpose"`
		Language string `json:"language"`
	} `json:"modules"`
	Dependencies []struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"dependencies"`
	Tests []struct {
		Module string   `json:"module"`
		Paths  []string `json:"paths"`
	} `json:"tests"`
	Commands struct {
		Build string `json:"build"`
		Test  string `json:"test"`
	} `json:"commands"`
}

func (result repositoryModelResult) problem() error {
	if len(result.Modules) == 0 || len(result.Modules) > 60 || len(result.Dependencies) > 200 || len(result.Tests) > 60 {
		return fmt.Errorf("a repository model lists 1 to 60 modules, at most 200 dependencies and 60 test mappings")
	}
	paths := map[string]bool{}
	for _, module := range result.Modules {
		if !validDesignPath(strings.TrimSuffix(module.Path, "/")) || len(module.Purpose) > 300 || len(module.Language) > 40 || paths[module.Path] {
			return fmt.Errorf("each module needs a unique clean path and a purpose of at most 300 bytes")
		}
		paths[module.Path] = true
	}
	for _, dependency := range result.Dependencies {
		if !paths[dependency.From] || !paths[dependency.To] || dependency.From == dependency.To {
			return fmt.Errorf("dependencies must connect two different listed modules")
		}
	}
	for _, mapping := range result.Tests {
		if !paths[mapping.Module] || len(mapping.Paths) > 20 || tooLong(300, mapping.Paths...) {
			return fmt.Errorf("test mappings must name a listed module and at most 20 paths")
		}
	}
	if len(result.Commands.Build) > 300 || len(result.Commands.Test) > 300 {
		return fmt.Errorf("commands are at most 300 bytes")
	}
	return nil
}

const repositoryModelContract = resultContract + "```" + workerapi.ResultFence + `
{"repository_model":{"modules":[{"path":"cmd/server","purpose":"...","language":"Go"}],
"dependencies":[{"from":"cmd/server","to":"internal/store"}],"tests":[{"module":"internal/store","paths":["internal/store/store_test.go"]}],
"commands":{"build":"...","test":"..."}}}
` + "```" + `
Read the repository and describe its main modules (directories, at most 60), which modules depend on which, which
test files cover each module and the commands that build and test it. Report only what you verified in the files;
leave out what you could not confirm. Do not change files.`

// requestRepositoryModel queues a read-only run that describes one of the product's repositories.
func (store *objectiveStore) requestRepositoryModel(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AgentID   string `json:"agent_id"`
		ProjectID string `json:"project_id"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	linked, exists := store.products.get(id)
	if !exists || !linked.visible(access) {
		http.NotFound(w, r)
		return
	}
	project, online := store.runs.registry.onlineProject(strings.ToLower(input.ProjectID))
	if !linked.active() || !online || !slices.Contains(linked.RepositoryIDs, project.ID) || !access.allows(project.GitRemote) ||
		!access.mayDispatchTo(project.WorkerID) {
		http.Error(w, "a repository model needs an online checkout of this active product that you may dispatch to", http.StatusConflict)
		return
	}
	store.runs.agents.mu.RLock()
	profile, known := store.runs.agents.items[strings.ToLower(input.AgentID)]
	store.runs.agents.mu.RUnlock()
	if !known || !readOnlyCLIProfile(profile) {
		http.Error(w, "agent_id must name an active, read-only Codex or Claude Code profile", http.StatusConflict)
		return
	}
	run, status, message := store.runs.enqueue(agentRun{AgentID: profile.ID, AgentName: profile.Name, ProjectID: project.ID,
		ProjectName: project.Name, Repository: project.GitRemote, BaseBranch: project.Branch, WorkerID: project.WorkerID,
		WorkerName: project.WorkerName, Provider: profile.Provider, Profile: &profile, CreatedBy: access.user,
		Prompt: "Describe the structure of this repository for planning." + repositoryModelContract})
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	products := store.products
	products.mu.Lock()
	defer products.mu.Unlock()
	current := products.items[id]
	previous := current
	models := append(slices.Clone(current.RepositoryModels), repositoryModel{RunID: run.ID, AgentName: profile.Name,
		ProjectID: project.ID, Repository: project.GitRemote, CreatedAt: time.Now().UTC(), Status: "running"})
	if len(models) > maxRepositoryModels {
		models = models[len(models)-maxRepositoryModels:]
	}
	current.RepositoryModels = models
	products.items[id] = current
	if err := products.persistLocked(); err != nil {
		products.items[id] = previous
		store.runs.cancelRun(run.ID)
		http.Error(w, "could not persist the repository model request", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, models[len(models)-1])
}

// repositoryModels admits ended passes and lists the product's models for repositories the caller may access.
func (store *objectiveStore) repositoryModels(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	linked, exists := store.products.get(id)
	if !exists || !linked.visible(access) {
		http.NotFound(w, r)
		return
	}
	store.admitRepositoryModels(id)
	linked, _ = store.products.get(id)
	visible := []repositoryModel{}
	for _, model := range linked.RepositoryModels {
		if access.allows(model.Repository) {
			visible = append(visible, store.withStaleness(model))
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

// admitRepositoryModels records ended passes once. Runs are read before the product lock.
func (store *objectiveStore) admitRepositoryModels(productID string) {
	linked, exists := store.products.get(productID)
	if !exists || store.runs == nil {
		return
	}
	ended := map[string]agentRun{}
	for _, model := range linked.RepositoryModels {
		if run, found := store.runs.get(model.RunID); model.Status == "running" && (!found || !activeRun(run)) {
			ended[model.RunID] = run
		}
	}
	if len(ended) == 0 {
		return
	}
	products := store.products
	products.mu.Lock()
	defer products.mu.Unlock()
	current := products.items[productID]
	previous := current
	current.RepositoryModels = slices.Clone(current.RepositoryModels)
	for index, model := range current.RepositoryModels {
		run, done := ended[model.RunID]
		if model.Status != "running" || !done {
			continue
		}
		result, err := parseUnitResult(run.Result)
		switch {
		case run.Status != "succeeded":
			model.Status, model.Problems = "failed", []string{"The run did not finish: " + cmp.Or(run.Error, run.Status, "it no longer exists")}
		case err != nil || result.RepositoryModel == nil:
			model.Status, model.Problems = "failed", []string{"The agent reported no repository model: " + cmp.Or(errorText(err), "the result carried none")}
		case result.RepositoryModel.problem() != nil:
			model.Status, model.Problems = "failed", []string{result.RepositoryModel.problem().Error()}
		default:
			model.Status, model.Model, model.Commit = "admitted", result.RepositoryModel, run.BaseCommit
			model.Provenance = "inferred by " + model.AgentName + " from commit " + run.BaseCommit + "; advisory, not verified by a person"
		}
		current.RepositoryModels[index] = model
	}
	products.items[productID] = current
	if err := products.persistLocked(); err != nil {
		products.items[productID] = previous
	}
}

// withStaleness marks an admitted model stale when its checkout's reported head is no longer the commit it read.
func (store *objectiveStore) withStaleness(model repositoryModel) repositoryModel {
	if model.Status != "admitted" || store.runs == nil {
		return model
	}
	if project, online := store.runs.registry.onlineProject(model.ProjectID); online && project.Head != "" && project.Head != model.Commit {
		model.Stale, model.CurrentCommit = true, project.Head
	}
	return model
}

// repositoryModelSummary is the bounded planning context from the product's latest admitted model, or "".
func (product product) repositoryModelSummary() string {
	for index := len(product.RepositoryModels) - 1; index >= 0; index-- {
		model := product.RepositoryModels[index]
		if model.Status != "admitted" || model.Model == nil {
			continue
		}
		var summary strings.Builder
		fmt.Fprintf(&summary, "Repository model of %s at %s (%s):\n", model.Repository, model.Commit, model.Provenance)
		for _, module := range model.Model.Modules {
			fmt.Fprintf(&summary, "- %s: %s\n", module.Path, module.Purpose)
		}
		return truncateUTF8(summary.String(), 1500)
	}
	return ""
}

// latestModelStale reports whether the product's latest admitted model no longer matches its checkout's head.
func (store *objectiveStore) latestModelStale(linked product) bool {
	for index := len(linked.RepositoryModels) - 1; index >= 0; index-- {
		if model := linked.RepositoryModels[index]; model.Status == "admitted" {
			return store.withStaleness(model).Stale
		}
	}
	return false
}
