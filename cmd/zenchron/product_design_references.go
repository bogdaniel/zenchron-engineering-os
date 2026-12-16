package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

const maxDesignReferences = 50

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// designReference points at a design or product document committed to one of a product's repositories, at an exact
// commit (#558). Zenchron stores no design files and renders no previews: the reference is the repository, path and
// commit, with who added it. A file that disappears is marked unavailable; a reference is never re-pointed.
type designReference struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	ProjectID  string    `json:"project_id"`
	Repository string    `json:"repository"`
	Path       string    `json:"path"`
	Commit     string    `json:"commit"`
	AddedBy    string    `json:"added_by"`
	AddedAt    time.Time `json:"added_at"`
	Available  bool      `json:"available"`
	CheckedAt  time.Time `json:"checked_at"`
	Problem    string    `json:"problem,omitempty"`
	// DecisionStoryID and DecisionEntryID associate the reference with a decision recorded in one of the product's
	// stories (#558); they are checked when the reference is added and never change afterwards.
	DecisionStoryID string `json:"decision_story_id,omitempty"`
	DecisionEntryID string `json:"decision_entry_id,omitempty"`
}

// designReferenceInput is the body of POST /api/v1/products/{id}/design-references.
type designReferenceInput struct {
	ProjectID       string `json:"project_id"`
	Path            string `json:"path"`
	Commit          string `json:"commit"`
	Title           string `json:"title"`
	DecisionStoryID string `json:"decision_story_id"`
	DecisionEntryID string `json:"decision_entry_id"`
}

// validDesignPath accepts a clean relative repository path.
func validDesignPath(value string) bool {
	return value != "" && len(value) <= 300 && !strings.HasPrefix(value, "/") && path.Clean(value) == value &&
		!strings.Contains(value, "..") && !strings.ContainsAny(value, "\\\x00?#")
}

// designFileAt reports whether path exists as a file at commit, distinguishing a missing file from an unreachable API.
func (store *productStore) designFileAt(ctx context.Context, repository, filePath, commit string) (bool, error) {
	owner, name, ok := githubRepositoryParts(repository)
	if !ok || store.registry == nil {
		return false, fmt.Errorf("design references need a GitHub repository")
	}
	var content struct {
		Type string `json:"type"`
	}
	err := store.registry.github.get(ctx, "/repos/"+owner+"/"+name+"/contents/"+filePath, url.Values{"ref": {commit}}, &content)
	var status gitHubHTTPError
	if errors.As(err, &status) && status.statusCode == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("GitHub could not be reached to check the file; nothing was changed")
	}
	return content.Type == "file", nil
}

const designReferenceTargetConflict = "project_id must be a repository of this active product that you may access"

func (store *productStore) designReferenceRepository(item product, exists bool, projectID string, access requestAccess) (string, int) {
	if !exists || !item.visible(access) {
		return "", http.StatusNotFound
	}
	if store.registry == nil {
		return "", http.StatusConflict
	}
	repository, known := store.registry.repositoryOf(projectID)
	if !item.active() || !known || !slices.Contains(item.RepositoryIDs, projectID) || !access.allows(repository) {
		return "", http.StatusConflict
	}
	return repository, 0
}

// addDesignReference records a reference after confirming the file exists at the exact commit. The caller has
// decoded the input and verified any decision association against the product's stories.
func (store *productStore) addDesignReference(w http.ResponseWriter, r *http.Request, input designReferenceInput) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	input.ProjectID, input.Commit, input.Title = strings.ToLower(input.ProjectID), strings.ToLower(input.Commit), strings.TrimSpace(input.Title)
	if !validDesignPath(input.Path) || !commitPattern.MatchString(input.Commit) || input.Title == "" || len(input.Title) > 200 {
		http.Error(w, "a design reference needs a clean repository path, a full 40-character commit and a title", http.StatusBadRequest)
		return
	}
	item, exists := store.get(id)
	repository, status := store.designReferenceRepository(item, exists, input.ProjectID, access)
	if status == http.StatusNotFound {
		http.NotFound(w, r)
		return
	}
	if status != 0 {
		http.Error(w, designReferenceTargetConflict, status)
		return
	}
	present, err := store.designFileAt(r.Context(), repository, input.Path, input.Commit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if !present {
		http.Error(w, "no file exists at that path and commit", http.StatusConflict)
		return
	}
	referenceID, err := newHexID()
	if err != nil {
		http.Error(w, "could not create a reference id", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	reference := designReference{ID: referenceID, Title: input.Title, ProjectID: input.ProjectID, Repository: repository,
		Path: input.Path, Commit: input.Commit, AddedBy: cmp.Or(access.user, localOperator), AddedAt: now, Available: true, CheckedAt: now,
		DecisionStoryID: input.DecisionStoryID, DecisionEntryID: input.DecisionEntryID}
	store.mu.Lock()
	defer store.mu.Unlock()
	current, exists := store.items[id]
	currentRepository, status := store.designReferenceRepository(current, exists, input.ProjectID, access)
	if status == http.StatusNotFound {
		http.NotFound(w, r)
		return
	}
	if status != 0 || currentRepository != repository {
		http.Error(w, designReferenceTargetConflict, http.StatusConflict)
		return
	}
	if len(current.DesignReferences) >= maxDesignReferences {
		http.Error(w, "this product has the maximum number of design references", http.StatusConflict)
		return
	}
	previous := current
	current.DesignReferences = append(slices.Clone(current.DesignReferences), reference)
	store.items[id] = current
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		http.Error(w, "could not persist the design reference", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, reference)
}

// designReferences lists the product's references whose repository the caller may access.
func (store *productStore) designReferences(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	item, exists := store.get(strings.ToLower(r.PathValue("id")))
	if !exists || !item.visible(access) {
		http.NotFound(w, r)
		return
	}
	visible := []designReference{}
	for _, reference := range item.DesignReferences {
		if access.allows(reference.Repository) {
			visible = append(visible, reference)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

// checkDesignReference re-verifies one reference. A missing file makes it unavailable; it is never re-pointed.
func (store *productStore) checkDesignReference(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id, referenceID := strings.ToLower(r.PathValue("id")), strings.ToLower(r.PathValue("reference"))
	item, exists := store.get(id)
	index := slices.IndexFunc(item.DesignReferences, func(reference designReference) bool { return reference.ID == referenceID })
	if !exists || !item.visible(access) || index < 0 || !access.allows(item.DesignReferences[index].Repository) {
		http.NotFound(w, r)
		return
	}
	reference := item.DesignReferences[index]
	present, err := store.designFileAt(r.Context(), reference.Repository, reference.Path, reference.Commit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	current := store.items[id]
	index = slices.IndexFunc(current.DesignReferences, func(candidate designReference) bool { return candidate.ID == referenceID })
	if index < 0 {
		http.NotFound(w, r)
		return
	}
	previous := current
	current.DesignReferences = slices.Clone(current.DesignReferences)
	updated := current.DesignReferences[index]
	updated.Available, updated.CheckedAt, updated.Problem = present, time.Now().UTC(), ""
	if !present {
		updated.Problem = "The file no longer exists at the referenced commit."
	}
	current.DesignReferences[index] = updated
	store.items[id] = current
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		http.Error(w, "could not persist the check", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
