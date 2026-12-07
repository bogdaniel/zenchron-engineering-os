package main

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// maxIssueImport bounds how many issues one import reads from GitHub.
const maxIssueImport = 20

// importGitHubIssues answers POST /api/v1/objectives/{id}/github-issues/import: existing issues of a product repository
// become Tasks under the Objective, each linked as POST .../github-issue links an existing issue. Every issue is read
// and checked before anything is created, and all Tasks are stored in one write or none. GitHub is only read.
func (store *objectiveStore) importGitHubIssues(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string `json:"project_id"`
		Numbers   []int  `json:"numbers"`
	}
	if !localOrAuthorizedClient(r) {
		http.Error(w, "GitHub issue imports are available only from a local or signed-in client", http.StatusForbidden)
		return
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	slices.Sort(input.Numbers)
	input.Numbers = slices.Compact(input.Numbers)
	if len(input.Numbers) == 0 || len(input.Numbers) > maxIssueImport || input.Numbers[0] <= 0 {
		http.Error(w, fmt.Sprintf("numbers must list 1 to %d positive issue numbers", maxIssueImport), http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	parent, exists := store.get(strings.ToLower(r.PathValue("id")))
	if !exists || !store.visible(access, parent) {
		http.NotFound(w, r)
		return
	}
	if parent.Kind != kindObjective {
		http.Error(w, "issues are imported as Tasks under an Objective", http.StatusConflict)
		return
	}
	owner, repository, status, err := store.issueRepositoryOf(access, parent, input.ProjectID)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	issues := make([]gitHubIssue, 0, len(input.Numbers))
	// ponytail: up to maxIssueImport GitHub reads in sequence, bounded by the request context; read them concurrently
	// if imports grow.
	for _, number := range input.Numbers {
		issue, err := store.runs.registry.github.issue(r.Context(), owner, repository, number)
		if err != nil || issue.PullRequest != nil {
			http.Error(w, fmt.Sprintf("issue #%d is not a readable issue in %s/%s, so nothing was imported", number, owner, repository),
				http.StatusBadGateway)
			return
		}
		issues = append(issues, issue)
	}
	created, status, err := store.insertImportedTasks(access, parent, owner+"/"+repository, issues)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"created": created})
}

// issueRepositoryOf resolves project_id to the owner and name of a GitHub repository of item's active product that the
// caller may access, and checks that the control plane can authenticate to GitHub.
func (store *objectiveStore) issueRepositoryOf(access requestAccess, item objective, projectID string) (string, string, int, error) {
	projectID = strings.ToLower(projectID)
	linked, hasProduct := store.products.get(item.ProductID)
	remote, known := store.runs.registry.repositoryOf(projectID)
	owner, repository, isGitHub := githubRepositoryParts(remote)
	if !hasProduct || !linked.active() || !known || !isGitHub || !slices.Contains(linked.RepositoryIDs, projectID) ||
		!access.allows(remote) {
		return "", "", http.StatusConflict,
			fmt.Errorf("project_id must be a GitHub repository of this work item's active product that you may access")
	}
	if !store.runs.registry.github.authConfigured() {
		return "", "", http.StatusServiceUnavailable, fmt.Errorf("GitHub authentication is not configured on the control plane")
	}
	return owner, repository, 0, nil
}

// insertImportedTasks creates one linked Task per issue under parent in a single persisted write, refusing the whole
// import when any issue already tracks a work item of the product.
func (store *objectiveStore) insertImportedTasks(access requestAccess, parent objective, repository string,
	issues []gitHubIssue) ([]objective, int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if current, exists := store.items[parent.ID]; !exists || current.ProductID != parent.ProductID {
		return nil, http.StatusConflict, fmt.Errorf("the Objective changed meanwhile; reload")
	}
	for _, issue := range issues {
		for _, other := range store.items {
			if other.ProductID == parent.ProductID && other.GitHubIssue != nil &&
				strings.EqualFold(other.GitHubIssue.Repository, repository) && other.GitHubIssue.Number == issue.Number {
				return nil, http.StatusConflict, fmt.Errorf("%s#%d already tracks %q, so nothing was imported", repository,
					issue.Number, truncateUTF8(other.Title, 80))
			}
		}
	}
	now := time.Now().UTC()
	by := cmp.Or(access.user, localOperator)
	batch := maps.Clone(store.items)
	created := make([]objective, 0, len(issues))
	for _, issue := range issues {
		id, err := newStoryID()
		if err != nil {
			return nil, http.StatusInternalServerError, fmt.Errorf("could not create a work item id")
		}
		item := objective{ID: id, Title: truncateUTF8(cmp.Or(strings.TrimSpace(issue.Title), fmt.Sprintf("Issue #%d", issue.Number)), 200),
			Description: truncateUTF8(strings.TrimSpace(issue.Body), 5000), Kind: kindTask, ParentID: parent.ID,
			ProductID: parent.ProductID, Product: parent.Product, Status: "in_progress", CreatedAt: now, UpdatedAt: now,
			CreatedBy: access.user, Revision: 1,
			GitHubIssue: &gitHubIssueLink{Repository: repository, Number: issue.Number, URL: issue.HTMLURL, Title: issue.Title,
				State: issue.State, SyncedAt: now, ImportedBy: by}}
		if !validStoredObjective(item) {
			return nil, http.StatusBadGateway, fmt.Errorf("issue #%d cannot become a valid Task, so nothing was imported", issue.Number)
		}
		batch[id] = item
		created = append(created, item)
	}
	if err := hierarchyProblem(batch); err != nil {
		return nil, http.StatusConflict, fmt.Errorf("the import breaks the hierarchy: %w", err)
	}
	previous := store.items
	store.items = batch
	store.clearAncestorAcceptanceLocked(parent.ID)
	if err := store.persistLocked(); err != nil {
		store.items = previous
		return nil, http.StatusInternalServerError, fmt.Errorf("could not persist the imported Tasks; nothing was imported")
	}
	return created, 0, nil
}
