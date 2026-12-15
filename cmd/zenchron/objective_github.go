package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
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
	// Pending is a durable creation reservation: Zenchron may have asked GitHub to create the issue but has not
	// recorded the answer. The next create request reconciles from the issue list before creating anything.
	Pending bool `json:"pending,omitempty"`
	// PublishedRevision is the work item revision whose title and description were published.
	PublishedRevision int `json:"published_revision,omitempty"`
	// RequestedRevision and RequestedBy freeze a pending creation: the item revision whose content is published and
	// who asked. Sent records that the create request was sent and its outcome is unknown until reconciled; a sent
	// creation is never sent again unless a person confirms that no issue was created.
	RequestedRevision int    `json:"requested_revision,omitempty"`
	RequestedBy       string `json:"requested_by,omitempty"`
	// RequestedHash fingerprints the exact title and body the creation sends, recorded before it is sent, so a
	// reconciled issue is compared with what Zenchron wrote rather than with what it contains later (#944).
	RequestedHash string `json:"requested_hash,omitempty"`
	Sent          bool   `json:"sent,omitempty"`
	// ConfirmedNotCreatedBy records the person who, after an unknown outcome, confirmed that no issue was created and
	// so allowed this new creation. ConfirmedPendingLinkBy records the person who manually reconciled a pending
	// creation to a known issue whose hidden marker was no longer present (#943).
	ConfirmedNotCreatedBy  string `json:"confirmed_not_created_by,omitempty"`
	ConfirmedPendingLinkBy string `json:"confirmed_pending_link_by,omitempty"`
	// ImportedBy is the person who imported the issue as a new Task (#628).
	ImportedBy string `json:"imported_by,omitempty"`
	// ParentIssue is the parent work item's issue this issue was attached to as a native sub-issue; SubIssueProblem
	// explains why attaching failed. Neither affects the link itself.
	ParentIssue     int    `json:"parent_issue,omitempty"`
	SubIssueProblem string `json:"sub_issue_problem,omitempty"`
	// LastWrittenHash fingerprints the title and body Zenchron last wrote to an issue it created. SyncState compares
	// GitHub's current text with it: in_sync, conflict (someone edited the issue on GitHub; Zenchron does not
	// overwrite it until a person resolves) or unknown (a link recorded before hashes existed). ConflictAt is when the
	// conflict was first seen; GitHubTitle and GitHubBody are the edited text while it lasts.
	LastWrittenHash string    `json:"last_written_hash,omitempty"`
	SyncState       string    `json:"sync_state,omitempty"`
	ConflictAt      time.Time `json:"conflict_at,omitzero"`
	GitHubTitle     string    `json:"github_title,omitempty"`
	GitHubBody      string    `json:"github_body,omitempty"`
	// PendingWriteHash and PendingWriteRevision durably record an intended GitHub PATCH before it is sent, so if
	// saving the post-PATCH snapshot fails or the process restarts, the next refresh or retry reconciles the exact
	// intended result without a second PATCH or false conflict (#945).
	PendingWriteHash     string `json:"pending_write_hash,omitempty"`
	PendingWriteRevision int    `json:"pending_write_revision,omitempty"`
}

// workItemMarker is the hidden line that identifies the issue Zenchron opened for a work item, so a retried
// creation finds it instead of opening a duplicate.
func workItemMarker(id string) string { return "zenchron:work-item " + id }

// findMarkedIssue scans the repository's most recent issues (open and closed) for marker. Listing reads GitHub's
// primary data, so unlike search it sees an issue created a moment ago.
// ponytail: scans the newest 300 issues; an issue created earlier than that window would not be found.
func (client gitHubClient) findMarkedIssue(ctx context.Context, owner, repository, marker string) (gitHubIssue, bool, error) {
	for page := 1; page <= 3; page++ {
		query := url.Values{"state": {"all"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {"100"},
			"page": {strconv.Itoa(page)}}
		response, err := client.requestBytes(ctx, http.MethodGet, "/repos/"+owner+"/"+repository+"/issues",
			"application/vnd.github+json", query, nil)
		if err != nil {
			return gitHubIssue{}, false, err
		}
		var issues []gitHubIssue
		if err := json.Unmarshal(response, &issues); err != nil {
			return gitHubIssue{}, false, err
		}
		for _, issue := range issues {
			if issue.PullRequest == nil && strings.Contains(issue.Body, marker) {
				return issue, true, nil
			}
		}
		if len(issues) < 100 {
			break
		}
	}
	return gitHubIssue{}, false, nil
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
		// ConfirmNotCreated is a person's statement, after checking GitHub, that an unconfirmed creation made nothing.
		ConfirmNotCreated bool `json:"confirm_not_created"`
		// ConfirmPendingLink is a person's deliberate confirmation to reconcile an unknown-outcome creation to Number
		// when the issue no longer carries Zenchron's hidden marker (#943).
		ConfirmPendingLink bool `json:"confirm_pending_link"`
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
	pendingRecovery := false
	switch {
	case item.GitHubIssue != nil && !item.GitHubIssue.Pending:
		http.Error(w, "this work item is already linked to a GitHub issue", http.StatusConflict)
		return
	case item.GitHubIssue != nil && !input.Create:
		if !item.GitHubIssue.Sent {
			http.Error(w, "an issue creation for this work item is unresolved; retry create so it is reconciled first", http.StatusConflict)
			return
		}
		pendingRecovery = true
	}
	owner, repository, status, err := store.issueRepositoryOf(access, item, input.ProjectID)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	by := cmp.Or(access.user, localOperator)
	if input.Create {
		if item, status, err = store.reserveIssue(id, owner+"/"+repository, by, input.ConfirmNotCreated); err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		defer store.releaseIssue(id)
	} else if pendingRecovery {
		if item, status, err = store.reservePendingLink(id, owner+"/"+repository); err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		defer store.releaseIssue(id)
	}
	issue, created, err := store.resolveIssue(r.Context(), owner, repository, item, input.Number, input.Create)
	if errors.Is(err, errUnknownIssueOutcome) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	now := time.Now().UTC()
	link := gitHubIssueLink{Repository: owner + "/" + repository, Number: issue.Number, URL: issue.HTMLURL, Title: issue.Title,
		State: issue.State, SyncedAt: now}
	if pendingRecovery {
		hasMarker := strings.Contains(issue.Body, workItemMarker(item.ID))
		if !hasMarker && !input.ConfirmPendingLink {
			http.Error(w, fmt.Sprintf("issue #%d in %s does not carry this work item's hidden marker; verify on GitHub that it is the created issue and confirm linking it",
				issue.Number, item.GitHubIssue.Repository), http.StatusConflict)
			return
		}
		link = item.GitHubIssue.createdLink(issue, item.Revision, now)
		if !hasMarker {
			link.ConfirmedPendingLinkBy = by
		}
	} else if created {
		link = item.GitHubIssue.createdLink(issue, item.Revision, now)
	}
	status, err = store.recordIssueLink(id, link)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	store.attachSubIssue(r.Context(), id, issue)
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
		return gitHubIssue{}, false, fmt.Errorf("could not read the repository's issues, so no issue was created; retry later")
	} else if found {
		return issue, true, nil
	}
	// A creation that was already sent may exist although the list does not show it: never send it again here.
	if item.GitHubIssue.Sent {
		return gitHubIssue{}, false, errUnknownIssueOutcome
	}
	if err := store.markIssueSent(item.ID); err != nil {
		return gitHubIssue{}, false, err
	}
	issue, err := client.createIssue(ctx, owner, repository, item.Title, issueBody(item))
	if err != nil {
		// The request may still have created the issue. The reservation stays, so a retry reconciles first.
		return gitHubIssue{}, false, fmt.Errorf("GitHub did not confirm the issue; its outcome is unknown, so retry to reconcile before anything is created again")
	}
	return issue, true, nil
}

// reserveIssue records a durable creation reservation before GitHub is called, and marks the creation in flight in
// this process so a concurrent request cannot start a second one. It returns the item as reserved.
func (store *objectiveStore) reserveIssue(id, repository, by string, confirmNotCreated bool) (objective, int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.issueInFlight[id] {
		return objective{}, http.StatusConflict, fmt.Errorf("an issue for this work item is being created; wait and reload")
	}
	item := store.items[id]
	if item.GitHubIssue != nil && !item.GitHubIssue.Pending {
		return objective{}, http.StatusConflict, fmt.Errorf("this work item was linked to a GitHub issue meanwhile")
	}
	pending := item.GitHubIssue
	if pending != nil && !strings.EqualFold(pending.Repository, repository) {
		return objective{}, http.StatusConflict, fmt.Errorf("an issue creation for this work item is pending in %s; resolve it there first", pending.Repository)
	}
	// A new reservation, one whose request was never sent, or one a person confirmed made nothing is (re)frozen at
	// the current revision. A sent creation keeps its frozen content and is only reconciled.
	if pending == nil || !pending.Sent || confirmNotCreated {
		previous := item
		link := &gitHubIssueLink{Repository: repository, Pending: true, SyncedAt: time.Now().UTC(),
			RequestedRevision: item.Revision, RequestedBy: by, RequestedHash: issueTextHash(item.Title, issueBody(item))}
		if pending != nil && pending.Sent && confirmNotCreated {
			link.ConfirmedNotCreatedBy = by
		}
		item.GitHubIssue = link
		store.items[id] = item
		if err := store.persistLocked(); err != nil {
			store.items[id] = previous
			return objective{}, http.StatusInternalServerError, fmt.Errorf("could not record the issue creation; nothing was created")
		}
	}
	if store.issueInFlight == nil {
		store.issueInFlight = map[string]bool{}
	}
	store.issueInFlight[id] = true
	return item, 0, nil
}

// errUnknownIssueOutcome means an earlier create request may have created the issue but it cannot be found.
var errUnknownIssueOutcome = errors.New("an earlier request to create this issue may have succeeded, but the issue was not found; " +
	"check GitHub, then link the issue by number or retry with confirm_not_created")

// markIssueSent durably records that the create request is about to be sent, before it is sent.
func (store *objectiveStore) markIssueSent(id string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	item := store.items[id]
	if item.GitHubIssue == nil || !item.GitHubIssue.Pending {
		return fmt.Errorf("the issue creation is no longer pending; reload")
	}
	previous := item
	sent := *item.GitHubIssue
	sent.Sent = true
	item.GitHubIssue = &sent
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		return fmt.Errorf("could not record the issue creation; nothing was created")
	}
	return nil
}

// reservePendingLink locks a sent pending creation for manual reconciliation by issue number in its reserved
// repository, preventing concurrent creation or linking against a different repository (#943).
func (store *objectiveStore) reservePendingLink(id, repository string) (objective, int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.issueInFlight[id] {
		return objective{}, http.StatusConflict, fmt.Errorf("an issue for this work item is being created; wait and reload")
	}
	item := store.items[id]
	if item.GitHubIssue == nil || !item.GitHubIssue.Pending {
		return objective{}, http.StatusConflict, fmt.Errorf("this work item was linked to a GitHub issue meanwhile")
	}
	if !item.GitHubIssue.Sent {
		return objective{}, http.StatusConflict, fmt.Errorf("an issue creation for this work item is unresolved; retry create so it is reconciled first")
	}
	if !strings.EqualFold(item.GitHubIssue.Repository, repository) {
		return objective{}, http.StatusConflict, fmt.Errorf("an issue creation for this work item is pending in %s; link the issue in that repository first", item.GitHubIssue.Repository)
	}
	if store.issueInFlight == nil {
		store.issueInFlight = map[string]bool{}
	}
	store.issueInFlight[id] = true
	return item, 0, nil
}

func (store *objectiveStore) releaseIssue(id string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.issueInFlight, id)
}

// recordIssueLink stores the link unless the item was linked meanwhile or another item already tracks the issue.
func (store *objectiveStore) recordIssueLink(id string, link gitHubIssueLink) (int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	item := store.items[id]
	if item.GitHubIssue != nil && !item.GitHubIssue.Pending {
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

// refreshGitHubIssue rereads a linked issue so external title, state and text changes are visible. It never writes
// to GitHub, so text someone edited there is kept and reported as a conflict.
func (store *objectiveStore) refreshGitHubIssue(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.get(id)
	if !exists || !store.visible(access, item) || item.GitHubIssue == nil || item.GitHubIssue.Pending {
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
	updated, status, err := store.updateIssueLink(id, item.GitHubIssue.Number, func(link *gitHubIssueLink) {
		link.observe(issue, time.Now().UTC())
	})
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// attachSubIssue makes the item's issue a native GitHub sub-issue of its parent work item's issue when both live in
// the same repository, and records the outcome on the item's link. It never undoes the link.
func (store *objectiveStore) attachSubIssue(ctx context.Context, id string, issue gitHubIssue) {
	item, _ := store.get(id)
	parent, exists := store.get(item.ParentID)
	if !exists || item.GitHubIssue == nil || parent.GitHubIssue == nil || parent.GitHubIssue.Pending ||
		!strings.EqualFold(parent.GitHubIssue.Repository, item.GitHubIssue.Repository) || issue.ID == 0 {
		return
	}
	owner, repository, _ := strings.Cut(item.GitHubIssue.Repository, "/")
	payload, _ := json.Marshal(struct {
		SubIssueID int64 `json:"sub_issue_id"`
	}{issue.ID})
	_, err := store.runs.registry.github.requestBytes(ctx, http.MethodPost,
		"/repos/"+owner+"/"+repository+"/issues/"+strconv.Itoa(parent.GitHubIssue.Number)+"/sub_issues",
		"application/vnd.github+json", nil, payload)
	store.mu.Lock()
	defer store.mu.Unlock()
	current := store.items[id]
	if current.GitHubIssue == nil || current.GitHubIssue.Number != issue.Number {
		return
	}
	previous := current
	link := *current.GitHubIssue
	link.ParentIssue, link.SubIssueProblem = parent.GitHubIssue.Number, ""
	if err != nil {
		link.ParentIssue, link.SubIssueProblem = 0, "GitHub did not attach it as a sub-issue of #"+strconv.Itoa(parent.GitHubIssue.Number)+
			"; link it in GitHub or check that sub-issues are enabled"
	}
	current.GitHubIssue = &link
	store.items[id] = current
	if persistErr := store.persistLocked(); persistErr != nil {
		store.items[id] = previous
	}
}
