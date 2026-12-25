package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func validAgentRunResult(input workerapi.AgentRunResult) bool {
	return (input.Status == "succeeded" || input.Status == "failed" || input.Status == "cancelled") &&
		len(input.Output) <= 20000 && len(input.Error) <= workerapi.MaxRunErrorSize &&
		(input.Diff == nil || len(*input.Diff) <= maxAgentRunDiffSize) &&
		input.Attempts >= 1 && input.Attempts <= maxAgentRunAttempts+1+maxInfrastructureInterruptions &&
		validCommitSHA(input.CommitSHA) && validCommitSHA(input.CommitTreeSHA) && validCommitSHA(input.BaseCommit) &&
		(input.CommitTreeSHA == "" || input.CommitSHA != "") &&
		!(input.BranchPushed && input.BranchPushFailed) && len(input.ProviderVersion) <= 100 &&
		workerapi.ValidTerminationReason(input.TerminationReason) && workerapi.ValidVerification(input.Verification) &&
		workerapi.ValidAttemptPhases(input.Phases) && len(input.Result) <= workerapi.MaxResultSize &&
		(input.VerificationEnvironment == nil || input.VerificationEnvironment.Valid()) &&
		(input.Usage == nil || input.Usage.ValidUsage())
}

// finish records the result of the latest attempt, also when its lease lapsed before a newer one was claimed (#938). Only
// the worker that claimed it can finish a run, and a stale attempt can never overwrite a newer one.
func (store *agentRunStore) finish(w http.ResponseWriter, r *http.Request) {
	workerID, runID := strings.ToLower(r.PathValue("id")), strings.ToLower(r.PathValue("requestID"))
	if !validHexID(workerID) || !validHexID(runID) {
		http.Error(w, "worker or run id is invalid", http.StatusBadRequest)
		return
	}
	var input workerapi.AgentRunResult
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if !validAgentRunResult(input) {
		http.Error(w, "agent run result is invalid", http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	store.mu.Lock()
	before, exists := store.items[runID]
	store.mu.Unlock()
	if !exists {
		http.NotFound(w, r)
		return
	}
	update := func(item *agentRun) (int, string) {
		if before.GraphID != "" && store.graphs != nil {
			if graph := store.graphs.graphs[before.GraphID]; graph != nil && graph.Status == graphCancelled {
				item.CancelRequested = true
			}
		}
		// A result from a worker whose grant for the repository was removed is not accepted or published.
		if item.WorkerID == workerID && !access.allows(item.Repository) {
			return http.StatusForbidden, "this worker is no longer approved for the run's repository"
		}
		acceptedAttempt := item.ResultAttempt == input.Attempts && item.ResultAttempt > 0
		if !acceptedAttempt {
			for _, attempt := range item.AttemptLog {
				if attempt.Attempt == input.Attempts && attempt.WorkerID == workerID && attempt.FinishedAt != nil &&
					(attempt.Status == "succeeded" || attempt.Status == "failed" || attempt.Status == "cancelled") {
					acceptedAttempt = true
					break
				}
			}
		}
		if item.WorkerID == workerID && acceptedAttempt {
			return http.StatusConflict, workerapi.AgentRunResultAlreadyAccepted
		}
		return store.applyResult(item, workerID, input)
	}
	var item agentRun
	var status int
	var message string
	if before.GraphID != "" && store.graphs != nil {
		store.graphs.mu.Lock()
		item, status, message = store.update(runID, update)
		store.graphs.mu.Unlock()
	} else {
		item, status, message = store.update(runID, update)
	}
	if status == http.StatusConflict && message != workerapi.AgentRunResultAlreadyAccepted {
		if failure, reason := store.recordLapsedUsage(runID, workerID, input); failure != 0 {
			status, message = failure, reason
		}
	}
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	finished := "Attempt finished: " + item.Status
	if item.Status == "queued" {
		finished = "The provider was unavailable; the run waits for it without using an attempt."
	}
	store.appendEvents(runID, item.Attempts, workerapi.AgentRunEvent{Kind: "status", Message: finished})
	if item.Status == "succeeded" && item.PullRequestEnabled && item.publicationAuthorized(item.CommitSHA) &&
		(item.GraphID == "" || store.graphs != nil && store.graphs.publicationReady(item, item.CommitSHA)) {
		if item, status, message = store.publishResult(r.Context(), runID, input.BranchPushed, input.BranchPushFailed); status != 0 {
			http.Error(w, message, status)
			return
		}
	}
	store.graphs.reconcileAll()
	writeJSON(w, http.StatusOK, publicAgentRun(item))
}

func (store *agentRunStore) applyResult(item *agentRun, workerID string, input workerapi.AgentRunResult) (int, string) {
	now := time.Now().UTC()
	previousCommit := item.CommitSHA
	publishOnly := item.PublishOnly
	// A lapsed lease alone does not refuse the result: while no newer attempt was claimed, this one is still the latest.
	if item.WorkerID != workerID || item.Attempts != input.Attempts ||
		item.Status != "running" && !item.reopenLapsedAttempt() {
		return http.StatusConflict, "agent run lease is no longer current"
	}
	if item.implementationAttempts() > maxAgentRunAttempts &&
		(!item.PublishOnly || item.PullRequestURL == "" || !item.publicationAuthorized(item.CommitSHA)) {
		return http.StatusConflict, "the additional claim is only allowed for an authorized existing pull-request update"
	}
	if item.CancelRequested {
		input.Status, input.Output, input.Error = "cancelled", "", "Cancellation requested from dashboard."
		input.BranchPushed, input.BranchPushFailed, input.TerminationReason = false, false, workerapi.TerminationCancelled
	}
	if publishOnly && !item.CancelRequested && (input.CommitSHA != "" && input.CommitSHA != item.CommitSHA ||
		input.Status == "succeeded" && input.CommitSHA != item.CommitSHA) {
		return http.StatusConflict, "publish-only result does not match the authorized candidate"
	}
	if (input.BranchPushed || input.BranchPushFailed) &&
		(!item.PublishOnly || !item.PullRequestEnabled || input.Status != "succeeded" || input.CommitSHA == "" ||
			input.Verification == workerapi.VerificationFailed) {
		return http.StatusConflict, "agent branch publish result is not allowed"
	}
	if input.Status == "cancelled" && !item.CancelRequested {
		return http.StatusConflict, "agent run cancellation was not requested"
	}
	if input.Status == "failed" && input.TerminationReason == workerapi.TerminationProviderUnavailable && !publishOnly &&
		item.InfrastructureInterruptions < maxInfrastructureInterruptions {
		// #73: no implementation was judged, so the run's earlier result, commit and diff stay as they were, and it
		// waits in the queue while the worker holds the provider unready.
		item.LeaseUntil, item.UpdatedAt = time.Time{}, now
		item.recordAttemptUsage(input.Usage)
		item.closeAttempt(now, input.Status, input.TerminationReason)
		item.interruptedByInfrastructure()
		return 0, ""
	}
	item.Status, item.Output, item.Error, item.CancelRequested, item.UpdatedAt, item.LeaseUntil, item.PublishOnly =
		input.Status, input.Output, input.Error, false, now, time.Time{}, false
	item.TerminationReason, item.Verification, item.Publication = input.TerminationReason, input.Verification, ""
	if !publishOnly || input.Usage != nil {
		item.Usage = input.Usage
	}
	if !publishOnly || input.ProviderVersion != "" {
		item.ProviderVersion = input.ProviderVersion
	}
	if !publishOnly || input.Result != "" {
		item.Result, item.ResultAttempt = input.Result, input.Attempts
	}
	if input.BranchPushed {
		// Recorded with the result, so a crash before the pull request exists still leaves a retry path.
		item.Publication, item.Publishing = publicationPullRequestFailed, item.PullRequestEnabled
	}
	if input.CommitSHA != "" {
		item.CommitSHA = input.CommitSHA
		if !publishOnly || input.CommitTreeSHA != "" {
			item.CommitTreeSHA = input.CommitTreeSHA
		}
	}
	item.BranchPushed = input.BranchPushed
	if input.Status == "succeeded" && item.CommitSHA != "" && store.publishable(item.Repository) {
		if item.PullRequestURL != "" && input.CommitSHA == "" && item.CommitSHA == previousCommit {
			item.Publication, item.BranchPushed = publicationPublished, true
		} else {
			item.Publication = publicationAwaitingAuthority
		}
	}
	if input.BaseCommit != "" {
		item.BaseCommit = input.BaseCommit
	}
	if input.Diff != nil {
		if err := store.writeDiff(item.ID, input.Attempts, *input.Diff); err != nil {
			return http.StatusInternalServerError, "could not persist agent run diff"
		}
		item.DiffAttempt, item.DiffAvailable, item.DiffTruncated = input.Attempts, true, input.DiffTruncated
	}
	if last := len(item.AttemptLog) - 1; last >= 0 && item.AttemptLog[last].FinishedAt == nil {
		item.AttemptLog[last].Phases, item.AttemptLog[last].VerificationEnvironment = input.Phases, input.VerificationEnvironment
	}
	item.recordAttemptUsage(input.Usage)
	item.closeAttempt(now, input.Status, input.TerminationReason)
	return 0, ""
}

// publishResult records what happened to a successful run's branch and creates or reuses its pull
// request. GitHub is called without holding the store lock. A non-zero status means nothing was recorded. A stale
// candidate (#632) is recorded as refused with status 0 and the refusal as the message, so a worker reporting its result
// is not told the report failed; the publish handler turns that message into 409.
func (store *agentRunStore) publishResult(ctx context.Context, runID string, pushed, pushFailed bool) (agentRun, int, string) {
	store.mu.Lock()
	item, exists := store.items[runID]
	store.mu.Unlock()
	if !exists {
		return agentRun{}, http.StatusNotFound, "agent run not found"
	}
	if item.Status != "succeeded" {
		return agentRun{}, http.StatusConflict, "only a succeeded agent run can be published"
	}
	attempt := item.Attempts
	publication, publishError, number, pullURL := "", "", 0, ""
	// #632: re-checked with no lock held, after the push outcome is known and before the GitHub call, so a requirement
	// revision confirmed after the publish request was admitted still stops the pull request. ponytail: a revision
	// confirmed during the GitHub request itself is missed; hold a publication lease the requirement confirmation
	// waits on if that window matters.
	refusal := store.staleCandidate(item)
	switch {
	case item.CommitSHA == "":
		publication, publishError = publicationNoChanges, "No committed changes to publish."
	case pushFailed:
		publication, publishError = publicationPushFailed, "Git could not push the branch; the local diff is still available."
	case !pushed:
		publication, publishError = publicationPushFailed, "The worker did not publish the branch; the local diff is still available."
	case refusal != "":
		// The push outcome above is recorded first; the refusal only replaces the pull request creation.
		publication, publishError = publicationAwaitingAuthority, refusal
	case item.DeliveryRunID != "":
		// #988: the candidate went to the branch of the pull request already under review; that one is the publication.
		publication, publishError, number, pullURL = store.continuePullRequest(ctx, item)
	default:
		pull, err := store.createPullRequest(ctx, item)
		if err != nil {
			// Provider details stay in the control-plane log; cleanup failures include a safe recovery action.
			log.Printf("agent run %s: create pull request: %v", runID, err)
			publication, publishError = publicationPullRequestFailed, "The branch was pushed, but GitHub could not create the pull request."
			if errors.Is(err, errGitHubUnprocessableEntity) && strings.Contains(err.Error(), "shares no history") {
				publishError = "The candidate branch and GitHub base share no history. " +
					"Check that the product folder is a clone of the configured repository."
			}
			var cleanupErr *gitHubPullRequestCleanupError
			if errors.As(err, &cleanupErr) {
				publishError = fmt.Sprintf("GitHub created pull request #%d for a different candidate but could not close it. Close it in GitHub before retrying publication.",
					cleanupErr.Number)
			}
		} else {
			publication, number, pullURL = publicationPublished, pull.Number, pull.HTMLURL
		}
	}
	item, status, message := store.update(runID, func(item *agentRun) (int, string) {
		if item.Status != "succeeded" || item.Attempts != attempt {
			return http.StatusConflict, "agent run changed while its pull request was being created"
		}
		item.Publication, item.PullRequestError, item.Publishing = publication, publishError, false
		if number > 0 {
			item.PullRequestNumber, item.PullRequestURL = number, pullURL
		}
		return 0, refusal
	})
	if status != 0 {
		if status == http.StatusInternalServerError {
			store.mu.Lock()
			current, exists := store.items[runID]
			released := exists && current.Status == "succeeded" && current.Attempts == attempt &&
				current.Publishing
			if released {
				current.Publishing = false
				store.items[runID] = current
			}
			store.mu.Unlock()
			if released && store.graphs != nil {
				store.graphs.reconcileAll()
			}
			return agentRun{}, status, "pull request state could not be persisted"
		}
		return agentRun{}, status, message
	}
	event := "Publication: " + publication
	if pullURL != "" {
		event += " " + pullURL
	}
	store.appendEvents(runID, item.Attempts, workerapi.AgentRunEvent{Kind: "status", Message: event})
	return item, 0, message
}

// publish retries pull-request creation for a run whose branch is already on GitHub. Creation reuses an
// existing pull request for the same branch and base, so an uncertain response cannot create a duplicate.
func (store *agentRunStore) publish(w http.ResponseWriter, r *http.Request) {
	runID := strings.ToLower(r.PathValue("id"))
	if !validHexID(runID) {
		http.Error(w, "agent run id is invalid", http.StatusBadRequest)
		return
	}
	var input struct {
		CandidateSHA string `json:"candidate_sha"`
		// AsDelegate declares the request acts under a product's delivery delegation to this delegate (#632).
		AsDelegate string `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if !fullGitSHA(input.CandidateSHA) {
		http.Error(w, "candidate_sha must be a full commit SHA", http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	store.mu.Lock()
	before, exists := store.items[runID]
	store.mu.Unlock()
	if !exists {
		http.NotFound(w, r)
		return
	}
	var grant *deliveryDelegation
	if input.AsDelegate = strings.TrimSpace(input.AsDelegate); input.AsDelegate != "" {
		var granted bool
		if store.graphs != nil {
			grant, granted = store.graphs.objectives.products.deliveryGrant(access, input.AsDelegate, before.ProjectID, false)
		}
		if !granted {
			http.Error(w, "no active delivery delegation lets "+input.AsDelegate+" publish from this repository", http.StatusForbidden)
			return
		}
	}
	// #988: a candidate continuing a published pull request is authorized only while that pull request may be updated.
	if before.DeliveryRunID != "" && access.allows(before.Repository) {
		if _, refusal := store.deliveryPullRequest(r.Context(), before); refusal != "" {
			http.Error(w, refusal, http.StatusConflict)
			return
		}
	}
	// #632: nobody (person, local operator or delegate) publishes a candidate planned against a superseded requirement.
	// Computed before the locks, since planOf takes the graph lock, and reported only after the access checks;
	// publishResult re-checks just before GitHub is called.
	staleProblem := store.staleCandidate(before)
	var gating publicationAuthorization
	update := func(item *agentRun) (int, string) {
		switch {
		case !access.allows(item.Repository):
			return http.StatusForbidden, "you may not publish changes from this repository"
		case !access.mayDispatchTo(item.WorkerID):
			return http.StatusForbidden, "this run's worker is not available to this user"
		case item.GraphID != "" && (store.graphs == nil || store.graphs.graphs[item.GraphID] == nil ||
			!store.graphs.mayRead(access, store.graphs.graphs[item.GraphID])):
			return http.StatusNotFound, "agent run not found"
		case staleProblem != "":
			return http.StatusConflict, staleProblem
		case item.Status != "succeeded" || item.CommitSHA != input.CandidateSHA:
			return http.StatusConflict, "the candidate changed or the run has not completed"
		case item.GraphID != "" && item.Verification != workerapi.VerificationPassed:
			// #704: a WorkGraph candidate is publishable only after Zenchron itself verified the exact combined result.
			return http.StatusConflict, "Zenchron verification of this candidate has not passed (" + cmp.Or(item.Verification, "not run") +
				"); configure verify commands for the repository on its worker and integrate again"
		case item.PullRequestURL != "" && item.Publication == publicationPublished && item.CommitSHA == input.CandidateSHA:
			return http.StatusConflict, "this candidate already has a pull request"
		case !store.publishable(item.Repository):
			return http.StatusConflict, "GitHub publication is not configured for this repository"
		case item.Publishing:
			return http.StatusConflict, "pull request publication is already in progress"
		}
		graphRevision, planRevision, planHash, graphReady := 0, 0, "", item.GraphID == ""
		if item.GraphID != "" && store.graphs != nil {
			runs := unitRunsForGraph(store.items, item.GraphID)
			graphRevision, planRevision, planHash, graphReady =
				store.graphs.publicationBindingLocked(*item, input.CandidateSHA, runs)
		}
		if !graphReady {
			return http.StatusConflict, "the WorkGraph candidate has not passed its current independent reviews"
		}
		var preauthorized bool
		gating, preauthorized = item.gatingPublicationAuthorization(input.CandidateSHA, item.GraphID, planRevision,
			planHash)
		if !preauthorized {
			actor, delegatedBy := access.user, ""
			if !access.enforced {
				actor = localOperator
			}
			if grant != nil {
				// The delegate acts; the person who granted the delegation is recorded separately, never as the actor.
				actor, delegatedBy = "delegate:"+grant.Delegate, grant.DelegatedBy
			}
			if actor == "" {
				return http.StatusForbidden, "a signed-in person is required to authorize publication"
			}
			gating = publicationAuthorization{
				CommitSHA: input.CandidateSHA, GraphID: item.GraphID, GraphRevision: graphRevision,
				PlanRevision: planRevision, PlanHash: planHash, By: actor, DelegatedBy: delegatedBy, At: time.Now().UTC(),
				Attempt: item.Attempts}
			item.PublicationAuthorizations = append(item.PublicationAuthorizations, gating)
		}
		if item.BranchPushed {
			item.Publishing = true
			return 0, ""
		}
		if item.GraphID == "" && item.implementationAttempts() >= maxAgentRunAttempts &&
			(item.implementationAttempts() != maxAgentRunAttempts || item.PullRequestURL == "" || item.Publication != publicationAwaitingAuthority || item.BranchPushed) {
			return http.StatusConflict, "the run has used all of its attempts"
		}
		if item.GraphID == "" {
			item.PullRequestEnabled = true
			item.requeue()
			item.PublishOnly = true
		}
		return 0, ""
	}
	var item agentRun
	var status int
	var message string
	if before.GraphID != "" && store.graphs != nil {
		store.graphs.mu.Lock()
		item, status, message = store.update(runID, update)
		store.graphs.mu.Unlock()
	} else {
		item, status, message = store.update(runID, update)
	}
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	store.appendEvents(runID, item.Attempts, workerapi.AgentRunEvent{Kind: "status",
		Message: publicationAuthorizedMessage(gating)})
	if !item.BranchPushed {
		if store.graphs != nil {
			store.graphs.reconcileAll()
			if current, exists := store.get(runID); exists {
				item = current
			}
		}
		writeJSON(w, http.StatusAccepted, publicAgentRun(item))
		return
	}
	item, status, message = store.publishResult(r.Context(), runID, true, false)
	if status == 0 && item.Publication != publicationPublished && message != "" {
		status = http.StatusConflict
	}
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	writeJSON(w, http.StatusOK, publicAgentRun(item))
}

func (store *agentRunStore) createPullRequest(ctx context.Context, item agentRun) (gitHubPullRequest, error) {
	owner, repository, ok := githubRepositoryParts(item.Repository)
	if !ok {
		return gitHubPullRequest{}, fmt.Errorf("run repository is not a GitHub repository")
	}
	title := item.IssueTitle
	if title == "" {
		title = firstLine(item.Prompt)
	}
	if title == "" {
		title = "Agent changes " + item.ID[:8]
	}
	if len([]rune(title)) > 200 {
		title = string([]rune(title)[:200])
	}
	body := strings.TrimSpace(item.Output)
	if body == "" {
		body = "Completed agent changes are ready for review."
	}
	if bodyRunes := []rune(body); len(bodyRunes) > 9_000 {
		body = string(bodyRunes[:9_000])
	}
	if item.GraphID != "" {
		// An integrated candidate is described from the WorkGraph that produced it.
		body = cmp.Or(store.graphs.pullRequestBody(item), body)
	}
	if item.IssueNumber > 0 {
		body += fmt.Sprintf("\n\nCloses #%d", item.IssueNumber)
	}
	provider := item.ProviderVersion
	if !strings.Contains(provider, item.Provider) {
		provider = strings.TrimSpace(item.Provider + " " + item.ProviderVersion)
	}
	body += fmt.Sprintf("\n\nGenerated by Zenchron run `%s` with %s; verification on the worker: %s.",
		item.ID, provider, verificationLabel(item.Verification))
	pull, err := store.registry.github.createPullRequest(ctx, owner, repository, item.Branch, item.BaseBranch,
		item.CommitSHA, title, body)
	if err != nil {
		return gitHubPullRequest{}, err
	}
	if pull.Number < 1 || !strings.HasPrefix(pull.HTMLURL, "https://github.com/") || pull.Head.SHA != item.CommitSHA {
		return gitHubPullRequest{}, fmt.Errorf("GitHub returned an invalid pull request")
	}
	return pull, nil
}

func verificationLabel(verification string) string {
	switch verification {
	case workerapi.VerificationPassed:
		return "passed"
	case workerapi.VerificationNotConfigured:
		return "not configured"
	default:
		return "not run"
	}
}

func firstLine(value string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(value), "\n")
	return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "# "))
}

// publicationAuthorizedMessage names who authorized publication, as the gating record records it: a delegate is never
// presented as the person who granted the delegation.
func publicationAuthorizedMessage(authorization publicationAuthorization) string {
	actor := authorization.By
	if delegate, isDelegate := strings.CutPrefix(actor, "delegate:"); isDelegate {
		actor = "Delegate " + delegate + " (delegated by " + authorization.DelegatedBy + ")"
	}
	return actor + " authorized pull request creation for candidate " + authorization.CommitSHA
}
