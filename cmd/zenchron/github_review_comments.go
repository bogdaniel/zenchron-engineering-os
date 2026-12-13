package main

import (
	"net/http"
	"slices"
	"strings"
)

const (
	maxReviewInlineComments = 20
	maxRunInlineComments    = maxRunReviews * maxReviewInlineComments
	maxInlineCommentBody    = 2000
	maxInlineCommentPath    = 500
)

func reviewCreatorMayRoute(access requestAccess, item agentRun) bool {
	if access.enforced && access.policy == nil {
		return false
	}
	return access.allows(item.Repository) && access.mayDispatchTo(item.WorkerID)
}

// gitHubReviewComment is a bounded inline comment held until its parent review is submitted.
type gitHubReviewComment struct {
	ID                int64  `json:"id"`
	ReviewID          int64  `json:"review_id"`
	Author            string `json:"author"`
	AuthorAssociation string `json:"author_association"`
	CommitSHA         string `json:"commit_sha"`
	Path              string `json:"path"`
	Line              int    `json:"line"`
	Body              string `json:"body"`
}

func validGitHubReviewComments(comments []gitHubReviewComment) bool {
	if len(comments) > maxRunInlineComments {
		return false
	}
	counts := make(map[int64]int)
	for _, comment := range comments {
		if comment.ID < 1 || comment.ReviewID < 1 || comment.Author == "" || len(comment.Author) > 100 ||
			!trustedGitHubAuthor(comment.AuthorAssociation) || !validCommitSHA(comment.CommitSHA) || comment.Path == "" ||
			len(comment.Path) > maxInlineCommentPath || strings.ContainsAny(comment.Path, "\r\n\t") ||
			comment.Line < 1 || strings.TrimSpace(comment.Body) == "" || len(comment.Body) > maxInlineCommentBody {
			return false
		}
		counts[comment.ReviewID]++
		if counts[comment.ReviewID] > maxReviewInlineComments {
			return false
		}
	}
	return true
}

func (store *agentRunStore) applyReviewCommentEvent(access requestAccess, event gitHubWebhookEvent) (string, int) {
	comment := event.Comment
	if event.Action != "created" || comment.ID < 1 || comment.PullRequestReviewID < 1 {
		return "ignored: not a created review comment", 0
	}
	if !trustedGitHubAuthor(comment.AuthorAssociation) || comment.User.Login == "" || len(comment.User.Login) > 100 {
		return "ignored: the commenter is not an owner, member, or collaborator", 0
	}
	if len(comment.Body) > maxInlineCommentBody || len(comment.Path) == 0 || len(comment.Path) > maxInlineCommentPath ||
		strings.ContainsAny(comment.Path, "\r\n\t") {
		return "ignored: the review comment exceeds its bounds", 0
	}
	line := comment.OriginalLine
	if comment.Line != nil {
		line = *comment.Line
	}
	if line < 1 || !validCommitSHA(comment.CommitID) {
		return "ignored: the review comment has no current file location", 0
	}
	repository := webhookRepository(event)
	runID, found := store.findWorkGraphRunByPullRequestCommit(repository, event.PullRequest.Number, comment.CommitID)
	if !found {
		runID, found = store.findByPullRequest(repository, event.PullRequest.Number)
	}
	if !found {
		return "ignored: no run published this pull request", 0
	}
	store.mu.Lock()
	item, exists := store.items[runID]
	store.mu.Unlock()
	if !exists || item.GraphID == "" || store.graphs == nil {
		return "ignored: the pull request is not a WorkGraph", 0
	}
	if event.PullRequest.Head.Ref != item.Branch || event.PullRequest.State != "open" || event.PullRequest.Merged {
		return "ignored: the pull request is not open on the run's branch", 0
	}
	if comment.CommitID != item.CommitSHA {
		return "ignored: the review comment is for an older commit", 0
	}
	knownReview := findRunReview(item.GitHubReviews, comment.PullRequestReviewID)
	if knownReview != nil && (knownReview.State != "changes_requested" || knownReview.CommitSHA != comment.CommitID ||
		knownReview.Author != comment.User.Login) {
		return "ignored: the comment is not part of a trusted change request", 0
	}
	if !store.graphs.isCurrentExternalReviewCandidate(item, comment.CommitID) {
		return "ignored: the WorkGraph no longer accepts review findings", 0
	}
	newComment := gitHubReviewComment{ID: comment.ID, ReviewID: comment.PullRequestReviewID, Author: comment.User.Login,
		AuthorAssociation: comment.AuthorAssociation, CommitSHA: comment.CommitID, Path: comment.Path, Line: line,
		Body: strings.TrimSpace(comment.Body)}
	if newComment.Body == "" {
		return "ignored: the review comment is empty", 0
	}
	updated, status, message := store.update(runID, func(item *agentRun) (int, string) {
		if comment.CommitID != item.CommitSHA || slices.ContainsFunc(item.GitHubReviewComments,
			func(known gitHubReviewComment) bool { return known.ID == comment.ID }) {
			return 0, ""
		}
		if len(item.GitHubReviewComments) >= maxRunInlineComments ||
			countReviewComments(item.GitHubReviewComments, comment.PullRequestReviewID) >= maxReviewInlineComments {
			return http.StatusConflict, "the review comment limit was reached"
		}
		if !validGitHubReviewComments(append(slices.Clone(item.GitHubReviewComments), newComment)) {
			return http.StatusBadRequest, "the review comment is invalid"
		}
		item.GitHubReviewComments = append(slices.Clone(item.GitHubReviewComments), newComment)
		return 0, ""
	})
	if status != 0 {
		if status == http.StatusConflict {
			return "ignored: " + message, 0
		}
		return message, status
	}
	if updated.ID == "" || !slices.ContainsFunc(updated.GitHubReviewComments,
		func(known gitHubReviewComment) bool { return known.ID == comment.ID }) {
		return "ignored: the review comment is already recorded", 0
	}
	knownReview = findRunReview(updated.GitHubReviews, comment.PullRequestReviewID)
	if knownReview == nil {
		return "recorded pending review submission", 0
	}
	if knownReview.State != "changes_requested" || knownReview.CommitSHA != comment.CommitID || knownReview.Author != comment.User.Login {
		return "ignored: the comment is not part of a trusted change request", 0
	}
	outcome, status, message := store.reconcileInlineReviewComments(access, runID, knownReview.ID)
	if status != 0 {
		return message, status
	}
	defer store.graphs.reconcileAll()
	return outcome, 0
}

func (store *agentRunStore) reconcileInlineReviewComments(access requestAccess, runID string, reviewID int64) (string, int, string) {
	item, exists := store.get(runID)
	if !exists {
		return "ignored: the run is no longer available", 0, ""
	}
	review := findRunReview(item.GitHubReviews, reviewID)
	if review == nil || review.State != "changes_requested" {
		return "ignored: the review is not a trusted change request", 0, ""
	}
	if !reviewCreatorMayRoute(access.forUser(item.CreatedBy), item) {
		return "recorded; the run's creator may no longer queue work", 0, ""
	}
	if !store.graphs.isCurrentExternalReviewCandidate(item, review.CommitSHA) {
		return "ignored: the WorkGraph no longer accepts review findings", 0, ""
	}
	inline := matchingReviewComments(item, review.ID, review.Author, review.CommitSHA)
	if len(inline) == 0 {
		return "recorded; no inline comments are available", 0, ""
	}
	var external gitHubReview
	external.ID = review.ID
	external.User.Login = review.Author
	outcome, err := store.graphs.externalReviewFinding(item, external, review.CommitSHA, inline)
	if err != nil {
		return "could not record the review finding", http.StatusInternalServerError, err.Error()
	}
	return outcome, 0, ""
}

func findRunReview(reviews []runReview, id int64) *runReview {
	for i := range reviews {
		if reviews[i].ID == id {
			return &reviews[i]
		}
	}
	return nil
}

func (store *agentRunStore) findWorkGraphRunByPullRequestCommit(repository string, number int, commit string) (string, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for id, item := range store.items {
		if item.GraphID != "" && sameRepository(item.Repository, repository) && item.PullRequestNumber == number &&
			item.CommitSHA == commit {
			return id, true
		}
	}
	return "", false
}

func matchingReviewComments(item agentRun, reviewID int64, author, commit string) []gitHubReviewComment {
	var comments []gitHubReviewComment
	for _, comment := range item.GitHubReviewComments {
		if comment.ReviewID == reviewID && comment.Author == author && comment.CommitSHA == commit {
			comments = append(comments, comment)
		}
	}
	return comments
}

func countReviewComments(comments []gitHubReviewComment, reviewID int64) int {
	count := 0
	for _, comment := range comments {
		if comment.ReviewID == reviewID {
			count++
		}
	}
	return count
}
