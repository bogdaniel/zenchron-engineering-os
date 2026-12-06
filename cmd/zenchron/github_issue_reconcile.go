package main

import (
	"cmp"
	"context"
	"log"
	"net/http"
	"strings"
	"time"
)

// issueReconcileInterval is how often unconfirmed GitHub issue creations are looked up in the background.
const issueReconcileInterval = time.Minute

// reconcilePendingIssues links each unconfirmed creation reservation to the issue GitHub created for it, if any. It
// only reads GitHub: an issue that was never created stays unconfirmed until a person retries, which creates it.
func (store *objectiveStore) reconcilePendingIssues(ctx context.Context) {
	if store.runs == nil || !store.runs.registry.github.authConfigured() {
		return
	}
	store.mu.RLock()
	var pending []objective
	for _, item := range store.items {
		if item.GitHubIssue != nil && item.GitHubIssue.Pending && !store.issueInFlight[item.ID] {
			pending = append(pending, item)
		}
	}
	store.mu.RUnlock()
	for _, item := range pending {
		if ctx.Err() != nil {
			return
		}
		owner, repository, ok := strings.Cut(item.GitHubIssue.Repository, "/")
		if !ok || !store.claimReconcile(item.ID) {
			continue
		}
		issue, found, err := store.runs.registry.github.findMarkedIssue(ctx, owner, repository, workItemMarker(item.ID))
		if err == nil && found {
			link := gitHubIssueLink{Repository: item.GitHubIssue.Repository, Number: issue.Number, URL: issue.HTMLURL,
				Title: issue.Title, State: issue.State, SyncedAt: time.Now().UTC(), CreatedByZenchron: true,
				PublishedRevision: cmp.Or(item.GitHubIssue.RequestedRevision, item.Revision)}
			if status, recordErr := store.recordIssueLink(item.ID, link); recordErr != nil && status != http.StatusConflict {
				log.Printf("reconcile GitHub issue for work item %s: %v", item.ID, recordErr)
			}
		} else if err != nil {
			log.Printf("reconcile GitHub issue for work item %s: %v", item.ID, err)
		}
		store.releaseIssue(item.ID)
	}
}

// claimReconcile marks a reservation in flight unless a request is already working on it.
func (store *objectiveStore) claimReconcile(id string) bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.issueInFlight[id] {
		return false
	}
	if store.issueInFlight == nil {
		store.issueInFlight = map[string]bool{}
	}
	store.issueInFlight[id] = true
	return true
}

// controlPlane is the persistent control plane's handler plus the background work it owns.
type controlPlane struct {
	http.Handler
	objectives *objectiveStore
}

// runBackground reconciles unconfirmed GitHub issue creations and merged deliveries until ctx is cancelled.
func (plane controlPlane) runBackground(ctx context.Context) {
	ticker := time.NewTicker(issueReconcileInterval)
	defer ticker.Stop()
	for {
		plane.objectives.reconcilePendingIssues(ctx)
		plane.objectives.reconcileDeliveries()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
