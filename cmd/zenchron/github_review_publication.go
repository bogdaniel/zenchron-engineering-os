package main

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// legacyEngineeringBinding names a review or merge through the engineering identity while its own role is not
// configured. It keeps existing installations working, is shown in every response and audit record, and never approves.
const legacyEngineeringBinding = "engineering (legacy)"

// gitHubBinding is the GitHub identity an operation is performed as, decided from configuration and never on failure.
type gitHubBinding struct {
	role   string
	client gitHubClient
}

func (binding gitHubBinding) legacy() bool { return binding.role == legacyEngineeringBinding }

// bindingFor is role's identity whenever any of its settings exists, so a broken identity refuses instead of acting as
// engineering; only an unconfigured role uses the legacy engineering binding.
func (registry *workerRegistry) bindingFor(role gitHubRole) gitHubBinding {
	if client := registry.gitHubFor(role); role != gitHubRoleEngineering && client.appAuth != nil {
		return gitHubBinding{role: string(role), client: client}
	}
	return gitHubBinding{role: legacyEngineeringBinding, client: registry.github}
}

type reviewPublication struct {
	owner, repository string
	number            int
	body, event, head string
	operator          string
	binding           gitHubBinding
	audit             gitHubActionAudit
	// publishAs is the event sent to GitHub: the requested event, or COMMENT for an approval the identity cannot give,
	// with approvalRequirement naming the approval still needed.
	publishAs, approvalRequirement string
	// operationID names this decision's intent in the audit (github_review_intents.go).
	operationID string
	// reviewIDs are the ids GitHub gave the published review; empty when it published none or they are unreadable.
	reviewIDs []int64
}

// legacyApprovalRequirement is the approval still needed after the legacy binding published an APPROVE as a COMMENT.
const legacyApprovalRequirement = "approval by the configured review GitHub App is still required"

// reviewPublicationResult answers a review publication. Status is submitted, or already_published when the same
// decision was already on GitHub and nothing was sent or recorded again.
type reviewPublicationResult struct {
	Status              string            `json:"status"`
	HeadSHA             string            `json:"head_sha"`
	PublishedAs         string            `json:"published_as"`
	PublishedBy         gitHubActionActor `json:"published_by"`
	ApprovalRequirement string            `json:"approval_requirement,omitempty"`
	AgentRunLinked      bool              `json:"agent_run_linked"`
	AgentRunQueued      bool              `json:"agent_run_queued"`
	FeedbackSyncError   string            `json:"feedback_sync_error,omitempty"`
}

func (registry *workerRegistry) reviewGitHubPullRequest(w http.ResponseWriter, r *http.Request) {
	if !localOrAuthorizedClient(r) {
		http.Error(w, "GitHub reviews are available only from a local client", http.StatusForbidden)
		return
	}
	owner, repository, ok := registry.projectRepository(w, r)
	if !ok {
		return
	}
	review, ok := parseReviewPublication(w, r)
	if !ok {
		return
	}
	review.owner, review.repository, review.binding = owner, repository, registry.bindingFor(gitHubRoleReview)
	review.audit = review.binding.audit(review.operator, "pull_request_review:"+review.event, owner+"/"+repository,
		review.number, review.head)
	review.audit.Authorization = "signed-in operator session; exact reviewed head"
	if review.operator == "" {
		review.audit.Authorization = "no operator session; exact reviewed head"
	}
	// Only an approval needs to know who approves, for the producer/reviewer conflict check; comments and change
	// requests without a session keep working as before identities were bound, and are audited without an actor.
	if review.operator == "" && review.event == "APPROVE" {
		registry.refuseGitHubAction(w, &review.audit, http.StatusForbidden, "sign in with GitHub before approving a review")
		return
	}
	if !review.binding.client.authConfigured() {
		registry.refuseGitHubAction(w, &review.audit, http.StatusServiceUnavailable,
			"the "+review.binding.role+" GitHub identity is not configured; review was not submitted")
		return
	}
	registry.publishReview(w, r, &review)
}

// parseReviewPublication reads the review request; it answers malformed input itself.
func parseReviewPublication(w http.ResponseWriter, r *http.Request) (reviewPublication, bool) {
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil || number < 1 {
		http.Error(w, "pull request number is invalid", http.StatusBadRequest)
		return reviewPublication{}, false
	}
	var input struct {
		Body    string `json:"body"`
		Event   string `json:"event"`
		HeadSHA string `json:"head_sha"`
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		http.Error(w, "review request must use application/json", http.StatusUnsupportedMediaType)
		return reviewPublication{}, false
	}
	if !decodeJSONBody(w, r, &input) {
		return reviewPublication{}, false
	}
	input.Body = strings.TrimSpace(input.Body)
	if input.Body == "" || len(input.Body) > 1000 {
		http.Error(w, "review body must be between 1 and 1000 bytes", http.StatusBadRequest)
		return reviewPublication{}, false
	}
	if input.Event != "COMMENT" && input.Event != "REQUEST_CHANGES" && input.Event != "APPROVE" {
		http.Error(w, "review event must be COMMENT, REQUEST_CHANGES or APPROVE", http.StatusBadRequest)
		return reviewPublication{}, false
	}
	input.HeadSHA = strings.ToLower(strings.TrimSpace(input.HeadSHA))
	if !fullGitSHA(input.HeadSHA) {
		http.Error(w, "head_sha must be the full reviewed pull request head SHA; reload the dashboard and review again",
			http.StatusBadRequest)
		return reviewPublication{}, false
	}
	return reviewPublication{number: number, body: input.Body, event: input.Event, publishAs: input.Event,
		head: input.HeadSHA, operator: accessFor(r).user}, true
}

// publishReview checks the bound identity, the exact head and every producer/reviewer conflict, then publishes once
// through the bound identity. Nothing is ever sent through another identity. The actor is required for every binding,
// legacy included, since a review whose author is unknown could not be matched on GitHub after an unknown outcome.
func (registry *workerRegistry) publishReview(w http.ResponseWriter, r *http.Request, review *reviewPublication) {
	client := review.binding.client
	actor, err := client.actorLogin(r.Context())
	if err != nil || actor == "" {
		registry.refuseGitHubAction(w, &review.audit, http.StatusServiceUnavailable,
			"the "+review.binding.role+" GitHub identity is unavailable; nothing was published through another identity")
		return
	}
	review.audit.ActorLogin = actor
	unlock, err := registry.lockReviewPublication(r.Context())
	if err != nil {
		registry.refuseGitHubAction(w, &review.audit, http.StatusServiceUnavailable,
			"another review publication is still in progress; nothing was published, submit again")
		return
	}
	defer unlock()
	// The head is read under the lock, so a publication that waited never posts on a head that moved meanwhile.
	pull, err := client.pullRequest(r.Context(), review.owner, review.repository, review.number)
	if err != nil {
		review.audit.Outcome, review.audit.Reason = gitHubActionFailed, "pull request details are unavailable"
		registry.auditOrLog(review.audit)
		http.Error(w, "GitHub pull request details are unavailable; review was not submitted", http.StatusBadGateway)
		return
	}
	if !strings.EqualFold(pull.Head.SHA, review.head) {
		registry.refuseGitHubAction(w, &review.audit, http.StatusConflict,
			"pull request head changed; refresh and review the current revision; review was not submitted")
		return
	}
	run, err := registry.reviewedRun(review.owner, review.repository, pull.Number)
	if err != nil {
		registry.refuseGitHubAction(w, &review.audit, http.StatusServiceUnavailable,
			"the published run attribution is unavailable; review was not submitted")
		return
	}
	if status, conflict := registry.reviewConflict(r.Context(), review, actor, pull, run); conflict != "" {
		registry.refuseGitHubAction(w, &review.audit, status, conflict)
		return
	}
	if review.event == "APPROVE" && review.binding.legacy() {
		review.publishAs, review.approvalRequirement = "COMMENT", legacyApprovalRequirement
		review.audit.Reason = "published as COMMENT: " + legacyApprovalRequirement
	}
	if !registry.prepareReviewIntent(w, r, review, pull, run) {
		return
	}
	publishedAs, ok := registry.submitBoundReview(w, r, review, pull)
	if !ok {
		return
	}
	registry.answerPublishedReview(w, r, review, run, publishedAs, actor)
}

// reviewedRun is the run that published the pull request, if Zenchron published it.
func (registry *workerRegistry) reviewedRun(owner, repository string, number int) (*agentRun, error) {
	if registry.runs == nil {
		return nil, nil
	}
	runID, found := registry.runs.findByPullRequest("github.com/"+owner+"/"+repository, number)
	if found {
		run, exists := registry.runs.get(runID)
		if exists {
			return &run, nil
		}
	}
	run, found, err := registry.runs.archivedRunForPullRequest("github.com/"+owner+"/"+repository, number)
	if err != nil || !found {
		return nil, err
	}
	return &run, nil
}

// reviewConflict names why the bound identity or operator may not review this candidate. A configured review identity
// may not review a pull request it or the engineering identity authored, and is never the engineering identity; an
// operator may not approve a candidate they started or authorized for publication.
func (registry *workerRegistry) reviewConflict(
	ctx context.Context, review *reviewPublication, actor string, pull gitHubPullRequest, run *agentRun,
) (int, string) {
	// A legacy binding publishes an approval as a plain comment, which approves nothing, so only a real approval is checked.
	if review.event == "APPROVE" && !review.binding.legacy() {
		graphProducer, err := registry.workGraphProducedBy(review.owner, review.repository, review.number, review.head, review.operator)
		if err != nil {
			return http.StatusServiceUnavailable, "WorkGraph producer attribution is unavailable; review was not submitted"
		}
		if strings.EqualFold(pull.User.Login, review.operator) || run != nil && producedBy(*run, review.head, review.operator) ||
			graphProducer {
			return http.StatusConflict, "you started or authored this candidate; another person must approve it"
		}
	}
	if review.binding.legacy() {
		return 0, ""
	}
	if strings.EqualFold(actor, pull.User.Login) {
		return http.StatusConflict, "the review GitHub identity authored this pull request and cannot review it"
	}
	if !registry.github.authConfigured() {
		return 0, ""
	}
	engineering, err := registry.github.actorLogin(ctx)
	if err != nil {
		return http.StatusServiceUnavailable,
			"the engineering GitHub identity could not be confirmed distinct from the review identity; review was not submitted"
	}
	if strings.EqualFold(engineering, actor) {
		return http.StatusConflict, "the review and engineering GitHub identities are the same account; review was not submitted"
	}
	return 0, ""
}

// workGraphProducedBy checks the producer and integration runs of a WorkGraph that published this exact pull request.
// The graph lock precedes its run-store lock, matching the documented lock order.
func (registry *workerRegistry) workGraphProducedBy(owner, repository string, number int, head, operator string) (bool, error) {
	if registry.runs == nil || registry.runs.graphs == nil {
		return false, nil
	}
	graphs := registry.runs.graphs
	graphs.mu.Lock()
	defer graphs.mu.Unlock()

	matches, err := graphs.graphsLocked(func(entry archivedGraph) bool {
		if !sameRepository(entry.Repository, "github.com/"+owner+"/"+repository) {
			return false
		}
		return slices.ContainsFunc(entry.PullRequestURLs, func(value string) bool {
			foundNumber, ok := reportPullRequestNumber(value, owner, repository)
			return ok && foundNumber == number
		})
	})
	if err != nil {
		return false, err
	}
	for _, graph := range matches {
		if !slices.ContainsFunc(graph.Units, func(unit workUnit) bool {
			if unit.Kind != unitIntegrate || unit.Candidate != head {
				return false
			}
			foundNumber, ok := reportPullRequestNumber(unit.PullRequestURL, owner, repository)
			return ok && foundNumber == number
		}) {
			continue
		}
		if graph.CreatedBy == "" {
			return false, fmt.Errorf("WorkGraph %s has no attributable creator", graph.ID)
		}
		if strings.EqualFold(graph.CreatedBy, operator) {
			return true, nil
		}
		runs := registry.runs.unitRuns(graph.ID)
		for _, unit := range graph.Units {
			if unit.Kind != unitProduce && unit.Kind != unitIntegrate {
				continue
			}
			if len(unit.RunIDs) == 0 {
				return false, fmt.Errorf("WorkGraph %s unit %s has no run lineage", graph.ID, unit.Key)
			}
			for _, runID := range unit.RunIDs {
				run, found := runs[runID]
				if !found {
					return false, fmt.Errorf("WorkGraph %s unit %s run %s is unavailable", graph.ID, unit.Key, runID)
				}
				if producedBy(run, head, operator) {
					return true, nil
				}
			}
			// A unit that admits an earlier candidate (#723) continues that run's work, so whoever started or authorized
			// the admitted run produced this candidate too, however many admissions ago.
			if unit.FromRun != "" {
				admitted, err := registry.admittedLineageProducedBy(graphs, unit.FromRun, head, operator)
				if err != nil || admitted {
					return admitted, err
				}
			}
		}
	}
	return false, nil
}

// maxAdmissionDepth bounds how many admitted runs deep a candidate's lineage is followed; a longer chain fails closed.
const maxAdmissionDepth = 16

// admittedLineageProducedBy follows an admitted run back through the WorkGraphs that admitted it. The graph lock is held,
// then the run store's, as everywhere else. A run or graph that cannot be read is an error, never "not produced by".
// ponytail: only produce units record an admission, and a run admitted into no WorkGraph ends the chain.
func (registry *workerRegistry) admittedLineageProducedBy(
	graphs *workGraphStore, runID, head, operator string,
) (bool, error) {
	for range maxAdmissionDepth {
		source, found, err := registry.runs.anyRun(runID)
		if err != nil {
			return false, err
		}
		if !found {
			return false, fmt.Errorf("admitted run %s is unavailable", shortCommit(runID))
		}
		if producedBy(source, head, operator) {
			return true, nil
		}
		if source.GraphID == "" {
			return false, nil
		}
		graph, _, err := graphs.graphLocked(source.GraphID)
		if err != nil {
			return false, err
		}
		if graph == nil {
			return false, fmt.Errorf("WorkGraph %s of admitted run %s is unavailable", source.GraphID, shortCommit(runID))
		}
		if strings.EqualFold(graph.CreatedBy, operator) {
			return true, nil
		}
		next := ""
		for _, unit := range graph.Units {
			if unit.Kind == unitProduce && unit.FromRun != "" && slices.Contains(unit.RunIDs, source.ID) {
				next = unit.FromRun
			}
		}
		if next == "" {
			return false, nil
		}
		runID = next
	}
	return false, fmt.Errorf("admitted lineage is deeper than %d runs", maxAdmissionDepth)
}

// producedBy reports whether operator started run or authorized publishing its candidate head.
func producedBy(run agentRun, head, operator string) bool {
	if strings.EqualFold(run.CreatedBy, operator) {
		return true
	}
	return slices.ContainsFunc(run.PublicationAuthorizations, func(authorization publicationAuthorization) bool {
		return strings.EqualFold(authorization.CommitSHA, head) &&
			(strings.EqualFold(authorization.By, operator) || strings.EqualFold(authorization.DelegatedBy, operator))
	})
}

// submitBoundReview publishes the review with its operation marker. An answered 4xx is failed and audited; a timeout, a
// lost connection or a 5xx may follow a review GitHub created, so it stays unknown and is reconciled before any retry.
// Only the legacy binding records a change request on its own pull request as a comment, as GitHub requires; a
// configured review identity never reaches that case. A success is audited by answerPublishedReview.
func (registry *workerRegistry) submitBoundReview(
	w http.ResponseWriter, r *http.Request, review *reviewPublication, pull gitHubPullRequest,
) (string, bool) {
	client, publishedAs := review.binding.client, review.publishAs
	body := review.body + "\n\n" + reviewOperationMarker(review.operationID)
	objectID, err := client.submitPullRequestReview(r.Context(), review.owner, review.repository, review.number,
		review.head, body, publishedAs)
	if errors.Is(err, errGitHubUnprocessableEntity) && publishedAs == "REQUEST_CHANGES" && review.binding.legacy() &&
		client.authoredBy(r.Context(), pull) {
		review.audit.Reason = "GitHub refuses change requests from the pull request author; recorded as a comment"
		publishedAs = "COMMENT"
		objectID, err = client.submitPullRequestReview(r.Context(), review.owner, review.repository, review.number,
			review.head, body, publishedAs)
	}
	review.audit.Operation, review.audit.ObjectID = "pull_request_review:"+publishedAs, objectID
	var answered gitHubHTTPError
	switch {
	case errors.Is(err, errGitHubUnprocessableEntity):
		review.audit.Outcome = gitHubActionFailed
		registry.auditOrLog(review.audit)
		http.Error(w, "GitHub rejected this review (HTTP 422); check the pull request state and reviewer permissions",
			http.StatusBadGateway)
		return "", false
	case errors.As(err, &answered) && answered.statusCode < http.StatusInternalServerError:
		review.audit.Outcome = gitHubActionFailed
		registry.auditOrLog(review.audit)
		http.Error(w, "GitHub could not submit this review; verify token permissions and provider access", http.StatusBadGateway)
		return "", false
	case err != nil:
		review.audit.Outcome = gitHubActionUnknown
		registry.auditOrLog(review.audit)
		http.Error(w, "GitHub did not confirm this review, so it may or may not be published. Submit it again in a minute: "+
			"GitHub is checked first and it is never published twice", http.StatusBadGateway)
		return "", false
	}
	review.audit.Outcome = gitHubActionSucceeded
	review.reviewIDs = registry.publishedReviewIDs(r.Context(), review, objectID)
	return publishedAs, true
}

// publishedReviewIDs are the ids of the review just published: GitHub's answer or, when that is unreadable, the reviews
// one listing matches to this intent. When neither is readable the receipt says so and the ids stay empty.
func (registry *workerRegistry) publishedReviewIDs(ctx context.Context, review *reviewPublication, objectID string) []int64 {
	if id, err := strconv.ParseInt(objectID, 10, 64); err == nil && id > 0 {
		return []int64{id}
	}
	ctx, cancel := context.WithTimeout(ctx, reviewListingBudget)
	defer cancel()
	reviews, err := review.binding.client.pullRequestReviews(ctx, review.owner, review.repository, review.number)
	matches := matchingReviews(review.audit, reviews)
	if err != nil || len(matches) == 0 {
		review.audit.Reason = strings.TrimPrefix(review.audit.Reason+"; GitHub accepted the review but its id is unreadable", "; ")
		return nil
	}
	review.audit.ObjectID = strconv.FormatInt(matches[0].ID, 10)
	return reviewIDs(matches)
}

// answerPublishedReview links the published review to the run that produced the pull request, writes its receipt and
// answers. The receipt follows the recording: after a crash in between, the intent is still unknown, and reconciling it
// records nothing twice, since recording is idempotent by review id.
func (registry *workerRegistry) answerPublishedReview(
	w http.ResponseWriter, r *http.Request, review *reviewPublication, run *agentRun, publishedAs, actor string,
) {
	result := reviewPublicationResult{Status: "submitted", HeadSHA: review.head, PublishedAs: publishedAs,
		PublishedBy: gitHubActionActor{review.binding.role, actor}, ApprovalRequirement: review.approvalRequirement}
	writeReceipt := run == nil
	if run != nil {
		// #232: approval text is recorded on the run, never as a change request. #68 D1: the published ids are
		// remembered in the same update as the recorded comment; when recording fails, the echo or a sync still brings
		// the review to the run.
		// ponytail: under a personal token an echo handled before this update lands is admitted once, attributed to the
		// token's owner, and this recording then skips it as imported; refusing that echo by correlating it with the
		// unresolved intent (actor, head, marker) is not built.
		updated, status, message := registry.runs.recordReview(
			accessFor(r), run.ID, r.PathValue("id"), review.head, review.body, review.event == "REQUEST_CHANGES", false,
			review.reviewIDs,
		)
		if status == 0 {
			result.AgentRunLinked = true
			result.AgentRunQueued = updated.Status == "queued"
		} else if status != http.StatusNotFound {
			result.FeedbackSyncError = message
		} else {
			writeReceipt = true
		}
	}
	if writeReceipt || result.AgentRunLinked {
		registry.auditOrLog(review.audit)
	}
	writeJSON(w, http.StatusOK, result)
}

// answerAlreadyPublished answers a decision whose intent already succeeded: nothing is sent or recorded again.
func answerAlreadyPublished(w http.ResponseWriter, review *reviewPublication, published reviewIntent) {
	writeJSON(w, http.StatusOK, reviewPublicationResult{Status: "already_published", HeadSHA: review.head,
		PublishedAs: strings.TrimPrefix(published.latest.Operation, "pull_request_review:"), PublishedBy: gitHubActionActor{review.binding.role, review.audit.ActorLogin},
		ApprovalRequirement: review.approvalRequirement})
}

// publishedReview reports whether Zenchron published the GitHub review id on this run's pull request (#68 D1). Such a
// review is the operator's own feedback, already recorded from the dashboard; its echo is never feedback again.
func (run agentRun) publishedReview(id int64) bool {
	return slices.Contains(run.PublishedReviewIDs, id)
}

// rememberPublishedReview records a change request Zenchron published on the run's pull request; the run's store lock
// is held. ponytail: keeps the newest maxRunReviews ids, so a run's 21st own change request evicts the first, which a
// later non-graph sync could import; the run's feedback history (maxAgentRunComments) is normally full long before that.
func (item *agentRun) rememberPublishedReview(id int64) {
	if item.publishedReview(id) {
		return
	}
	item.PublishedReviewIDs = append(slices.Clone(item.PublishedReviewIDs), id)
	if len(item.PublishedReviewIDs) > maxRunReviews {
		item.PublishedReviewIDs = item.PublishedReviewIDs[len(item.PublishedReviewIDs)-maxRunReviews:]
	}
}

// validPublishedReviewIDs bounds the persisted ids: positive, distinct and at most maxRunReviews.
func validPublishedReviewIDs(ids []int64) bool {
	if len(ids) > maxRunReviews {
		return false
	}
	for index, id := range ids {
		if id < 1 || slices.Contains(ids[:index], id) {
			return false
		}
	}
	return true
}
