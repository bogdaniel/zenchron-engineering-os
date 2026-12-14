package main

import (
	"context"
	"errors"
	"log"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// legacyEngineeringBinding names review publication through the engineering identity while no review identity is
// configured. It keeps existing installations working, is shown in every response and audit record, and never approves.
const legacyEngineeringBinding = "engineering (legacy)"

// reviewBinding is the GitHub identity a review is published as, decided from configuration and never on failure.
type reviewBinding struct {
	role   string
	client gitHubClient
}

func (binding reviewBinding) legacy() bool { return binding.role == legacyEngineeringBinding }

// reviewBinding is the review identity whenever any review setting exists, so a broken review identity refuses
// instead of publishing as engineering; only an unconfigured review role uses the legacy engineering binding.
func (registry *workerRegistry) reviewBinding() reviewBinding {
	if registry.githubReview.appAuth != nil {
		return reviewBinding{role: string(gitHubRoleReview), client: registry.githubReview}
	}
	return reviewBinding{role: legacyEngineeringBinding, client: registry.github}
}

type reviewPublication struct {
	owner, repository string
	number            int
	body, event, head string
	operator          string
	binding           reviewBinding
	audit             gitHubActionAudit
}

// refuse answers status, and audits the refusal; a refusal that cannot be audited is still refused.
func (registry *workerRegistry) refuseReview(w http.ResponseWriter, review *reviewPublication, status int, message string) {
	review.audit.Outcome, review.audit.Reason = gitHubActionRefused, message
	if err := registry.appendGitHubActionAudit(review.audit); err != nil {
		log.Printf("GitHub review refusal could not be audited: %v", err)
	}
	http.Error(w, message, status)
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
	review.owner, review.repository, review.binding = owner, repository, registry.reviewBinding()
	review.audit = gitHubActionAudit{Actor: review.operator, Role: review.binding.role, Operation: "pull_request_review:" +
		review.event, Repository: owner + "/" + repository, Number: review.number, CandidateSHA: review.head,
		Authorization: "signed-in operator session; exact reviewed head"}
	if auth := review.binding.client.appAuth; auth != nil && review.binding.client.token == "" {
		review.audit.AppID, review.audit.InstallationID = canonicalGitHubID(auth.appID), canonicalGitHubID(auth.installationID)
	}
	// An agent or any other process reaching the loopback port has no operator session, so it cannot publish.
	if review.operator == "" {
		registry.refuseReview(w, &review, http.StatusForbidden, "sign in with GitHub before publishing a review")
		return
	}
	if review.event == "APPROVE" && review.binding.legacy() {
		registry.refuseReview(w, &review, http.StatusConflict,
			"APPROVE is published only through a configured review GitHub App; configure the review identity first")
		return
	}
	if !review.binding.client.authConfigured() {
		registry.refuseReview(w, &review, http.StatusServiceUnavailable,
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
	return reviewPublication{number: number, body: input.Body, event: input.Event, head: input.HeadSHA,
		operator: accessFor(r).user}, true
}

// publishReview checks the bound identity, the exact head and every producer/reviewer conflict, then publishes once
// through the bound identity. Nothing is ever sent through another identity.
func (registry *workerRegistry) publishReview(w http.ResponseWriter, r *http.Request, review *reviewPublication) {
	client := review.binding.client
	actor, err := client.actorLogin(r.Context())
	if err != nil && !review.binding.legacy() {
		registry.refuseReview(w, review, http.StatusServiceUnavailable,
			"the review GitHub identity is unavailable; nothing was published through another identity")
		return
	}
	review.audit.ActorLogin = actor
	pull, err := client.pullRequest(r.Context(), review.owner, review.repository, review.number)
	if err != nil {
		review.audit.Outcome, review.audit.Reason = gitHubActionFailed, "pull request details are unavailable"
		registry.auditOrLog(review.audit)
		http.Error(w, "GitHub pull request details are unavailable; review was not submitted", http.StatusBadGateway)
		return
	}
	if !strings.EqualFold(pull.Head.SHA, review.head) {
		registry.refuseReview(w, review, http.StatusConflict,
			"pull request head changed; refresh and review the current revision; review was not submitted")
		return
	}
	run := registry.reviewedRun(review.owner, review.repository, pull.Number)
	if status, conflict := registry.reviewConflict(r.Context(), review, actor, pull, run); conflict != "" {
		registry.refuseReview(w, review, status, conflict)
		return
	}
	review.audit.Outcome = gitHubActionUnknown
	if err := registry.appendGitHubActionAudit(review.audit); err != nil {
		log.Printf("GitHub review could not be audited before publication: %v", err)
		http.Error(w, "the GitHub action audit is unavailable; review was not submitted", http.StatusServiceUnavailable)
		return
	}
	publishedAs, ok := registry.submitBoundReview(w, r, review, pull)
	if !ok {
		return
	}
	registry.answerPublishedReview(w, r, review, run, publishedAs, actor)
}

// reviewedRun is the run that published the pull request, if Zenchron published it.
func (registry *workerRegistry) reviewedRun(owner, repository string, number int) *agentRun {
	if registry.runs == nil {
		return nil
	}
	runID, found := registry.runs.findByPullRequest("github.com/"+owner+"/"+repository, number)
	if !found {
		return nil
	}
	run, found := registry.runs.get(runID)
	if !found {
		return nil
	}
	return &run
}

// reviewConflict names why the bound identity or operator may not review this candidate. A configured review identity
// may not review a pull request it or the engineering identity authored, and is never the engineering identity; an
// operator may not approve a candidate they started or authorized for publication.
func (registry *workerRegistry) reviewConflict(
	ctx context.Context, review *reviewPublication, actor string, pull gitHubPullRequest, run *agentRun,
) (int, string) {
	if review.event == "APPROVE" && run != nil && producedBy(*run, review.head, review.operator) {
		return http.StatusConflict, "you started or authorized publication of this candidate; another person must approve it"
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

// submitBoundReview publishes the review and audits the result. Only the legacy binding records a change request on its
// own pull request as a comment, as GitHub requires; a configured review identity never reaches that case.
func (registry *workerRegistry) submitBoundReview(
	w http.ResponseWriter, r *http.Request, review *reviewPublication, pull gitHubPullRequest,
) (string, bool) {
	client, publishedAs := review.binding.client, review.event
	objectID, err := client.submitPullRequestReview(r.Context(), review.owner, review.repository, review.number,
		review.head, review.body, review.event)
	if errors.Is(err, errGitHubUnprocessableEntity) && review.event == "REQUEST_CHANGES" && review.binding.legacy() &&
		client.authoredBy(r.Context(), pull) {
		review.audit.Reason = "GitHub refuses change requests from the pull request author; recorded as a comment"
		publishedAs, review.audit.Operation = "COMMENT", "pull_request_review:COMMENT"
		objectID, err = client.submitPullRequestReview(r.Context(), review.owner, review.repository, review.number,
			review.head, review.body, "COMMENT")
	}
	review.audit.Outcome, review.audit.ObjectID = gitHubActionSucceeded, objectID
	var answered gitHubHTTPError
	switch {
	case errors.As(err, &answered) || errors.Is(err, errGitHubUnprocessableEntity):
		review.audit.Outcome = gitHubActionFailed
	case err != nil:
		review.audit.Outcome = gitHubActionUnknown
	}
	registry.auditOrLog(review.audit)
	switch {
	case errors.Is(err, errGitHubUnprocessableEntity):
		http.Error(w, "GitHub rejected this review (HTTP 422); check the pull request state and reviewer permissions",
			http.StatusBadGateway)
		return "", false
	case err != nil:
		http.Error(w, "GitHub could not submit this review; verify token permissions and provider access", http.StatusBadGateway)
		return "", false
	}
	return publishedAs, true
}

func (registry *workerRegistry) auditOrLog(record gitHubActionAudit) {
	if err := registry.appendGitHubActionAudit(record); err != nil {
		log.Printf("GitHub review outcome %s could not be audited: %v", record.Outcome, err)
	}
}

// answerPublishedReview links the published review to the run that produced the pull request and answers.
func (registry *workerRegistry) answerPublishedReview(
	w http.ResponseWriter, r *http.Request, review *reviewPublication, run *agentRun, publishedAs, actor string,
) {
	type publisher struct {
		Role       string `json:"role"`
		ActorLogin string `json:"actor_login,omitempty"`
	}
	result := struct {
		Status            string    `json:"status"`
		HeadSHA           string    `json:"head_sha"`
		PublishedAs       string    `json:"published_as"`
		PublishedBy       publisher `json:"published_by"`
		AgentRunLinked    bool      `json:"agent_run_linked"`
		AgentRunQueued    bool      `json:"agent_run_queued"`
		FeedbackSyncError string    `json:"feedback_sync_error,omitempty"`
	}{Status: "submitted", HeadSHA: review.head, PublishedAs: publishedAs, PublishedBy: publisher{review.binding.role, actor}}
	if run == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	// #232: approval text is recorded on the run, never as a change request.
	updated, status, message := registry.runs.recordReview(
		accessFor(r), run.ID, r.PathValue("id"), review.body, review.event == "REQUEST_CHANGES", false,
	)
	if status == 0 {
		result.AgentRunLinked = true
		result.AgentRunQueued = updated.Status == "queued"
	} else if status != http.StatusNotFound {
		result.FeedbackSyncError = message
	}
	writeJSON(w, http.StatusOK, result)
}
