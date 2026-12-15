package main

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	maxAgentRunComments    = 10
	maxAgentRunCommentSize = 1000
)

type agentRunComment struct {
	Body           string    `json:"body"`
	RequestChanges bool      `json:"request_changes"`
	CreatedAt      time.Time `json:"created_at"`
	FeedbackType   string    `json:"feedback_type,omitempty"`
	RunID          string    `json:"run_id,omitempty"`
	Attempt        int       `json:"attempt,omitempty"`
	ExecutionID    string    `json:"execution_id,omitempty"`
	SourceBaseline string    `json:"source_baseline,omitempty"`
}

func validAgentRunComments(comments []agentRunComment) bool {
	if len(comments) > maxAgentRunComments {
		return false
	}
	for _, comment := range comments {
		if strings.TrimSpace(comment.Body) == "" || len(comment.Body) > maxAgentRunCommentSize || comment.CreatedAt.IsZero() {
			return false
		}
		if comment.FeedbackType != "" && comment.FeedbackType != "attempt-diagnostic" && comment.FeedbackType != "attempt-remediation" {
			return false
		}
		if comment.FeedbackType != "" && (!validHexID(comment.RunID) || comment.Attempt < 1 ||
			!validHexID(comment.ExecutionID) || !validCommitSHA(comment.SourceBaseline) || comment.RequestChanges) {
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
		if comment.FeedbackType == "attempt-diagnostic" {
			prompt.WriteString("Attempt diagnostic: ")
		} else if comment.FeedbackType == "attempt-remediation" {
			prompt.WriteString("Attempt remediation: ")
		} else if comment.RequestChanges {
			prompt.WriteString("Requested changes: ")
		}
		prompt.WriteString(comment.Body)
		prompt.WriteByte('\n')
	}
	return prompt.String()
}

func (store *agentRunStore) canRequestChanges(item agentRun) bool {
	return reviewableAgentRun(item) && store.canDispatchChanges(item)
}

func (store *agentRunStore) canRequestAttemptRemediation(item agentRun) bool {
	if item.Status != "failed" || item.TerminationReason == workerapi.TerminationProviderUnavailable || len(item.AttemptLog) == 0 {
		return false
	}
	attempt := item.AttemptLog[len(item.AttemptLog)-1]
	if attempt.Attempt != item.Attempts || !validHexID(attempt.ExecutionID) || attempt.SourceBaseline == "" ||
		!validCommitSHA(attempt.SourceBaseline) || attempt.FinishedAt == nil || attempt.Status != "failed" ||
		attempt.ResultCommitSHA != "" {
		return false
	}
	return store.canDispatchChanges(item)
}

func (store *agentRunStore) canDispatchChanges(item agentRun) bool {
	if item.implementationAttempts() >= maxAgentRunAttempts || item.Profile == nil ||
		!slices.Contains(item.Profile.Tools, "code.write") {
		return false
	}
	worker, online := store.registry.onlineWorker(item.WorkerID)
	return online && workerRunsProfile(worker, *item.Profile)
}

func reviewableAgentRun(item agentRun) bool {
	if item.CommitSHA == "" || !item.DiffAvailable ||
		(item.Status != "succeeded" && item.Status != "failed" && item.Status != "cancelled") {
		return false
	}
	if item.DiffAttempt == 0 {
		return true
	}
	if item.DiffAttempt > len(item.AttemptLog) {
		return false
	}
	attempt := item.AttemptLog[item.DiffAttempt-1]
	return attempt.Attempt == item.DiffAttempt && attempt.ResultCommitSHA == item.CommitSHA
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
	// Candidate reviews name a committed head and the diff attempt; commitless attempt feedback uses its separate typed
	// provenance below and cannot approve or clear candidate findings.
	var input struct {
		Comment        string  `json:"comment"`
		CommitSHA      *string `json:"commit_sha"`
		DiffAttempt    int     `json:"diff_attempt"`
		FeedbackType   string  `json:"feedback_type"`
		Attempt        int     `json:"attempt"`
		ExecutionID    string  `json:"execution_id"`
		SourceBaseline string  `json:"source_baseline"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Comment = strings.TrimSpace(input.Comment)
	if input.Comment == "" || len(input.Comment) > maxAgentRunCommentSize {
		http.Error(w, "review comment is invalid", http.StatusBadRequest)
		return
	}
	if input.FeedbackType != "" {
		want := "attempt-diagnostic"
		if requestChanges {
			want = "attempt-remediation"
		}
		if input.FeedbackType != want || input.CommitSHA != nil || input.DiffAttempt != 0 || input.Attempt < 1 ||
			!validHexID(input.ExecutionID) || input.SourceBaseline == "" || !validCommitSHA(input.SourceBaseline) {
			http.Error(w, "attempt feedback identity is invalid; reload the run and review the current attempt", http.StatusBadRequest)
			return
		}
		feedback := &attemptReviewFeedback{Type: input.FeedbackType, Attempt: input.Attempt,
			ExecutionID: input.ExecutionID, SourceBaseline: input.SourceBaseline}
		item, status, message := store.recordReview(accessFor(r), runID, "", nil, feedback,
			input.Comment, requestChanges, true)
		if status != 0 {
			http.Error(w, message, status)
			return
		}
		writeJSON(w, http.StatusOK, publicAgentRun(item))
		return
	}
	if input.CommitSHA == nil || input.DiffAttempt < 1 {
		http.Error(w, "the review does not name the reviewed candidate (commit_sha and diff_attempt); "+
			"reload the dashboard and review the current diff", http.StatusBadRequest)
		return
	}
	if !validCommitSHA(*input.CommitSHA) {
		http.Error(w, "the reviewed commit_sha is not a full commit id; reload the dashboard and review the current diff",
			http.StatusBadRequest)
		return
	}
	candidate := &reviewedCandidate{head: *input.CommitSHA, attempt: input.DiffAttempt}
	item, status, message := store.recordReview(accessFor(r), runID, "", candidate, nil,
		input.Comment, requestChanges, true)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	writeJSON(w, http.StatusOK, publicAgentRun(item))
}

type attemptReviewFeedback struct {
	Type           string
	Attempt        int
	ExecutionID    string
	SourceBaseline string
}

func (feedback attemptReviewFeedback) matches(runID string, item agentRun) bool {
	if feedback.SourceBaseline == "" || !validCommitSHA(feedback.SourceBaseline) || item.ID != runID ||
		item.Status != "failed" || item.Attempts != feedback.Attempt ||
		item.TerminationReason == workerapi.TerminationProviderUnavailable || len(item.AttemptLog) == 0 {
		return false
	}
	attempt := item.AttemptLog[len(item.AttemptLog)-1]
	return attempt.Attempt == feedback.Attempt && attempt.FinishedAt != nil && attempt.Status == "failed" &&
		attempt.ResultCommitSHA == "" && attempt.ExecutionID != "" && attempt.ExecutionID == feedback.ExecutionID &&
		attempt.SourceBaseline == feedback.SourceBaseline &&
		(feedback.Type == "attempt-remediation" || feedback.Type == "attempt-diagnostic")
}

// recordReview stores feedback on a finished run. A change request queues another pass only when the
// caller may dispatch work to the run's worker; feedback alone never starts work on someone's machine.
// A non-nil reviewed is the candidate the feedback was written against; the run accepts it only while that is still
// its candidate, so feedback never lands on, or requeues, a candidate nobody reviewed (#1060, #1107).
func (store *agentRunStore) recordReview(
	access requestAccess, runID, projectID string, reviewed *reviewedCandidate, feedback *attemptReviewFeedback, comment string,
	requestChanges, requireQueue bool,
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
		if reviewed != nil && !reviewed.matches(*item) {
			return http.StatusConflict, "the agent run's candidate is not the reviewed head; feedback was not applied"
		}
		if feedback != nil && !feedback.matches(runID, *item) {
			return http.StatusConflict, "the failed attempt has changed; attempt feedback was not applied"
		}
		if held != "" && requestChanges && requireQueue {
			return http.StatusConflict, held
		}
		return store.recordReviewLocked(item, access, feedback, comment, requestChanges, requireQueue)
	})
	if status == http.StatusInternalServerError {
		return agentRun{}, status, "could not persist agent run review"
	}
	return updated, status, message
}

// reviewedCandidate is the committed run candidate a reviewer saw, bound to the diff attempt that was displayed.
type reviewedCandidate struct {
	head    string
	attempt int
}

func (candidate reviewedCandidate) matches(item agentRun) bool {
	return strings.EqualFold(item.CommitSHA, candidate.head) &&
		(candidate.attempt == 0 || item.DiffAttempt == candidate.attempt)
}

// recordReviewLocked changes a run's review state while its store lock is held.
func (store *agentRunStore) recordReviewLocked(
	item *agentRun, access requestAccess, feedback *attemptReviewFeedback, comment string, requestChanges, requireQueue bool,
) (int, string) {
	if feedback == nil && !reviewableAgentRun(*item) ||
		feedback != nil && !feedback.matches(item.ID, *item) {
		return http.StatusConflict, "only completed agent runs can be reviewed"
	}
	if requestChanges && item.Publishing {
		return http.StatusConflict, "pull request publication is in progress"
	}
	if len(item.ReviewComments) >= maxAgentRunComments {
		return http.StatusConflict, "agent run review history is full"
	}
	canQueue := false
	if requestChanges && access.mayDispatchTo(item.WorkerID) {
		if feedback == nil {
			canQueue = store.canRequestChanges(*item)
		} else if feedback.Type == "attempt-remediation" {
			canQueue = store.canRequestAttemptRemediation(*item)
		}
	}
	if requestChanges && !canQueue && requireQueue {
		return http.StatusConflict, "agent run cannot accept another code-change pass"
	}
	if canQueue && item.GraphID != "" && store.graphPublicationAttemptActiveLocked(item.GraphID) {
		return http.StatusConflict, "a reviewed WorkGraph candidate is being published; retry the change request afterward"
	}
	entry := agentRunComment{Body: comment, RequestChanges: requestChanges && feedback == nil, CreatedAt: time.Now().UTC()}
	if feedback != nil {
		entry.FeedbackType, entry.RunID, entry.Attempt = feedback.Type, item.ID, feedback.Attempt
		entry.ExecutionID, entry.SourceBaseline = feedback.ExecutionID, feedback.SourceBaseline
	}
	item.ReviewComments = append(item.ReviewComments, entry)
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
