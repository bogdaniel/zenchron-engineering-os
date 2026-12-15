package main

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	maxAgentRunComments    = 10
	maxAgentRunCommentSize = 1000
)

type agentRunComment struct {
	Body           string    `json:"body"`
	RequestChanges bool      `json:"request_changes"`
	CreatedAt      time.Time `json:"created_at"`
}

func validAgentRunComments(comments []agentRunComment) bool {
	if len(comments) > maxAgentRunComments {
		return false
	}
	for _, comment := range comments {
		if strings.TrimSpace(comment.Body) == "" || len(comment.Body) > maxAgentRunCommentSize || comment.CreatedAt.IsZero() {
			return false
		}
	}
	return true
}

func agentRunPrompt(item agentRun) string {
	var prompt strings.Builder
	prompt.WriteString(item.Prompt)
	prompt.WriteString(issuePromptSection(item))
	if item.BatchID != "" {
		// Batch runs report a typed handoff like WorkGraph units, so the batch shows what each run actually delivered.
		prompt.WriteString(batchHandoffContract)
	}
	if len(item.ReviewComments) == 0 {
		return prompt.String()
	}
	prompt.WriteString("\n\nReviewer feedback:\n")
	for _, comment := range item.ReviewComments {
		prompt.WriteString("- ")
		if comment.RequestChanges {
			prompt.WriteString("Requested changes: ")
		}
		prompt.WriteString(comment.Body)
		prompt.WriteByte('\n')
	}
	return prompt.String()
}

func (store *agentRunStore) canRequestChanges(item agentRun) bool {
	if !reviewableAgentRun(item) || item.implementationAttempts() >= maxAgentRunAttempts || item.Profile == nil ||
		!slices.Contains(item.Profile.Tools, "code.write") {
		return false
	}
	worker, online := store.registry.onlineWorker(item.WorkerID)
	return online && workerRunsProfile(worker, *item.Profile)
}

func reviewableAgentRun(item agentRun) bool {
	return item.DiffAvailable && (item.Status == "succeeded" || item.Status == "failed" || item.Status == "cancelled")
}

func (store *agentRunStore) addComment(w http.ResponseWriter, r *http.Request) {
	store.reviewRun(w, r, false)
}

func (store *agentRunStore) requestChanges(w http.ResponseWriter, r *http.Request) {
	store.reviewRun(w, r, true)
}

func (store *agentRunStore) reviewRun(w http.ResponseWriter, r *http.Request, requestChanges bool) {
	runID := strings.ToLower(r.PathValue("id"))
	if !validHexID(runID) {
		http.Error(w, "agent run id is invalid", http.StatusBadRequest)
		return
	}
	var input struct {
		Comment string `json:"comment"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Comment = strings.TrimSpace(input.Comment)
	if input.Comment == "" || len(input.Comment) > maxAgentRunCommentSize {
		http.Error(w, "review comment is invalid", http.StatusBadRequest)
		return
	}
	// A run review answers the run's own branch diff, so it names no published head (reviewedHead "").
	item, status, message := store.recordReview(accessFor(r), runID, "", "", input.Comment, requestChanges, true, nil)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	writeJSON(w, http.StatusOK, publicAgentRun(item))
}

// recordReview stores feedback on a finished run. A change request queues another pass only when the
// caller may dispatch work to the run's worker; feedback alone never starts work on someone's machine.
// A non-empty reviewedHead is the published head the feedback was written against; the run accepts it only while that
// head is still its candidate, so feedback never lands on, or requeues, a candidate nobody reviewed (#1060).
// publishedReviewIDs are the GitHub ids of the review being recorded, when Zenchron published it; they are remembered
// only together with the recorded comment, so its echo is never second feedback and a failed recording leaves the echo
// or a sync as the route to the run (#68 D1). A review whose id is already remembered, or whose echo was already
// imported, reached the run before and is not recorded again, which makes reconciling a publication after a crash or
// after its echo idempotent (#1017).
func (store *agentRunStore) recordReview(
	access requestAccess, runID, projectID, reviewedHead, comment string, requestChanges, requireQueue bool,
	publishedReviewIDs []int64,
) (agentRun, int, string) {
	// #824: a change request does not requeue work of a graph held by a security withdrawal. The graph lock is taken
	// before the run lock, as for run results; paths that do not require a queue stay held at lease instead.
	held := ""
	store.mu.Lock()
	before := store.items[runID]
	store.mu.Unlock()
	if before.GraphID != "" && store.graphs != nil {
		store.graphs.mu.Lock()
		defer store.graphs.mu.Unlock()
		if graph := store.graphs.graphs[before.GraphID]; graph != nil {
			held = store.graphs.securityHoldLocked(graph)
		}
	}
	updated, status, message := store.update(runID, func(item *agentRun) (int, string) {
		if projectID != "" && item.ProjectID != projectID {
			return http.StatusNotFound, "agent run not found"
		}
		if reviewedHead != "" && !strings.EqualFold(item.CommitSHA, reviewedHead) {
			return http.StatusConflict, "the agent run's candidate is not the reviewed head; feedback was not applied"
		}
		if held != "" && requestChanges && requireQueue {
			return http.StatusConflict, held
		}
		if slices.ContainsFunc(publishedReviewIDs, item.publishedReview) ||
			slices.ContainsFunc(publishedReviewIDs, item.importedReview) {
			return 0, ""
		}
		if status, message := store.recordReviewLocked(item, access, comment, requestChanges, requireQueue); status != 0 {
			return status, message
		}
		for _, id := range publishedReviewIDs {
			item.rememberPublishedReview(id)
		}
		return 0, ""
	})
	if status == http.StatusInternalServerError {
		return agentRun{}, status, "could not persist agent run review"
	}
	return updated, status, message
}

// rememberPublishedReviews remembers Zenchron's own published reviews without recording them as feedback. It is used
// only for a review settled after the pull request's head moved: it is never feedback on the new head, and remembering
// its ids keeps its echo from being imported as human feedback there (#1017).
func (store *agentRunStore) rememberPublishedReviews(runID string, ids []int64) (int, string) {
	_, status, message := store.update(runID, func(item *agentRun) (int, string) {
		for _, id := range ids {
			item.rememberPublishedReview(id)
		}
		return 0, ""
	})
	return status, message
}

// recordReviewLocked changes a run's review state while its store lock is held.
func (store *agentRunStore) recordReviewLocked(
	item *agentRun, access requestAccess, comment string, requestChanges, requireQueue bool,
) (int, string) {
	if !reviewableAgentRun(*item) {
		return http.StatusConflict, "only completed agent runs can be reviewed"
	}
	if requestChanges && item.Publishing {
		return http.StatusConflict, "pull request publication is in progress"
	}
	if len(item.ReviewComments) >= maxAgentRunComments {
		return http.StatusConflict, "agent run review history is full"
	}
	canQueue := requestChanges && store.canRequestChanges(*item) && access.mayDispatchTo(item.WorkerID)
	if requestChanges && !canQueue && requireQueue {
		return http.StatusConflict, "agent run cannot accept another code-change pass"
	}
	if canQueue && item.GraphID != "" && store.graphPublicationAttemptActiveLocked(item.GraphID) {
		return http.StatusConflict, "a reviewed WorkGraph candidate is being published; retry the change request afterward"
	}
	item.ReviewComments = append(item.ReviewComments, agentRunComment{
		Body: comment, RequestChanges: requestChanges, CreatedAt: time.Now().UTC(),
	})
	item.UpdatedAt = time.Now().UTC()
	if canQueue {
		item.requeue()
	}
	return 0, ""
}

// requeue returns a finished run to the queue for another pass on the same branch and worktree.
func (item *agentRun) requeue() {
	item.Status, item.Output, item.Error, item.CancelRequested, item.LeaseUntil = "queued", "", "", false, time.Time{}
	item.TerminationReason, item.Verification, item.Publication, item.PublishOnly = "", "", "", false
	item.UpdatedAt = time.Now().UTC()
}

// requeueForUnit queues another pass of a WorkUnit's finished run: remediation, a resumed decision, or
// publication of a reviewed candidate. The run's attempt limit bounds how often this can happen. A run
// that is already queued or running is left alone, so repeating the call is harmless.
func (store *agentRunStore) requeueForUnit(runID string, publish bool) (agentRun, int, string) {
	return store.update(runID, func(item *agentRun) (int, string) {
		if item.Status == "queued" || item.Status == "running" {
			return 0, ""
		}
		if item.implementationAttempts() >= maxAgentRunAttempts {
			return http.StatusConflict, "the run has used all of its attempts"
		}
		item.requeue()
		item.PullRequestEnabled = item.PullRequestEnabled || publish
		item.PublishOnly = publish
		return 0, ""
	})
}
