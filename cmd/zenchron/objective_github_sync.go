package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Sync states of the text of an issue Zenchron created (#628).
const (
	issueTextInSync   = "in_sync"
	issueTextConflict = "conflict"
	issueTextUnknown  = "unknown"
)

func issueTextHash(title, body string) string {
	sum := sha256.Sum256([]byte(title + "\x00" + body))
	return hex.EncodeToString(sum[:])
}

// observe records what GitHub reports for the issue. Only issues Zenchron created have a text baseline; when GitHub's
// text differs from it, the link is in conflict and keeps the edited text so a person can compare both versions.
func (link *gitHubIssueLink) observe(issue gitHubIssue, now time.Time) {
	link.Title, link.State, link.URL, link.SyncedAt = issue.Title, issue.State, issue.HTMLURL, now
	observedHash := issueTextHash(issue.Title, issue.Body)
	switch {
	case !link.CreatedByZenchron:
		return
	case link.PendingWriteHash != "" && observedHash == link.PendingWriteHash:
		link.LastWrittenHash = link.PendingWriteHash
		if link.PendingWriteRevision > 0 {
			link.PublishedRevision = link.PendingWriteRevision
		}
		link.PendingWriteHash, link.PendingWriteRevision = "", 0
		link.SyncState, link.ConflictAt, link.GitHubTitle, link.GitHubBody = issueTextInSync, time.Time{}, "", ""
	case link.LastWrittenHash == "":
		link.SyncState = issueTextUnknown
	case observedHash == link.LastWrittenHash:
		link.SyncState, link.ConflictAt, link.GitHubTitle, link.GitHubBody = issueTextInSync, time.Time{}, "", ""
	default:
		if link.SyncState != issueTextConflict {
			link.ConflictAt = now
		}
		link.SyncState, link.GitHubTitle, link.GitHubBody = issueTextConflict, issue.Title, issue.Body
	}
}

// createdLink is the link for the issue a pending creation made, found by the creating request or by reconciliation.
// Its baseline is the text the creation sent, never the issue's current text, so an edit made on GitHub before the
// answer was recorded is a conflict (#944); a reservation recorded before fingerprints existed has none: unknown.
func (pending gitHubIssueLink) createdLink(issue gitHubIssue, itemRevision int, now time.Time) gitHubIssueLink {
	link := gitHubIssueLink{Repository: pending.Repository, Number: issue.Number, URL: issue.HTMLURL,
		CreatedByZenchron: true, PublishedRevision: cmp.Or(pending.RequestedRevision, itemRevision),
		ConfirmedNotCreatedBy: pending.ConfirmedNotCreatedBy, LastWrittenHash: pending.RequestedHash}
	link.observe(issue, now)
	return link
}

// adoptText makes the issue's current text the baseline Zenchron compares against.
func (link *gitHubIssueLink) adoptText(issue gitHubIssue) {
	link.Title, link.LastWrittenHash, link.SyncState = issue.Title, issueTextHash(issue.Title, issue.Body), issueTextInSync
	link.ConflictAt, link.GitHubTitle, link.GitHubBody = time.Time{}, "", ""
	link.PendingWriteHash, link.PendingWriteRevision = "", 0
}

// migrateLegacyIssueLink marks a created issue recorded before text hashes existed as unknown: its edits cannot be
// detected until a person adopts a baseline.
func migrateLegacyIssueLink(link *gitHubIssueLink) *gitHubIssueLink {
	if link == nil || link.Pending || !link.CreatedByZenchron || link.LastWrittenHash != "" || link.SyncState != "" {
		return link
	}
	migrated := *link
	migrated.SyncState = issueTextUnknown
	return &migrated
}

func (client gitHubClient) updateIssueText(ctx context.Context, owner, repository string, number int, title, body string) (gitHubIssue, error) {
	payload, err := json.Marshal(struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}{title, body})
	if err != nil {
		return gitHubIssue{}, err
	}
	response, err := client.requestBytes(ctx, http.MethodPatch, "/repos/"+owner+"/"+repository+"/issues/"+strconv.Itoa(number),
		"application/vnd.github+json", nil, payload)
	if err != nil {
		return gitHubIssue{}, err
	}
	var issue gitHubIssue
	if err := json.Unmarshal(response, &issue); err != nil {
		return gitHubIssue{}, err
	}
	return issue, nil
}

// resolveGitHubIssueText is a person's decision on an issue whose text diverged from Zenchron's last write (or whose
// baseline is unknown): keep "github" adopts GitHub's text as the new baseline without writing; keep "zenchron"
// writes the work item's current title and description back to the issue.
func (store *objectiveStore) resolveGitHubIssueText(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Keep                string  `json:"keep"`
		AsDelegate          string  `json:"as_delegate"`
		ExpectedRevision    *int    `json:"expected_revision,omitempty"`
		ExpectedGitHubTitle *string `json:"expected_github_title,omitempty"`
		ExpectedGitHubBody  *string `json:"expected_github_body,omitempty"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if input.Keep != "github" && input.Keep != "zenchron" {
		http.Error(w, `keep must be "github" or "zenchron"`, http.StatusBadRequest)
		return
	}
	if (input.ExpectedGitHubTitle == nil) != (input.ExpectedGitHubBody == nil) {
		http.Error(w, "expected_github_title and expected_github_body must be supplied together", http.StatusBadRequest)
		return
	}
	if input.ExpectedRevision != nil && *input.ExpectedRevision < 1 {
		http.Error(w, "expected_revision must be positive", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(cmp.Or(input.AsDelegate, r.URL.Query().Get("as_delegate"))) != "" || !localOrAuthorizedClient(r) {
		http.Error(w, "an issue text conflict is resolved only by a local or signed-in person, never by a delegate", http.StatusForbidden)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.get(id)
	if !exists || !store.visible(access, item) || item.GitHubIssue == nil || item.GitHubIssue.Pending ||
		!access.allows("github.com/"+item.GitHubIssue.Repository) {
		http.NotFound(w, r)
		return
	}
	link := item.GitHubIssue
	if link.SyncState != issueTextConflict && link.SyncState != issueTextUnknown {
		http.Error(w, "this GitHub issue has no text conflict to resolve", http.StatusConflict)
		return
	}
	// Without a captured baseline nobody has seen GitHub's text, so it may be adopted but never overwritten.
	if link.SyncState == issueTextUnknown && input.Keep == "zenchron" {
		http.Error(w, "GitHub's text was never compared for this link; adopt it first, then edit the work item", http.StatusConflict)
		return
	}
	if input.ExpectedRevision != nil && item.Revision != *input.ExpectedRevision {
		http.Error(w, "the work item changed since the conflict was shown; review the new version and decide again", http.StatusConflict)
		return
	}
	owner, repository, _ := strings.Cut(link.Repository, "/")
	client := store.runs.registry.github
	issue, err := client.issue(r.Context(), owner, repository, link.Number)
	if err != nil {
		http.Error(w, "GitHub did not answer; the conflict is kept", http.StatusBadGateway)
		return
	}
	// If an earlier keep="zenchron" PATCH already landed on GitHub for this exact payload but saving the snapshot
	// failed, reconcile cleanly without a second PATCH or false conflict (#945).
	intendedTitle, intendedBody := item.Title, issueBody(item)
	intendedHash := issueTextHash(intendedTitle, intendedBody)
	if input.Keep == "zenchron" && link.PendingWriteHash != "" && link.PendingWriteHash == intendedHash &&
		issueTextHash(issue.Title, issue.Body) == link.PendingWriteHash {
		updated, status, err := store.updateIssueLink(id, link.Number, func(current *gitHubIssueLink) {
			current.observe(issue, time.Now().UTC())
		})
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		writeJSON(w, http.StatusOK, updated)
		return
	}
	// The person decided on the text they were shown; a newer edit on GitHub (including one another tab already
	// refreshed into the shared link) is shown first, never adopted or overwritten unseen (#942).
	expectedTitle, expectedBody := link.GitHubTitle, link.GitHubBody
	if input.ExpectedGitHubTitle != nil {
		expectedTitle, expectedBody = *input.ExpectedGitHubTitle, *input.ExpectedGitHubBody
	}
	if link.SyncState == issueTextConflict && (issue.Title != expectedTitle || issue.Body != expectedBody) {
		if _, status, err := store.updateIssueLink(id, link.Number, func(current *gitHubIssueLink) {
			current.observe(issue, time.Now().UTC())
		}); err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		http.Error(w, "the GitHub issue changed again since it was shown; review the new text and decide again", http.StatusConflict)
		return
	}
	if current, ok := store.get(id); !ok || (input.ExpectedRevision != nil && current.Revision != *input.ExpectedRevision) || current.Revision != item.Revision {
		http.Error(w, "the work item changed since the conflict was shown; review the new version and decide again", http.StatusConflict)
		return
	}
	if input.Keep == "zenchron" {
		if _, status, err := store.updateIssueLink(id, link.Number, func(current *gitHubIssueLink) {
			current.PendingWriteHash, current.PendingWriteRevision = intendedHash, item.Revision
		}); err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		issue, err = client.updateIssueText(r.Context(), owner, repository, link.Number, intendedTitle, intendedBody)
		if err != nil {
			http.Error(w, "GitHub did not answer; the conflict is kept", http.StatusBadGateway)
			return
		}
	}
	updated, status, err := store.updateIssueLink(id, link.Number, func(current *gitHubIssueLink) {
		current.observe(issue, time.Now().UTC())
		current.adoptText(issue)
		if input.Keep == "zenchron" {
			current.PublishedRevision = item.Revision
		}
	})
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// updateIssueLink changes the item's issue link in place and persists it, unless the link changed meanwhile.
func (store *objectiveStore) updateIssueLink(id string, number int, change func(*gitHubIssueLink)) (objective, int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	current := store.items[id]
	if current.GitHubIssue == nil || current.GitHubIssue.Pending || current.GitHubIssue.Number != number {
		return objective{}, http.StatusConflict, fmt.Errorf("the GitHub link changed meanwhile; reload")
	}
	previous := current
	link := *current.GitHubIssue
	change(&link)
	current.GitHubIssue = &link
	store.items[id] = current
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		return objective{}, http.StatusInternalServerError, fmt.Errorf("could not persist the GitHub issue link")
	}
	return current, 0, nil
}
