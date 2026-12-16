package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Review publication intents (#1017 B03). The GitHub action audit is the outbox of operator review publications: the
// unknown record written before the POST is the intent and carries operation_id, and the next record with that
// operation_id is its receipt. An intent whose latest record is still unknown is reconciled against the pull request's
// GitHub reviews before anything else is published on that pull request, so one intent is never published twice.

const reviewOperationMarkerPrefix = "<!-- zenchron-operation: "

// reviewIntentSettleAfter is how long an unknown intent without a matching review stays unknown: well past the GitHub
// client's timeout, so a POST still in flight, or a review GitHub has not listed yet, is never taken for one that
// never landed.
const reviewIntentSettleAfter = time.Minute

// reviewPublicationWait bounds how long a publication or sync waits for another publication to finish, and
// reviewListingBudget how long one reconciliation listing of the pull request's reviews may take.
const (
	reviewPublicationWait = 30 * time.Second
	reviewListingBudget   = 30 * time.Second
)

// reviewOperationID identifies one publication decision: the same requested event and text by the same operator through
// the same GitHub account on the same exact head. It uses the requested event, so a COMMENT fallback or an approval
// published as a COMMENT stays the same decision. Only identifiers are case-folded, never the text.
func reviewOperationID(repository string, number int, head, actorLogin, operator, event, body string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{strings.ToLower(repository), strconv.Itoa(number),
		strings.ToLower(head), strings.ToLower(actorLogin), strings.ToLower(operator), event, body}, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// reviewOperationMarker ends a published review's body, after a blank line. It only helps correlate a review GitHub says
// the intent's actor wrote on the intent's head; it never identifies a review on its own.
func reviewOperationMarker(operationID string) string {
	return reviewOperationMarkerPrefix + operationID + " -->"
}

// withoutReviewOperationMarker is a review body read back from GitHub without Zenchron's correlation marker.
func withoutReviewOperationMarker(body string) string {
	index := strings.LastIndex(body, reviewOperationMarkerPrefix)
	if index < 0 {
		return body
	}
	return strings.TrimSpace(body[:index])
}

// reviewIntent is one publication attempt: the record written before its POST and its latest record.
type reviewIntent struct {
	intent, latest gitHubActionAudit
}

func (intent reviewIntent) unresolved() bool { return intent.latest.Outcome == gitHubActionUnknown }

// matchingReviews are the reviews GitHub says the intent's actor wrote on the intent's exact head and whose body carries
// the intent's marker. The marker alone never matches.
func matchingReviews(intent gitHubActionAudit, reviews []gitHubReview) []gitHubReview {
	marker := reviewOperationMarker(intent.OperationID)
	var matches []gitHubReview
	for _, review := range reviews {
		if intent.ActorLogin != "" && strings.EqualFold(review.User.Login, intent.ActorLogin) &&
			strings.EqualFold(review.CommitID, intent.CandidateSHA) && strings.Contains(review.Body, marker) {
			matches = append(matches, review)
		}
	}
	return matches
}

// loadReviewIntents reads the publication intents on one pull request from the audit, oldest first. A malformed
// complete record is an error, so nothing is published over an audit that cannot be trusted; the text after the last
// newline is a record a crash left unfinished, which was never acted on.
// ponytail: reads the whole audit per publication, fine below tens of MB; index by operation_id or rotate if it grows.
func (registry *workerRegistry) loadReviewIntents(repository string, number int) ([]reviewIntent, error) {
	registry.actionAuditMu.Lock()
	contents, err := os.ReadFile(registry.actionAuditPath)
	registry.actionAuditMu.Unlock()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(contents), "\n")
	var intents []reviewIntent
	positions := map[string]int{}
	for index, line := range lines[:len(lines)-1] {
		var record gitHubActionAudit
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return nil, fmt.Errorf("record %d of %s is malformed: %w", index+1, registry.actionAuditPath, err)
		}
		if record.OperationID == "" || record.Number != number || !strings.EqualFold(record.Repository, repository) {
			continue
		}
		position, known := positions[record.OperationID]
		switch {
		case !known:
			positions[record.OperationID] = len(intents)
			intents = append(intents, reviewIntent{intent: record, latest: record})
		case !intents[position].unresolved() && record.Outcome == gitHubActionUnknown:
			// A new attempt after a resolved one.
			intents[position] = reviewIntent{intent: record, latest: record}
		default:
			intents[position].latest = record
		}
	}
	return intents, nil
}

// lockReviewPublication serializes review publication and reconciliation. It waits at most reviewPublicationWait, or
// until ctx ends, and returns the unlock.
// ponytail: one lock for every pull request, held across GitHub calls that are each bounded (client timeout, listing
// budget); fine at operator rate, lock per pull request if publication becomes automated.
func (registry *workerRegistry) lockReviewPublication(ctx context.Context) (func(), error) {
	timer := time.NewTimer(reviewPublicationWait)
	defer timer.Stop()
	select {
	case registry.reviewPublication <- struct{}{}:
		return func() { <-registry.reviewPublication }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, errors.New("another review publication is still in progress")
	}
}

// settleReviewIntents resolves every unresolved intent with reviews GitHub listed at readAt. A matched intent
// succeeded; it is recorded on run before its receipt is written, so a crash in between records nothing twice (the
// recording is idempotent by review id). An intent with no match is failed only once it was written at least
// reviewIntentSettleAfter before readAt; until then it stays unresolved. It returns the intents' new state and fails
// only when a receipt cannot be written.
func (registry *workerRegistry) settleReviewIntents(
	access requestAccess, projectID string, intents []reviewIntent, reviews []gitHubReview, readAt time.Time,
	currentHead string, run *agentRun,
) ([]reviewIntent, error) {
	for index := range intents {
		intent := &intents[index]
		if !intent.unresolved() {
			continue
		}
		matches := matchingReviews(intent.intent, reviews)
		if len(matches) == 0 && readAt.Sub(intent.intent.Time) < reviewIntentSettleAfter {
			continue
		}
		// ponytail: one listing without a match after reviewIntentSettleAfter is taken as final, so a review GitHub
		// creates or lists later still than that is published a second time by the next submission; re-list before
		// that POST, or keep failed intents reconcilable, if GitHub's lag ever exceeds the window.
		receipt := intent.latest
		receipt.Outcome, receipt.ObjectID = gitHubActionFailed, ""
		receipt.Reason = "not among the pull request's GitHub reviews after the publication timeout; it was not published"
		if !strings.EqualFold(intent.intent.CandidateSHA, currentHead) {
			receipt.Reason += "; the head has changed since, so it is not published on the new head"
		}
		if len(matches) > 0 {
			receipt.Outcome, receipt.ObjectID = gitHubActionSucceeded, strconv.FormatInt(matches[0].ID, 10)
			if event := reviewEvents[matches[0].State]; event != "" {
				receipt.Operation = "pull_request_review:" + event
			}
			receipt.Reason = "reconciled from the pull request's GitHub reviews"
			if len(matches) > 1 {
				receipt.Reason += fmt.Sprintf("; GitHub lists it %d times: %v", len(matches), reviewIDs(matches))
			}
			if err := registry.recordReconciledReview(access, projectID, run, intent.intent, matches, currentHead); err != nil {
				return intents, err
			}
		}
		if err := registry.appendGitHubActionAudit(receipt); err != nil {
			return intents, err
		}
		intent.latest = receipt
	}
	return intents, nil
}

// reviewEvents is the event that publishes each GitHub review state; a dismissed review keeps the intent's event.
var reviewEvents = map[string]string{"COMMENTED": "COMMENT", "CHANGES_REQUESTED": "REQUEST_CHANGES", "APPROVED": "APPROVE"}

func reviewIDs(reviews []gitHubReview) []int64 {
	ids := make([]int64, 0, len(reviews))
	for _, review := range reviews {
		ids = append(ids, review.ID)
	}
	return ids
}

// recordReconciledReview brings a review found on GitHub to the run that produced the pull request. On the current head
// its text is recorded once, with its ids, as answerPublishedReview does. On an earlier head it is never feedback on the
// new head and never queues work; its ids are still remembered, so its echo is never imported as human feedback.
func (registry *workerRegistry) recordReconciledReview(
	access requestAccess, projectID string, run *agentRun, intent gitHubActionAudit, matches []gitHubReview,
	currentHead string,
) error {
	if run == nil || registry.runs == nil {
		return nil
	}
	ids := reviewIDs(matches)
	body := truncateUTF8(withoutReviewOperationMarker(matches[0].Body), maxAgentRunCommentSize)
	remember := func() error {
		if status, message := registry.runs.rememberPublishedReviews(run.ID, ids); status != 0 && status != http.StatusNotFound {
			return fmt.Errorf("reconciled GitHub review %v could not be remembered on run %s: %s", ids, run.ID, message)
		}
		return nil
	}
	if !strings.EqualFold(intent.CandidateSHA, currentHead) || strings.TrimSpace(body) == "" {
		return remember()
	}
	requestChanges := intent.Operation == "pull_request_review:REQUEST_CHANGES"
	_, status, message := registry.runs.recordReview(access, run.ID, projectID, intent.CandidateSHA, body,
		requestChanges, false, ids)
	switch status {
	case 0, http.StatusNotFound:
		return nil
	case http.StatusConflict:
		// The run can never record this review (not completed, history full, publication in progress). Retrying cannot
		// change a domain conflict, and an unsettled intent would fail every sync, so the review is audited as published
		// and only its ids are remembered: its echo is never imported as human feedback.
		return remember()
	}
	return fmt.Errorf("reconciled GitHub review %v could not be recorded on run %s: %s", ids, run.ID, message)
}

// settlePublishedReviews settles the pull request's unresolved intents with the reviews a sync already read, so a
// review published before a crash reaches its run without another submission. Intents are settled against the pull
// request's live head, as a publication settles them, never the head the run last recorded. It never publishes; when
// the publication lock stays busy, or the audit or the pull request is unreadable, the next sync or publication settles
// them instead.
func (registry *workerRegistry) settlePublishedReviews(
	ctx context.Context, access requestAccess, owner, repository string, item agentRun, reviews []gitHubReview,
) []gitHubReview {
	if registry.actionAuditPath == "" {
		return reviews
	}
	unlock, err := registry.lockReviewPublication(ctx)
	if err != nil {
		log.Printf("review publications on %s/%s#%d were not settled: %v", owner, repository, item.PullRequestNumber, err)
		return nil
	}
	defer unlock()
	intents, err := registry.loadReviewIntents(owner+"/"+repository, item.PullRequestNumber)
	if err == nil && slices.ContainsFunc(intents, reviewIntent.unresolved) {
		binding := registry.bindingFor(gitHubRoleReview)
		var pull gitHubPullRequest
		if pull, err = binding.client.pullRequest(ctx, owner, repository, item.PullRequestNumber); err == nil {
			reviews, err = binding.client.pullRequestReviews(ctx, owner, repository, item.PullRequestNumber)
			if err == nil {
				var confirmed gitHubPullRequest
				confirmed, err = binding.client.pullRequest(ctx, owner, repository, item.PullRequestNumber)
				if err == nil && !strings.EqualFold(confirmed.Head.SHA, pull.Head.SHA) {
					err = errors.New("pull request head changed while its reviews were reconciled")
				}
				if err == nil {
					_, err = registry.settleReviewIntents(access, "", intents, reviews, time.Now(), confirmed.Head.SHA, &item)
				}
			}
		}
	}
	if err != nil {
		log.Printf("review publications on %s/%s#%d were not settled: %v", owner, repository, item.PullRequestNumber, err)
		return nil
	}
	return reviews
}

// prepareReviewIntent settles the pull request's earlier unresolved intents, then writes this publication's intent. It
// answers and returns false when nothing may be published: the audit is unreadable, an earlier outcome is still
// unconfirmed, or this decision is already on GitHub.
func (registry *workerRegistry) prepareReviewIntent(
	w http.ResponseWriter, r *http.Request, review *reviewPublication, pull gitHubPullRequest, run *agentRun,
) bool {
	repository := review.owner + "/" + review.repository
	intents, err := registry.loadReviewIntents(repository, review.number)
	if err != nil {
		log.Printf("GitHub action audit is unreadable: %v", err)
		http.Error(w, "the GitHub action audit cannot be read, so earlier publications cannot be checked; nothing was "+
			"published. Repair "+gitHubActionAuditFile+" as docs/features/github-identities.md describes", http.StatusServiceUnavailable)
		return false
	}
	review.operationID = reviewOperationID(repository, review.number, review.head, review.audit.ActorLogin,
		review.operator, review.event, review.body)
	if slices.ContainsFunc(intents, reviewIntent.unresolved) {
		reconciled, ok := registry.reconcileReviewIntents(w, r, review, pull, run, intents)
		if !ok {
			return false
		}
		intents = reconciled
	}
	if index := slices.IndexFunc(intents, func(intent reviewIntent) bool {
		return intent.intent.OperationID == review.operationID && intent.latest.Outcome == gitHubActionSucceeded
	}); index >= 0 {
		answerAlreadyPublished(w, review, intents[index])
		return false
	}
	intent := review.audit
	intent.OperationID, intent.Outcome = review.operationID, gitHubActionUnknown
	if err := registry.appendGitHubActionAudit(intent); err != nil {
		log.Printf("GitHub review could not be audited before publication: %v", err)
		http.Error(w, "the GitHub action audit is unavailable; review was not submitted", http.StatusServiceUnavailable)
		return false
	}
	review.audit = intent
	return true
}

// reconcileReviewIntents reads the pull request's reviews once and settles the unresolved intents with them. It answers
// and returns false when GitHub cannot be read, a receipt cannot be written, or an intent stays unconfirmed.
func (registry *workerRegistry) reconcileReviewIntents(
	w http.ResponseWriter, r *http.Request, review *reviewPublication, pull gitHubPullRequest, run *agentRun,
	intents []reviewIntent,
) ([]reviewIntent, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), reviewListingBudget)
	defer cancel()
	readAt := time.Now()
	reviews, err := review.binding.client.pullRequestReviews(ctx, review.owner, review.repository, review.number)
	if err != nil {
		registry.refuseGitHubAction(w, &review.audit, http.StatusBadGateway, "an earlier review publication on this pull "+
			"request is not confirmed and GitHub's reviews could not be read to check it; nothing was published")
		return nil, false
	}
	intents, err = registry.settleReviewIntents(accessFor(r), r.PathValue("id"), intents, reviews, readAt, pull.Head.SHA, run)
	if err != nil {
		log.Printf("GitHub review publication could not be settled: %v", err)
		http.Error(w, "the GitHub action audit is unavailable; nothing was published", http.StatusServiceUnavailable)
		return nil, false
	}
	if slices.ContainsFunc(intents, reviewIntent.unresolved) {
		registry.refuseGitHubAction(w, &review.audit, http.StatusConflict, "an earlier review publication on this pull "+
			"request is not confirmed on GitHub yet; nothing was published. Submit again in a minute: GitHub is checked first")
		return nil, false
	}
	return intents, true
}
