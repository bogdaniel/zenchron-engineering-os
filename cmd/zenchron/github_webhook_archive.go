package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// withdrawArchivedReviewComment processes a signed GitHub withdrawal after its run leaves the live index or its pull
// request closes. It uses the WorkGraph and run archives as the durable source of the original review identity.
func (store *agentRunStore) withdrawArchivedReviewComment(event gitHubWebhookEvent) (string, int) {
	if store.graphs == nil || store.graphs.runs == nil || event.PullRequest.Number < 1 || event.Comment.ID < 1 ||
		event.Comment.PullRequestReviewID < 1 || !validCommitSHA(event.Comment.CommitID) || event.PullRequest.Head.Ref == "" {
		return "ignored: archived review comment identity is incomplete", 0
	}
	updatedAt := event.Comment.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = event.Comment.CreatedAt
	}
	if updatedAt.IsZero() {
		return "ignored: archived review comment withdrawal has no timestamp", 0
	}
	repository := webhookRepository(event)
	owner, name, valid := githubRepositoryParts(repository)
	if !valid {
		return "ignored: archived review comment repository is invalid", 0
	}
	pullRequestURL := fmt.Sprintf("https://github.com/%s/%s/pull/%d", owner, name, event.PullRequest.Number)
	type target struct {
		run    agentRun
		review runReview
	}
	selected, found, err := func() (target, bool, error) {
		graphs := store.graphs
		graphs.mu.Lock()
		defer graphs.mu.Unlock()
		candidates, err := graphs.graphsLocked(func(entry archivedGraph) bool {
			return sameRepository(entry.Repository, repository) && slices.ContainsFunc(entry.PullRequestURLs, func(value string) bool {
				return strings.EqualFold(value, pullRequestURL)
			})
		})
		if err != nil {
			return target{}, false, fmt.Errorf("read WorkGraphs for archived review comment withdrawal: %w", err)
		}
		var selected target
		found := false
		for _, graph := range candidates {
			integrate := graph.integrateUnit()
			if integrate == nil {
				continue
			}
			for _, runID := range integrate.RunIDs {
				run, exists, err := store.anyRun(runID)
				if err != nil {
					return target{}, false, fmt.Errorf("read archived run %s for review comment withdrawal: %w", runID, err)
				}
				if !exists {
					return target{}, false, fmt.Errorf("run %s referenced by WorkGraph %s is missing", runID, graph.ID)
				}
				if run.PullRequestNumber != event.PullRequest.Number || !sameRepository(run.Repository, repository) ||
					run.pullRequestBranch() != event.PullRequest.Head.Ref {
					continue
				}
				// The run's current commit may be a later remediation commit; the review's own commit proves provenance.
				reviewIndex := slices.IndexFunc(run.GitHubReviews, func(review runReview) bool {
					return review.ID == event.Comment.PullRequestReviewID && review.State == "changes_requested" &&
						review.CommitSHA == event.Comment.CommitID
				})
				if reviewIndex < 0 {
					continue
				}
				review := run.GitHubReviews[reviewIndex]
				if review.Author == "" || event.Comment.User.Login != "" && !strings.EqualFold(review.Author, event.Comment.User.Login) {
					continue
				}
				recorded := slices.ContainsFunc(run.ReviewCommentEvents, func(previous reviewCommentEvent) bool {
					return previous.ID == event.Comment.ID && previous.ReviewID == event.Comment.PullRequestReviewID
				})
				if !recorded {
					continue
				}
				if !found || run.CreatedAt.After(selected.run.CreatedAt) {
					selected, found = target{run: run, review: review}, true
				}
			}
		}
		return selected, found, nil
	}()
	if err != nil {
		return "could not read archived review comment provenance", http.StatusServiceUnavailable
	}
	if !found {
		return "ignored: no archived run matches this inline review comment", 0
	}
	outcome, err := store.graphs.externalReviewCommentRevision(selected.run, selected.review, event.Comment.ID,
		updatedAt, "", 0, "", true)
	if err != nil {
		return "could not withdraw archived inline review finding", http.StatusInternalServerError
	}
	return outcome, 0
}
