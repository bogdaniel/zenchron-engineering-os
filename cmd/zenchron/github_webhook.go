package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	gitHubWebhookPath       = "/api/v1/github/webhook"
	maxWebhookBody          = 2 << 20
	minWebhookSecretSize    = 16
	maxRememberedDeliveries = 5000
	maxRunChecks            = 50
	maxRunReviews           = 20
	maxObservationWord      = 40
	// A delivery with this outcome is not remembered: the run may publish the commit it names a moment
	// later, and GitHub or an operator can then deliver it again.
	deferredOutcome = "deferred: not for the run's current commit"
)

// runCheck is one check run GitHub reported for a run's published commit.
type runCheck struct {
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion,omitempty"`
	URL         string    `json:"url,omitempty"`
	CommitSHA   string    `json:"commit_sha"`
	CompletedAt time.Time `json:"completed_at"`
}

// runReview is one review GitHub reported for a run's pull request. Imported says that its text was
// handed to the run as feedback; Queued says that it started a follow-up attempt.
type runReview struct {
	ID          int64     `json:"id"`
	State       string    `json:"state"`
	Author      string    `json:"author"`
	CommitSHA   string    `json:"commit_sha"`
	SubmittedAt time.Time `json:"submitted_at"`
	Imported    bool      `json:"imported,omitempty"`
	Queued      bool      `json:"queued,omitempty"`
}

// pendingReviewComment preserves a trusted inline comment until its parent review is admitted.
type pendingReviewComment struct {
	ID        int64     `json:"id"`
	ReviewID  int64     `json:"review_id"`
	Author    string    `json:"author"`
	CommitSHA string    `json:"commit_sha"`
	Path      string    `json:"path"`
	Line      int       `json:"line"`
	Body      string    `json:"body"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

type reviewCommentEvent struct {
	ID        int64     `json:"id"`
	ReviewID  int64     `json:"review_id"`
	UpdatedAt time.Time `json:"updated_at"`
	Deleted   bool      `json:"deleted,omitempty"`
}

func validReviewCommentEvents(events []reviewCommentEvent) bool {
	if len(events) > maxGraphMessages {
		return false
	}
	for index, event := range events {
		if event.ID < 1 || event.ReviewID < 1 || event.UpdatedAt.IsZero() ||
			slices.ContainsFunc(events[:index], func(previous reviewCommentEvent) bool { return previous.ID == event.ID }) {
			return false
		}
	}
	return true
}

func validPendingReviewComments(comments []pendingReviewComment) bool {
	if len(comments) > maxExternalReviewComments {
		return false
	}
	for index, comment := range comments {
		if comment.ID < 1 || comment.ReviewID < 1 || comment.Author == "" || len(comment.Author) > 100 ||
			!validCommitSHA(comment.CommitSHA) || comment.CommitSHA == "" || comment.Path == "" ||
			len(comment.Path) > maxMessageFile || comment.Line < 1 || comment.Body == "" ||
			len(comment.Body) > maxExternalReviewCommentBody {
			return false
		}
		if slices.ContainsFunc(comments[:index], func(previous pendingReviewComment) bool { return previous.ID == comment.ID }) {
			return false
		}
	}
	return true
}

func validRunObservations(checks []runCheck, reviews []runReview) bool {
	if len(checks) > maxRunChecks || len(reviews) > maxRunReviews {
		return false
	}
	for _, check := range checks {
		if check.Name == "" || len(check.Name) > 200 || len(check.URL) > 2048 || !validCommitSHA(check.CommitSHA) ||
			len(check.Status) > maxObservationWord || len(check.Conclusion) > maxObservationWord {
			return false
		}
	}
	for _, review := range reviews {
		if review.ID < 1 || len(review.Author) > 100 || !validCommitSHA(review.CommitSHA) || len(review.State) > maxObservationWord {
			return false
		}
	}
	return true
}

// webhookDeliveries remembers which GitHub deliveries were handled, so a redelivery changes nothing.
// ponytail: the newest 5,000 delivery ids in one file; a replay older than that is still harmless,
// because reviews and checks are applied idempotently.
type webhookDeliveries struct {
	mu   sync.Mutex
	path string
	ids  []string
	// epoch is the withdrawal-tracking epoch (#1031), fixed when the file is opened; see withdrawalEpochPrefix.
	epoch string
}

// withdrawalEpochPrefix marks the id this binary always saves last in the deliveries file: the withdrawal-tracking
// epoch (#1031). A binary from before it can acknowledge and lose the withdrawal of an archived graph's inline comment,
// and only while handling a webhook, which remembers its delivery. Such a binary keeps the marker as a delivery id and
// appends what it handles after it; a new field would instead stop it from starting, since state files are decoded
// strictly. So a marker that is not last, or none, starts a new epoch, and every record archived in an earlier one no
// longer proves its withdrawals.
const withdrawalEpochPrefix = "zenchron-withdrawal-epoch:"

func openWebhookDeliveries(path string) (*webhookDeliveries, error) {
	var state struct {
		Version int      `json:"version"`
		IDs     []string `json:"ids"`
	}
	if path != "" {
		exists, err := loadStateFile(path, &state)
		if err != nil {
			return nil, fmt.Errorf("load webhook deliveries: %w", err)
		}
		if exists && (state.Version != stateFileVersion || len(state.IDs) > maxRememberedDeliveries) {
			return nil, fmt.Errorf("load webhook deliveries: unsupported or invalid state")
		}
	}
	deliveries := &webhookDeliveries{path: path, ids: slices.DeleteFunc(slices.Clone(state.IDs), func(id string) bool {
		return strings.HasPrefix(id, withdrawalEpochPrefix)
	})}
	if count := len(state.IDs); count > 0 {
		if epoch, marked := strings.CutPrefix(state.IDs[count-1], withdrawalEpochPrefix); marked && epoch != "" {
			deliveries.epoch = epoch
			return deliveries, nil
		}
	}
	deliveries.epoch = rand.Text()
	deliveries.ids = deliveries.ids[max(0, len(deliveries.ids)-maxRememberedDeliveries+1):]
	if err := deliveries.saveLocked(); err != nil {
		return nil, fmt.Errorf("start a withdrawal-tracking epoch: %w", err)
	}
	return deliveries, nil
}

// withdrawalEpoch is the current withdrawal-tracking epoch; it never changes while the process runs.
func (deliveries *webhookDeliveries) withdrawalEpoch() string {
	return deliveries.epoch
}

func (deliveries *webhookDeliveries) seen(id string) bool {
	deliveries.mu.Lock()
	defer deliveries.mu.Unlock()
	return slices.Contains(deliveries.ids, id)
}

func (deliveries *webhookDeliveries) remember(id string) error {
	deliveries.mu.Lock()
	defer deliveries.mu.Unlock()
	if slices.Contains(deliveries.ids, id) {
		return nil
	}
	previous := deliveries.ids
	deliveries.ids = append(slices.Clone(deliveries.ids), id)
	// The epoch marker takes one of the remembered slots, so a binary from before it still loads the file.
	if len(deliveries.ids) >= maxRememberedDeliveries {
		deliveries.ids = deliveries.ids[len(deliveries.ids)-maxRememberedDeliveries+1:]
	}
	err := deliveries.saveLocked()
	if err != nil {
		deliveries.ids = previous
	}
	return err
}

// saveLocked writes the remembered ids with the epoch marker last. The caller holds deliveries.mu or owns deliveries.
func (deliveries *webhookDeliveries) saveLocked() error {
	if deliveries.path == "" {
		return nil
	}
	return writeStateFile(deliveries.path, struct {
		Version int      `json:"version"`
		IDs     []string `json:"ids"`
	}{stateFileVersion, append(slices.Clone(deliveries.ids), withdrawalEpochPrefix+deliveries.epoch)})
}

// loadWebhookSecret reads the secret shared with the GitHub webhook. Without it the endpoint does not exist.
func loadWebhookSecret() ([]byte, error) {
	secret := os.Getenv("ZENCHRON_GITHUB_WEBHOOK_SECRET")
	if secret == "" {
		return nil, nil
	}
	if len(secret) < minWebhookSecretSize {
		return nil, fmt.Errorf("ZENCHRON_GITHUB_WEBHOOK_SECRET must contain at least %d bytes", minWebhookSecretSize)
	}
	return []byte(secret), nil
}

func validWebhookSignature(secret, body []byte, header string) bool {
	signature, found := strings.CutPrefix(header, "sha256=")
	provided, err := hex.DecodeString(signature)
	if !found || err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	return hmac.Equal(provided, mac.Sum(nil))
}

// gitHubWebhookEvent holds the fields of the review and check-run events that the control plane uses.
type gitHubWebhookEvent struct {
	Action     string `json:"action"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	PullRequest struct {
		Number int    `json:"number"`
		State  string `json:"state"`
		Merged bool   `json:"merged"`
		Head   struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"head"`
	} `json:"pull_request"`
	Review struct {
		gitHubReview
		CommitID string `json:"commit_id"`
	} `json:"review"`
	Comment struct {
		ID                  int64     `json:"id"`
		PullRequestReviewID int64     `json:"pull_request_review_id"`
		CommitID            string    `json:"commit_id"`
		Path                string    `json:"path"`
		Line                *int      `json:"line"`
		OriginalLine        *int      `json:"original_line"`
		Body                string    `json:"body"`
		CreatedAt           time.Time `json:"created_at"`
		UpdatedAt           time.Time `json:"updated_at"`
		AuthorAssociation   string    `json:"author_association"`
		User                struct {
			Login string `json:"login"`
		} `json:"user"`
	} `json:"comment"`
	CheckRun struct {
		gitHubCheckRun
		HeadSHA      string    `json:"head_sha"`
		CompletedAt  time.Time `json:"completed_at"`
		PullRequests []struct {
			Number int `json:"number"`
		} `json:"pull_requests"`
	} `json:"check_run"`
}

// gitHubWebhook receives GitHub deliveries for pull-request reviews and check runs. A delivery is
// accepted only with a valid signature, is handled once, and changes a run only when it names that run's
// repository, pull request, branch, and exact published commit. Everything else is acknowledged and
// ignored, so GitHub does not retry and a forged or stale event cannot start work.
func (store *agentRunStore) gitHubWebhook(w http.ResponseWriter, r *http.Request) {
	if len(store.webhookSecret) == 0 {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		http.Error(w, "webhook body is too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	if !validWebhookSignature(store.webhookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		http.Error(w, "webhook signature is invalid", http.StatusUnauthorized)
		return
	}
	delivery := r.Header.Get("X-GitHub-Delivery")
	if delivery == "" || len(delivery) > 100 || strings.ContainsAny(delivery, "\r\n") {
		http.Error(w, "webhook delivery id is invalid", http.StatusBadRequest)
		return
	}
	if store.deliveries.seen(delivery) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "duplicate"})
		return
	}
	var event gitHubWebhookEvent
	if err := json.Unmarshal(body, &event); err != nil {
		http.Error(w, "webhook body is not valid JSON", http.StatusBadRequest)
		return
	}
	outcome, status := "ignored: event is not handled", 0
	switch r.Header.Get("X-GitHub-Event") {
	case "ping":
		outcome = "pong"
	case "pull_request_review":
		outcome, status = store.applyReviewEvent(accessFor(r), event)
	case "pull_request_review_comment":
		outcome, status = store.applyReviewCommentEvent(accessFor(r), event)
	case "check_run":
		outcome, status = store.applyCheckRunEvent(event)
	}
	if status != 0 {
		// Not remembered: GitHub or an operator can deliver it again once the cause is fixed.
		http.Error(w, outcome, status)
		return
	}
	if outcome == deferredOutcome {
		writeJSON(w, http.StatusOK, map[string]string{"status": outcome})
		return
	}
	if err := store.deliveries.remember(delivery); err != nil {
		http.Error(w, "could not persist the webhook delivery", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": outcome})
}

// applyReviewCommentEvent saves trusted-candidate comments until their parent review is admitted.
func (store *agentRunStore) applyReviewCommentEvent(access requestAccess, event gitHubWebhookEvent) (string, int) {
	store.reviewCommentMu.Lock()
	defer store.reviewCommentMu.Unlock()

	comment := event.Comment
	if (event.Action != "created" && event.Action != "edited" && event.Action != "deleted") || comment.ID < 1 || comment.PullRequestReviewID < 1 {
		return "ignored: invalid or unsupported review comment", 0
	}
	if event.Action != "deleted" && (comment.Path == "" || comment.User.Login == "" || len(comment.Path) > maxMessageFile ||
		strings.TrimSpace(comment.Body) == "") {
		return "ignored: invalid or unsupported review comment", 0
	}
	if event.Action != "deleted" && (!trustedGitHubAuthor(comment.AuthorAssociation) || len(comment.User.Login) > 100) {
		return "ignored: the commenter is not an owner, member, or collaborator", 0
	}
	line := comment.Line
	if line == nil {
		line = comment.OriginalLine
	}
	if event.Action != "deleted" && (line == nil || *line < 1) {
		return "ignored: review comment has no line", 0
	}
	runID, found := store.findByPullRequest(webhookRepository(event), event.PullRequest.Number)
	if !found {
		return "ignored: no run published this pull request", 0
	}
	previousRun, _ := store.get(runID)
	previousEventIndex := slices.IndexFunc(previousRun.ReviewCommentEvents,
		func(previous reviewCommentEvent) bool { return previous.ID == comment.ID })
	var previousEvent reviewCommentEvent
	if previousEventIndex >= 0 {
		previousEvent = previousRun.ReviewCommentEvents[previousEventIndex]
	}
	if event.PullRequest.State != "open" || event.PullRequest.Merged {
		return "ignored: the pull request is no longer open", 0
	}
	var admitted *runReview
	outcome := ""
	staleCreate := false
	updatedAt := comment.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = comment.CreatedAt
	}
	if updatedAt.IsZero() && event.Action != "created" {
		return "ignored: review comment revision has no update timestamp", 0
	}
	updatedAt = updatedAt.UTC()
	pending := pendingReviewComment{ID: comment.ID, ReviewID: comment.PullRequestReviewID,
		Author: truncateUTF8(comment.User.Login, 100), CommitSHA: comment.CommitID, Path: comment.Path,
		Body: truncateUTF8(strings.TrimSpace(comment.Body), maxExternalReviewCommentBody), UpdatedAt: updatedAt}
	if line != nil {
		pending.Line = *line
	}
	deleted := event.Action == "deleted"
	updated, status, message := store.update(runID, func(item *agentRun) (int, string) {
		if event.PullRequest.Head.Ref != item.pullRequestBranch() || event.PullRequest.Head.SHA != item.CommitSHA ||
			comment.CommitID != item.CommitSHA {
			return http.StatusConflict, "ignored: review comment is not for the run's current candidate"
		}
		item.PendingReviewComments = slices.DeleteFunc(slices.Clone(item.PendingReviewComments), func(pending pendingReviewComment) bool {
			return pending.CommitSHA != item.CommitSHA
		})
		creator := access.forUser(item.CreatedBy)
		if !creator.allows(item.Repository) || !creator.mayDispatchTo(item.WorkerID) {
			return http.StatusForbidden, "ignored: the run's creator may no longer queue work"
		}
		if item.GraphID == "" || store.graphs == nil {
			return http.StatusConflict, "ignored: the pull request is not owned by a WorkGraph"
		}
		reviewIndex := slices.IndexFunc(item.GitHubReviews, func(review runReview) bool {
			return review.ID == comment.PullRequestReviewID
		})
		if deleted && reviewIndex >= 0 {
			admitted = &item.GitHubReviews[reviewIndex]
		}
		if !deleted && reviewIndex >= 0 {
			review := item.GitHubReviews[reviewIndex]
			if review.Author == "" || review.State != "changes_requested" || review.CommitSHA != item.CommitSHA ||
				!strings.EqualFold(review.Author, comment.User.Login) {
				return http.StatusConflict, "ignored: the comment is not part of an admitted change-request review"
			}
			admitted = &review
		}
		knownEvent := slices.IndexFunc(item.ReviewCommentEvents, func(previous reviewCommentEvent) bool { return previous.ID == comment.ID })
		if knownEvent >= 0 {
			previous := item.ReviewCommentEvents[knownEvent]
			stale := updatedAt.IsZero() || previous.Deleted && !deleted ||
				!updatedAt.After(previous.UpdatedAt) && !(deleted && updatedAt.Equal(previous.UpdatedAt))
			if stale {
				if event.Action == "created" && admitted != nil && !previous.Deleted {
					staleCreate = true
					outcome = "recorded; duplicate or stale review comment revision"
					return 0, ""
				}
				return http.StatusConflict, "recorded; duplicate or stale review comment revision"
			}
		}
		if knownEvent >= 0 {
			item.ReviewCommentEvents = slices.Clone(item.ReviewCommentEvents)
			item.ReviewCommentEvents[knownEvent] = reviewCommentEvent{ID: comment.ID, ReviewID: comment.PullRequestReviewID,
				UpdatedAt: updatedAt, Deleted: deleted}
		} else {
			if updatedAt.IsZero() {
				updatedAt = time.Now().UTC()
				pending.UpdatedAt = updatedAt
			}
			commentCount := 0
			for _, previous := range item.ReviewCommentEvents {
				if previous.ReviewID == comment.PullRequestReviewID {
					commentCount++
				}
			}
			if len(item.ReviewCommentEvents) >= maxGraphMessages || commentCount >= maxExternalReviewComments {
				return http.StatusConflict, "recorded; the review comment revision limit was reached"
			}
			item.ReviewCommentEvents = append(slices.Clone(item.ReviewCommentEvents), reviewCommentEvent{ID: comment.ID,
				ReviewID: comment.PullRequestReviewID, UpdatedAt: updatedAt, Deleted: deleted})
		}
		if event.Action == "edited" && admitted != nil {
			pendingIndex := slices.IndexFunc(item.PendingReviewComments, func(existing pendingReviewComment) bool {
				return existing.ID == comment.ID
			})
			if pendingIndex >= 0 {
				item.PendingReviewComments = slices.Clone(item.PendingReviewComments)
				item.PendingReviewComments[pendingIndex] = pending
			} else {
				if len(item.PendingReviewComments) >= maxExternalReviewComments {
					return http.StatusConflict, "recorded; the pending inline comment limit was reached"
				}
				item.PendingReviewComments = append(slices.Clone(item.PendingReviewComments), pending)
			}
		} else {
			item.PendingReviewComments = slices.DeleteFunc(slices.Clone(item.PendingReviewComments), func(existing pendingReviewComment) bool {
				return existing.ID == comment.ID
			})
		}
		if deleted {
			outcome = "recorded; the inline review comment was withdrawn"
			return 0, ""
		}
		if reviewIndex < 0 {
			if len(item.PendingReviewComments) >= maxExternalReviewComments {
				return http.StatusConflict, "recorded; the pending inline comment limit was reached"
			}
			item.PendingReviewComments = append(slices.Clone(item.PendingReviewComments), pending)
			outcome = "recorded; waiting for the parent change-request review"
			return 0, outcome
		}
		outcome = "finding routed to the producers for a remediation pass"
		return 0, ""
	})
	if status != 0 {
		if status == http.StatusConflict || status == http.StatusForbidden {
			return message, 0
		}
		return message, status
	}
	if admitted == nil {
		return outcome, 0
	}
	if staleCreate {
		latestIndex := slices.IndexFunc(updated.PendingReviewComments, func(existing pendingReviewComment) bool {
			return existing.ID == comment.ID && existing.ReviewID == comment.PullRequestReviewID &&
				existing.CommitSHA == comment.CommitID && existing.UpdatedAt.After(updatedAt)
		})
		if latestIndex < 0 {
			if store.graphs.hasExternalReviewCommentFinding(updated, *admitted, comment.ID) {
				return "recorded; the inline comment was already routed to the producers", 0
			}
			return outcome, 0
		}
		pending = updated.PendingReviewComments[latestIndex]
	}
	if event.Action == "edited" || event.Action == "deleted" {
		outcome, err := store.graphs.externalReviewCommentRevision(updated, *admitted, comment.ID, updatedAt,
			comment.Path, pending.Line, comment.Body, deleted)
		if err != nil {
			_, restoreStatus, restoreMessage := store.update(runID, func(item *agentRun) (int, string) {
				index := slices.IndexFunc(item.ReviewCommentEvents, func(previous reviewCommentEvent) bool {
					return previous.ID == comment.ID && previous.UpdatedAt.Equal(updatedAt)
				})
				if index < 0 {
					return 0, ""
				}
				item.ReviewCommentEvents = slices.Clone(item.ReviewCommentEvents)
				if previousEventIndex >= 0 {
					item.ReviewCommentEvents[index] = previousEvent
				} else {
					item.ReviewCommentEvents = slices.Delete(item.ReviewCommentEvents, index, index+1)
				}
				return 0, ""
			})
			if restoreStatus != 0 {
				return "could not restore the review comment revision after a graph write failure: " + restoreMessage, http.StatusInternalServerError
			}
			return "could not update the review comment finding", http.StatusInternalServerError
		}
		if event.Action == "edited" && outcome != "recorded; no routed finding exists for this inline comment" {
			_, status, message := store.update(runID, func(item *agentRun) (int, string) {
				item.PendingReviewComments = slices.DeleteFunc(slices.Clone(item.PendingReviewComments), func(existing pendingReviewComment) bool {
					return existing.ID == comment.ID
				})
				return 0, ""
			})
			if status != 0 {
				return message, status
			}
		}
		defer store.graphs.reconcileAll()
		return outcome, 0
	}
	outcome, retryable, err := store.graphs.externalReviewCommentFinding(updated, *admitted, comment.ID, pending.Path,
		pending.Line, pending.Body, pending.UpdatedAt)
	if err != nil {
		if staleCreate {
			return "could not record the review comment", http.StatusInternalServerError
		}
		_, restoreStatus, restoreMessage := store.update(runID, func(item *agentRun) (int, string) {
			index := slices.IndexFunc(item.ReviewCommentEvents, func(previous reviewCommentEvent) bool {
				return previous.ID == comment.ID && previous.UpdatedAt.Equal(updatedAt)
			})
			if index < 0 {
				return 0, ""
			}
			item.ReviewCommentEvents = slices.Clone(item.ReviewCommentEvents)
			if previousEventIndex >= 0 {
				item.ReviewCommentEvents[index] = previousEvent
			} else {
				item.ReviewCommentEvents = slices.Delete(item.ReviewCommentEvents, index, index+1)
			}
			return 0, ""
		})
		if restoreStatus != 0 {
			return "could not restore the review comment event after a graph write failure: " + restoreMessage, http.StatusInternalServerError
		}
		return "could not record the review comment", http.StatusInternalServerError
	}
	if retryable {
		_, status, message := store.update(runID, func(item *agentRun) (int, string) {
			if slices.ContainsFunc(item.PendingReviewComments, func(existing pendingReviewComment) bool {
				return existing.ID == pending.ID
			}) {
				return 0, ""
			}
			if len(item.PendingReviewComments) >= maxExternalReviewComments {
				return http.StatusConflict, "the pending inline comment limit was reached"
			}
			item.PendingReviewComments = append(slices.Clone(item.PendingReviewComments), pending)
			return 0, ""
		})
		if status != 0 {
			return message, status
		}
		return outcome, http.StatusServiceUnavailable
	}
	if staleCreate {
		_, status, message := store.update(runID, func(item *agentRun) (int, string) {
			item.PendingReviewComments = slices.DeleteFunc(slices.Clone(item.PendingReviewComments), func(existing pendingReviewComment) bool {
				return existing.ID == comment.ID
			})
			return 0, ""
		})
		if status != 0 {
			return message, status
		}
	}
	if staleCreate || strings.HasPrefix(outcome, "finding routed") {
		defer store.graphs.reconcileAll()
	}
	return outcome, 0
}

func webhookRepository(event gitHubWebhookEvent) string {
	return "github.com/" + event.Repository.FullName
}

func (store *agentRunStore) reconcilePendingReviewComments(access requestAccess, runID string, review runReview) (string, int) {
	store.reviewCommentMu.Lock()
	defer store.reviewCommentMu.Unlock()

	item, exists := store.get(runID)
	if !exists {
		return "agent run not found", http.StatusNotFound
	}
	creator := access.forUser(item.CreatedBy)
	if review.State == "changes_requested" && (!creator.allows(item.Repository) || !creator.mayDispatchTo(item.WorkerID)) {
		return "pending inline review comments were retained because the run's creator may no longer queue work", 0
	}
	defer store.graphs.reconcileAll()
	for _, comment := range item.PendingReviewComments {
		if comment.ReviewID != review.ID {
			continue
		}
		if review.State == "changes_requested" && review.CommitSHA == item.CommitSHA && comment.CommitSHA == review.CommitSHA &&
			strings.EqualFold(review.Author, comment.Author) {
			_, retryable, err := store.graphs.externalReviewCommentFinding(item, review, comment.ID, comment.Path, comment.Line, comment.Body, comment.UpdatedAt)
			if err != nil {
				return "could not record the inline review finding", http.StatusInternalServerError
			}
			if retryable {
				return "the WorkGraph history limit is full; pending inline review comments were retained", http.StatusServiceUnavailable
			}
		}
		_, status, message := store.update(runID, func(item *agentRun) (int, string) {
			item.PendingReviewComments = slices.DeleteFunc(slices.Clone(item.PendingReviewComments), func(pending pendingReviewComment) bool {
				return pending.ID == comment.ID
			})
			return 0, ""
		})
		if status != 0 {
			return message, status
		}
	}
	return "pending inline review comments reconciled", 0
}

// applyReviewEvent records a submitted review on the run that published the pull request, and lets a
// change request from a repository owner, member, or collaborator queue a follow-up attempt.
func (store *agentRunStore) applyReviewEvent(access requestAccess, event gitHubWebhookEvent) (string, int) {
	review := event.Review
	if event.Action != "submitted" || review.ID < 1 {
		return "ignored: not a submitted review", 0
	}
	runID, found := store.findByPullRequest(webhookRepository(event), event.PullRequest.Number)
	if !found {
		return "ignored: no run published this pull request", 0
	}
	submitted := review.gitHubReview
	submitted.CommitID = review.CommitID
	open := event.PullRequest.State == "open" && !event.PullRequest.Merged
	return store.admitPullRequestReview(access, runID, event.PullRequest.Head.Ref, open, submitted)
}

// admitPullRequestReview applies one submitted review of a run's pull request, whether a webhook delivered it or
// sync-reviews read it from GitHub: the branch, exact commit, reviewer trust, deduplication and the run creator's
// current access are checked once here, and a WorkGraph's change request is routed to its producers (#272).
func (store *agentRunStore) admitPullRequestReview(
	access requestAccess, runID, headRef string, open bool, review gitHubReview,
) (string, int) {
	item, exists := store.get(runID)
	if !exists {
		return "ignored: no run published this pull request", 0
	}
	if headRef != item.pullRequestBranch() || !validCommitSHA(review.CommitID) {
		return "ignored: the review is not for the run's branch", 0
	}
	if review.CommitID == "" || review.CommitID != item.CommitSHA {
		return deferredOutcome, 0
	}
	if review.User.Login == "" || len(review.User.Login) > 100 || !trustedGitHubAuthor(review.AuthorAssociation) {
		return "ignored: the reviewer is not an owner, member, or collaborator", 0
	}
	observation := runReview{ID: review.ID, State: truncateUTF8(strings.ToLower(review.State), maxObservationWord), Author: truncateUTF8(review.User.Login, 100),
		CommitSHA: review.CommitID, SubmittedAt: review.SubmittedAt}
	hasReviewBody := strings.TrimSpace(review.Body) != ""
	requestsChanges := observation.State == "changes_requested" && hasReviewBody
	creator := access.forUser(item.CreatedBy)
	if slices.ContainsFunc(item.GitHubReviews, func(known runReview) bool { return known.ID == review.ID }) ||
		review.ID <= item.ImportedReviewID {
		if (observation.State != "changes_requested" || open) && item.GraphID != "" && store.graphs != nil {
			known := slices.IndexFunc(item.GitHubReviews, func(existing runReview) bool { return existing.ID == review.ID })
			if known >= 0 {
				if _, status := store.reconcilePendingReviewComments(access, item.ID, item.GitHubReviews[known]); status != 0 {
					return "could not record the pending review comments", status
				}
			}
		}
		return "ignored: the review is already recorded", 0
	}
	outcome := "recorded"
	// The follow-up runs under the authority of whoever started the run, checked against today's policy:
	// a creator who lost the repository or the worker can no longer have work queued in their name. Such a
	// request is not imported either, so an authorized user can still import and queue it with sync-reviews.
	observationRecorded := false
	switch {
	case !requestsChanges || (item.GraphID == "" || store.graphs == nil) && !reviewableAgentRun(item):
	case !hasReviewBody && (item.GraphID == "" || store.graphs == nil):
	case !creator.allows(item.Repository) || !creator.mayDispatchTo(item.WorkerID):
		outcome = "recorded; the run's creator may no longer queue work, import it with sync-reviews"
	case item.GraphID != "" && store.graphs != nil && !open:
		// A closed or merged pull request, also one merged outside Zenchron, is never remediated.
		outcome = "recorded; the pull request is no longer open"
	case item.GraphID != "" && store.graphs != nil:
		// #272: a WorkGraph's published run integrates; its producers remediate, then review and integration rerun.
		if hasReviewBody && creator.allows(item.Repository) && creator.mayDispatchTo(item.WorkerID) {
			routed, err := store.graphs.externalReviewFinding(item, review, review.CommitID)
			if err != nil {
				return "could not record the review finding", http.StatusInternalServerError
			}
			outcome = routed
		}
		defer store.graphs.reconcileAll()
	default:
		queued, imported, status, message := store.importReview(creator, item, review, true, &observation)
		if status == http.StatusConflict {
			// A full feedback history is a normal end state, not a failure GitHub should see.
			outcome = "recorded; " + message
			break
		}
		if status != 0 {
			return message, status
		}
		if !imported {
			return "ignored: the review is already recorded", 0
		}
		observationRecorded = true
		outcome = "feedback recorded"
		if queued.Status == "queued" {
			outcome = "follow-up attempt queued"
		}
	}
	if !observationRecorded {
		_, status, message := store.update(runID, func(item *agentRun) (int, string) {
			if review.ID <= item.ImportedReviewID ||
				slices.ContainsFunc(item.GitHubReviews, func(known runReview) bool { return known.ID == review.ID }) {
				return 0, ""
			}
			appendRunReview(item, observation)
			observationRecorded = true
			return 0, ""
		})
		if status != 0 {
			return message, status
		}
		if !observationRecorded {
			return "ignored: the review is already recorded", 0
		}
	}
	if (observation.State != "changes_requested" || open) && item.GraphID != "" && store.graphs != nil {
		latest, exists := store.get(runID)
		if exists {
			index := slices.IndexFunc(latest.GitHubReviews, func(known runReview) bool { return known.ID == review.ID })
			if index >= 0 {
				if _, status := store.reconcilePendingReviewComments(access, runID, latest.GitHubReviews[index]); status != 0 {
					return "could not record the pending review comments", status
				}
			}
		}
	}
	store.appendEvents(runID, item.Attempts, workerapi.AgentRunEvent{Kind: "status",
		Message: fmt.Sprintf("GitHub review by %s: %s (%s)", observation.Author, observation.State, outcome)})
	return outcome, 0
}

func appendRunReview(item *agentRun, observation runReview) {
	item.GitHubReviews = append(slices.Clone(item.GitHubReviews), observation)
	if len(item.GitHubReviews) > maxRunReviews {
		item.GitHubReviews = item.GitHubReviews[len(item.GitHubReviews)-maxRunReviews:]
	}
}

// importReview hands one GitHub change request to a run as feedback and remembers that it was imported.
// With queue set it also starts a follow-up attempt when the run and the caller allow one.
func (store *agentRunStore) importReview(
	access requestAccess, item agentRun, review gitHubReview, queue bool, observation *runReview,
) (agentRun, bool, int, string) {
	comment := truncateUTF8(review.User.Login+" on GitHub: "+strings.TrimSpace(review.Body), maxAgentRunCommentSize)
	imported := false
	updated, status, message := store.update(item.ID, func(item *agentRun) (int, string) {
		if review.ID <= item.ImportedReviewID {
			return 0, ""
		}
		if status, message := store.recordReviewLocked(item, access, comment, queue, false); status != 0 {
			return status, message
		}
		item.ImportedReviewID = review.ID
		imported = true
		if observation != nil {
			observation.Imported, observation.Queued = true, item.Status == "queued"
			appendRunReview(item, *observation)
		}
		return 0, ""
	})
	return updated, imported, status, message
}

// applyCheckRunEvent stores a completed check run on the run whose published commit it checked. A
// failed check is evidence shown with the run; it never starts work by itself.
func (store *agentRunStore) applyCheckRunEvent(event gitHubWebhookEvent) (string, int) {
	check := event.CheckRun
	if event.Action != "completed" || check.Name == "" || check.HeadSHA == "" {
		return "ignored: not a completed check run", 0
	}
	repository := webhookRepository(event)
	store.mu.Lock()
	runID := ""
	for id, item := range store.items {
		if sameRepository(item.Repository, repository) && item.PullRequestNumber > 0 && item.CommitSHA == check.HeadSHA {
			runID = id
			break
		}
	}
	item := store.items[runID]
	store.mu.Unlock()
	if runID == "" {
		return deferredOutcome, 0
	}
	// GitHub lists the pull requests of a check run except for forks; when it does, it must name the run's.
	if len(check.PullRequests) > 0 && !slices.ContainsFunc(check.PullRequests, func(pull struct {
		Number int `json:"number"`
	}) bool {
		return pull.Number == item.PullRequestNumber
	}) {
		return "ignored: the check run belongs to another pull request", 0
	}
	observation := runCheck{Name: truncateUTF8(check.Name, 200), Status: truncateUTF8(check.Status, maxObservationWord),
		Conclusion: truncateUTF8(check.Conclusion, maxObservationWord),
		URL:        check.HTMLURL, CommitSHA: check.HeadSHA, CompletedAt: check.CompletedAt}
	if len(observation.URL) > 2048 || !strings.HasPrefix(observation.URL, "https://") {
		observation.URL = ""
	}
	outcome := "check recorded"
	_, status, message := store.update(runID, func(item *agentRun) (int, string) {
		// The commit may have moved on between the lookup and this update.
		if item.CommitSHA != check.HeadSHA {
			outcome = deferredOutcome
			return 0, ""
		}
		// Results for a commit the run has since replaced say nothing about its current candidate.
		checks := slices.DeleteFunc(slices.Clone(item.Checks), func(known runCheck) bool { return known.CommitSHA != item.CommitSHA })
		index := slices.IndexFunc(checks, func(known runCheck) bool { return known.Name == observation.Name })
		switch {
		case index >= 0 && !observation.CompletedAt.After(checks[index].CompletedAt):
			outcome = "ignored: a newer result of this check is already recorded"
			return 0, ""
		case index >= 0:
			checks[index] = observation
		case len(checks) >= maxRunChecks:
			outcome = "ignored: the run already holds the maximum number of checks"
			return 0, ""
		default:
			checks = append(checks, observation)
		}
		item.Checks = checks
		return 0, ""
	})
	if status != 0 {
		return message, status
	}
	if outcome == "check recorded" && observation.Conclusion != "success" && observation.Conclusion != "neutral" && observation.Conclusion != "skipped" {
		store.appendEvents(runID, item.Attempts, workerapi.AgentRunEvent{Kind: "error",
			Message: fmt.Sprintf("GitHub check %q finished with %s on %s", observation.Name, observation.Conclusion, observation.CommitSHA[:min(12, len(observation.CommitSHA))])})
	}
	return outcome, 0
}
