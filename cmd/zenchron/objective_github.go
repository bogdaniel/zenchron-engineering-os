package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// gitHubIssueLink maps a work item to the GitHub issue that tracks it (#628). GitHub owns the issue; Zenchron records
// what it last observed. A closed issue is evidence, not acceptance.
type gitHubIssueLink struct {
	Repository string    `json:"repository"`
	Number     int       `json:"number"`
	URL        string    `json:"url"`
	Title      string    `json:"title"`
	State      string    `json:"state"`
	SyncedAt   time.Time `json:"synced_at"`
	// CreatedByZenchron is true when Zenchron opened the issue; false when an existing issue was linked.
	CreatedByZenchron bool `json:"created_by_zenchron"`
}

// workItemMarker is the hidden line that identifies the issue Zenchron opened for a work item, so a retried
// creation finds it instead of opening a duplicate.
func workItemMarker(id string) string { return "zenchron:work-item " + id }

// findMarkedIssue returns the issue whose body carries marker, if GitHub's search finds one.
// ponytail: search indexing can lag a just-created issue by seconds; a retry inside that window could duplicate.
// Record the creation request durably and reconcile from the issue list if that window matters.
func (client gitHubClient) findMarkedIssue(ctx context.Context, owner, repository, marker string) (gitHubIssue, bool, error) {
	query := url.Values{"q": {fmt.Sprintf("repo:%s/%s in:body %q", owner, repository, marker)}}
	response, err := client.requestBytes(ctx, http.MethodGet, "/search/issues", "application/vnd.github+json", query, nil)
	if err != nil {
		return gitHubIssue{}, false, err
	}
	var result struct {
		Items []gitHubIssue `json:"items"`
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return gitHubIssue{}, false, err
	}
	index := slices.IndexFunc(result.Items, func(issue gitHubIssue) bool {
		return issue.PullRequest == nil && strings.Contains(issue.Body, marker)
	})
	if index < 0 {
		return gitHubIssue{}, false, nil
	}
	return result.Items[index], true, nil
}

// issueBody is what Zenchron publishes for a work item: its title and description, which the person reviewed when
// they chose to create the issue. Story conversations, requirement text and attachments are never included.
func issueBody(item objective) string {
	return strings.TrimSpace(item.Description) + "\n\n<!-- " + workItemMarker(item.ID) + " -->\n" +
		"_Tracked by Zenchron. Closing this issue does not accept the work item._"
}

// linkGitHubIssue links an existing issue (number) or opens one (create) for a work item in a product repository.
func (store *objectiveStore) linkGitHubIssue(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string `json:"project_id"`
		Number    int    `json:"number"`
		Create    bool   `json:"create"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if input.Create == (input.Number > 0) || input.Number < 0 {
		http.Error(w, "send either a positive issue number to link or create: true", http.StatusBadRequest)
		return
	}
	if !localOrAuthorizedClient(r) {
		http.Error(w, "GitHub issue links are available only from a local or signed-in client", http.StatusForbidden)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.get(id)
	if !exists || !store.visible(access, item) {
		http.NotFound(w, r)
		return
	}
	linked, hasProduct := store.products.get(item.ProductID)
	remote, known := store.runs.registry.repositoryOf(strings.ToLower(input.ProjectID))
	owner, repository, isGitHub := githubRepositoryParts(remote)
	switch {
	case item.GitHubIssue != nil:
		http.Error(w, "this work item is already linked to a GitHub issue", http.StatusConflict)
		return
	case !hasProduct || !linked.active() || !known || !isGitHub || !slices.Contains(linked.RepositoryIDs, strings.ToLower(input.ProjectID)) ||
		!access.allows(remote):
		http.Error(w, "project_id must be a GitHub repository of this work item's active product that you may access", http.StatusConflict)
		return
	case !store.runs.registry.github.authConfigured():
		http.Error(w, "GitHub authentication is not configured on the control plane", http.StatusServiceUnavailable)
		return
	}
	issue, created, err := store.resolveIssue(r.Context(), owner, repository, item, input.Number, input.Create)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	link := gitHubIssueLink{Repository: owner + "/" + repository, Number: issue.Number, URL: issue.HTMLURL, Title: issue.Title,
		State: issue.State, SyncedAt: time.Now().UTC(), CreatedByZenchron: created}
	status, err := store.recordIssueLink(id, link)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	updated, _ := store.get(id)
	writeJSON(w, http.StatusOK, updated)
}

// resolveIssue reads the issue to link, or finds or creates the work item's own issue. It holds no store lock.
func (store *objectiveStore) resolveIssue(ctx context.Context, owner, repository string, item objective, number int,
	create bool) (gitHubIssue, bool, error) {
	client := store.runs.registry.github
	if !create {
		issue, err := client.issue(ctx, owner, repository, number)
		if err != nil || issue.PullRequest != nil {
			return gitHubIssue{}, false, fmt.Errorf("issue #%d is not a readable issue in %s/%s", number, owner, repository)
		}
		return issue, false, nil
	}
	if issue, found, err := client.findMarkedIssue(ctx, owner, repository, workItemMarker(item.ID)); err != nil {
		return gitHubIssue{}, false, fmt.Errorf("GitHub search failed, so no issue was created; retry later")
	} else if found {
		return issue, true, nil
	}
	issue, err := client.createIssue(ctx, owner, repository, item.Title, issueBody(item))
	if err != nil {
		return gitHubIssue{}, false, fmt.Errorf("GitHub could not create the issue; check the token's issue permission")
	}
	return issue, true, nil
}

// recordIssueLink stores the link unless the item was linked meanwhile or another item already tracks the issue.
func (store *objectiveStore) recordIssueLink(id string, link gitHubIssueLink) (int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	item := store.items[id]
	if item.GitHubIssue != nil {
		return http.StatusConflict, fmt.Errorf("this work item was linked to a GitHub issue meanwhile")
	}
	for _, other := range store.items {
		if other.ID != id && other.ProductID == item.ProductID && other.GitHubIssue != nil &&
			strings.EqualFold(other.GitHubIssue.Repository, link.Repository) && other.GitHubIssue.Number == link.Number {
			return http.StatusConflict, fmt.Errorf("%s#%d already tracks %q", link.Repository, link.Number, other.Title)
		}
	}
	previous := item
	item.GitHubIssue = &link
	item.Revision++
	item.UpdatedAt = time.Now().UTC()
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		return http.StatusInternalServerError, fmt.Errorf("could not persist the GitHub link")
	}
	return 0, nil
}

// refreshGitHubIssue rereads a linked issue so external title and state changes are visible.
func (store *objectiveStore) refreshGitHubIssue(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.get(id)
	if !exists || !store.visible(access, item) || item.GitHubIssue == nil {
		http.NotFound(w, r)
		return
	}
	owner, repository, _ := strings.Cut(item.GitHubIssue.Repository, "/")
	if !access.allows("github.com/" + item.GitHubIssue.Repository) {
		http.NotFound(w, r)
		return
	}
	issue, err := store.runs.registry.github.issue(r.Context(), owner, repository, item.GitHubIssue.Number)
	if err != nil {
		http.Error(w, "GitHub issue details are unavailable; the last observed state is kept", http.StatusBadGateway)
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	current := store.items[id]
	if current.GitHubIssue == nil || current.GitHubIssue.Number != item.GitHubIssue.Number {
		http.Error(w, "the GitHub link changed meanwhile; reload", http.StatusConflict)
		return
	}
	previous := current
	link := *current.GitHubIssue
	link.Title, link.State, link.URL, link.SyncedAt = issue.Title, issue.State, issue.HTMLURL, time.Now().UTC()
	current.GitHubIssue = &link
	store.items[id] = current
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		http.Error(w, "could not persist the refreshed GitHub state", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, current)
}
