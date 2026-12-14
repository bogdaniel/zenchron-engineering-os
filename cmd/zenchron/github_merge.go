package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type gitHubMergeResult struct {
	SHA     string `json:"sha"`
	Merged  bool   `json:"merged"`
	Message string `json:"message"`
}

type gitHubCommitStatus struct {
	State    string `json:"state"`
	Statuses []struct {
		State string `json:"state"`
	} `json:"statuses"`
}

func (client gitHubClient) mergePullRequest(ctx context.Context, owner, repository string, number int, expectedHead, method string) (gitHubMergeResult, error) {
	if !client.authConfigured() {
		return gitHubMergeResult{}, errors.New("GitHub authentication is not configured")
	}
	payload, err := json.Marshal(struct {
		SHA         string `json:"sha"`
		MergeMethod string `json:"merge_method"`
	}{expectedHead, method})
	if err != nil {
		return gitHubMergeResult{}, err
	}
	path := "/repos/" + owner + "/" + repository + "/pulls/" + strconv.Itoa(number) + "/merge"
	response, err := client.requestBytes(ctx, http.MethodPut, path, "application/vnd.github+json", nil, payload)
	if err != nil {
		return gitHubMergeResult{}, err
	}
	var result gitHubMergeResult
	if err := json.Unmarshal(response, &result); err != nil {
		return gitHubMergeResult{}, fmt.Errorf("decode GitHub merge result: %w", err)
	}
	if !result.Merged || !fullGitSHA(result.SHA) {
		return gitHubMergeResult{}, errors.New("GitHub did not confirm a merged commit")
	}
	return result, nil
}

func (registry *workerRegistry) mergeGitHubPullRequest(w http.ResponseWriter, r *http.Request) {
	if !localOrAuthorizedClient(r) {
		http.Error(w, "GitHub pull request merges require an authorized local operator", http.StatusForbidden)
		return
	}
	owner, repository, ok := registry.projectRepository(w, r)
	if !ok {
		return
	}
	merge, ok := parseMergeAttempt(w, r)
	if !ok {
		return
	}
	merge.owner, merge.repository, merge.binding = owner, repository, registry.bindingFor(gitHubRoleIntegration)
	merge.audit = merge.binding.audit(merge.operator, "pull_request_merge", owner+"/"+repository, merge.number, merge.head)
	// An agent or any other process reaching the loopback port has no operator session, so it cannot merge.
	if merge.operator == "" {
		registry.refuseGitHubAction(w, &merge.audit, http.StatusForbidden, "sign in with GitHub before merging a pull request")
		return
	}
	if !merge.binding.client.authConfigured() {
		registry.refuseGitHubAction(w, &merge.audit, http.StatusServiceUnavailable,
			"GitHub authentication is not configured on the control plane; nothing was merged")
		return
	}
	actor, err := merge.binding.client.actorLogin(r.Context())
	if err != nil && !merge.binding.legacy() {
		registry.refuseGitHubAction(w, &merge.audit, http.StatusServiceUnavailable,
			"the integration GitHub identity is unavailable; nothing was merged through another identity")
		return
	}
	merge.audit.ActorLogin = actor
	registry.mergeBoundPullRequest(w, r, &merge)
}

// mergeBoundPullRequest re-reads the pull request, its checks, reviews and the merger's permission through the bound
// identity, and merges through that same identity only when every governed requirement holds on the exact head.
func (registry *workerRegistry) mergeBoundPullRequest(w http.ResponseWriter, r *http.Request, merge *mergeAttempt) {
	client, owner, repository, number, head := merge.binding.client, merge.owner, merge.repository, merge.number, merge.head
	refuse := func(status int, message string) { registry.refuseGitHubAction(w, &merge.audit, status, message) }
	pull, err := client.pullRequest(r.Context(), owner, repository, number)
	if err != nil {
		refuse(http.StatusBadGateway, "GitHub pull request state is unavailable; nothing was merged")
		return
	}
	if problem := pullRequestMergeProblem(pull, number, head); problem != "" {
		refuse(http.StatusConflict, problem)
		return
	}
	if status, conflict := registry.mergeConflict(r.Context(), merge.binding, merge.audit.ActorLogin, pull); conflict != "" {
		refuse(status, conflict)
		return
	}
	checks, err := client.commitCheckRuns(r.Context(), owner, repository, head)
	if err != nil {
		refuse(http.StatusBadGateway, "current pull request checks are unavailable ("+gitHubFailureDetail(err)+"); nothing was merged")
		return
	}
	status, err := client.commitStatus(r.Context(), owner, repository, head)
	if err != nil {
		refuse(http.StatusBadGateway, "current pull request status checks are unavailable ("+gitHubFailureDetail(err)+"); nothing was merged")
		return
	}
	reviews, err := client.pullRequestReviews(r.Context(), owner, repository, number)
	if err != nil {
		refuse(http.StatusBadGateway, "current pull request reviews are unavailable ("+gitHubFailureDetail(err)+"); nothing was merged")
		return
	}
	if reviewer := outstandingChangeRequest(reviews); reviewer != "" {
		refuse(http.StatusConflict, "review from @"+reviewer+" still requests changes; obtain a fresh approval on GitHub")
		return
	}
	// #632: a valid merge grant replaces the human approval, never review, verification, assurance or CI.
	var delegated agentRun
	var grant *deliveryDelegation
	var passedChecks []string
	operator := merge.operator
	if delegate := strings.TrimSpace(merge.asDelegate); delegate != "" {
		if registry.runs == nil {
			refuse(http.StatusForbidden, "no delivery delegation is available")
			return
		}
		var problem string
		delegated, grant, problem = registry.runs.delegatedMergeCheck(accessFor(r), delegate, "github.com/"+owner+"/"+repository, number, head)
		if problem != "" {
			refuse(http.StatusConflict, "delegated merge refused: "+problem)
			return
		}
		if pull.Base.Ref != "" && delegated.BaseBranch != "" && pull.Base.Ref != delegated.BaseBranch {
			refuse(http.StatusConflict, "delegated merge refused: the pull request targets "+pull.Base.Ref+", not the candidate's branch "+delegated.BaseBranch)
			return
		}
		var ok bool
		if ok, passedChecks = strictCIPassed(checks, status); !ok {
			refuse(http.StatusConflict, "delegated merge refused: every CI check on the exact head must finish and at least one must succeed; skipped or neutral checks do not count")
			return
		}
		operator = grant.DelegatedBy
		merge.audit.Authorization = "delivery delegation of " + grant.Delegate + " granted by " + grant.DelegatedBy +
			"; verified candidate " + head
	} else if approval, approved := currentHumanApproval(reviews, head, registry.runtimeActors(r.Context())); approved {
		merge.audit.Authorization = fmt.Sprintf("human approval review %d by %s of the exact head", approval.ID,
			strings.ToLower(approval.User.Login))
	} else {
		refuse(http.StatusConflict, "a trusted human approval on the current pull request head is required")
		return
	}
	if grant == nil && !hasSuccessfulCheck(checks, status) {
		refuse(http.StatusConflict, "at least one successful CI check on the current pull request head is required")
		return
	}
	permission, err := client.collaboratorPermission(r.Context(), owner, repository, operator)
	if err != nil {
		refuse(http.StatusBadGateway, "GitHub could not verify your repository merge permission; nothing was merged")
		return
	}
	if !canMergeWithPermission(permission) {
		refuse(http.StatusForbidden, "your GitHub account lacks write permission to merge this repository")
		return
	}
	merge.audit.Authorization += "; " + operator + " has " + permission + " permission"
	method, err := client.pullRequestMergeMethod(r.Context(), owner, repository)
	if err != nil {
		refuse(http.StatusBadGateway, "GitHub repository merge settings are unavailable; nothing was merged")
		return
	}
	// #632: no one merges a Zenchron-published candidate planned against a superseded requirement. Checked last, with
	// no lock held, so a revision confirmed while GitHub was being read still stops the merge. ponytail: a revision
	// confirmed during the merge-method read or the merge request itself is missed; reconcile the merged delivery
	// against staleness, or lease the merge against confirmation, if that window matters.
	if problem := registry.staleMergeCandidate(owner+"/"+repository, number); problem != "" {
		refuse(http.StatusConflict, "merge refused: "+problem)
		return
	}
	result, ok := registry.sendAuditedMerge(w, r, merge, method)
	if !ok {
		return
	}
	registry.recordGovernedMerge(owner+"/"+repository, number, operator, grant, delegated, head, result.SHA, passedChecks, merge.audit)
	writeJSON(w, http.StatusOK, struct {
		Status    string            `json:"status"`
		CommitSHA string            `json:"commit_sha"`
		HeadSHA   string            `json:"head_sha"`
		Message   string            `json:"message"`
		MergedBy  gitHubActionActor `json:"merged_by"`
	}{"merged", result.SHA, head, result.Message, gitHubActionActor{merge.binding.role, merge.audit.ActorLogin}})
}

// pullRequestMergeProblem names why pull, as GitHub reports it now, may not be merged at head, or returns "".
func pullRequestMergeProblem(pull gitHubPullRequest, number int, head string) string {
	switch {
	case pull.Number != number || pull.State != "open" || pull.MergedAt != nil:
		return "pull request is no longer open"
	case pull.Head.SHA != head:
		return "pull request head changed; refresh and review the current revision"
	case pull.Draft:
		return "draft pull requests cannot be merged"
	case pull.Mergeable == nil:
		return "GitHub has not finished computing mergeability; refresh and try again"
	case !*pull.Mergeable || pull.MergeableState != "clean":
		return mergeabilityMessage(pull.MergeableState)
	}
	return ""
}

func mergeabilityMessage(state string) string {
	switch state {
	case "dirty":
		return "pull request has conflicting changes; update the branch before merging"
	case "blocked":
		return "GitHub branch policy blocks this merge; check required reviews and status checks"
	case "behind":
		return "pull request branch is behind its base; update and review the new head"
	case "unstable":
		return "GitHub reports a failing required check"
	default:
		return "GitHub cannot confirm this pull request is ready to merge; refresh its current state"
	}
}

func outstandingChangeRequest(reviews []gitHubReview) string {
	for _, review := range latestPullRequestDecisions(reviews) {
		if review.State == "CHANGES_REQUESTED" {
			return strings.ToLower(strings.TrimSpace(review.User.Login))
		}
	}
	return ""
}

func latestPullRequestDecisions(reviews []gitHubReview) []gitHubReview {
	latest := make(map[string]gitHubReview)
	for _, review := range reviews {
		login := strings.ToLower(strings.TrimSpace(review.User.Login))
		if login == "" || (review.State != "CHANGES_REQUESTED" && review.State != "APPROVED" && review.State != "DISMISSED") {
			continue
		}
		previous, exists := latest[login]
		if !exists || review.SubmittedAt.After(previous.SubmittedAt) ||
			(review.SubmittedAt.Equal(previous.SubmittedAt) && review.ID > previous.ID) {
			latest[login] = review
		}
	}
	decisions := make([]gitHubReview, 0, len(latest))
	for _, review := range latest {
		decisions = append(decisions, review)
	}
	slices.SortFunc(decisions, func(a, b gitHubReview) int {
		return strings.Compare(strings.ToLower(a.User.Login), strings.ToLower(b.User.Login))
	})
	return decisions
}

// currentHumanApproval returns a trusted human approval of the exact head; an approval by Zenchron's own GitHub identity
// never counts, while its change request still blocks through outstandingChangeRequest.
func currentHumanApproval(reviews []gitHubReview, head string, actors runtimeActors) (gitHubReview, bool) {
	for _, review := range latestPullRequestDecisions(reviews) {
		if review.State == "APPROVED" && review.CommitID == head && actors.humanFeedbackAuthor(review.User.Login, review.AuthorAssociation) {
			return review, true
		}
	}
	return gitHubReview{}, false
}

func hasSuccessfulCheck(checks []gitHubCheckRun, status gitHubCommitStatus) bool {
	for _, check := range checks {
		if check.Status == "completed" && check.Conclusion == "success" {
			return true
		}
	}
	if status.State == "success" {
		return true
	}
	return slices.ContainsFunc(status.Statuses, func(check struct {
		State string `json:"state"`
	}) bool {
		return check.State == "success"
	})
}

func (client gitHubClient) commitStatus(ctx context.Context, owner, repository, commit string) (gitHubCommitStatus, error) {
	var status gitHubCommitStatus
	path := "/repos/" + owner + "/" + repository + "/commits/" + commit + "/status"
	if err := client.get(ctx, path, nil, &status); err != nil {
		return gitHubCommitStatus{}, err
	}
	return status, nil
}

func (client gitHubClient) collaboratorPermission(ctx context.Context, owner, repository, login string) (string, error) {
	var result struct {
		Permission string `json:"permission"`
	}
	path := "/repos/" + owner + "/" + repository + "/collaborators/" + url.PathEscape(login) + "/permission"
	if err := client.get(ctx, path, nil, &result); err != nil {
		return "", err
	}
	return result.Permission, nil
}

func canMergeWithPermission(permission string) bool {
	switch permission {
	case "write", "maintain", "admin":
		return true
	default:
		return false
	}
}

func (client gitHubClient) pullRequestMergeMethod(ctx context.Context, owner, repository string) (string, error) {
	var settings struct {
		AllowSquash bool `json:"allow_squash_merge"`
		AllowMerge  bool `json:"allow_merge_commit"`
		AllowRebase bool `json:"allow_rebase_merge"`
	}
	if err := client.get(ctx, "/repos/"+owner+"/"+repository, nil, &settings); err != nil {
		return "", err
	}
	if settings.AllowSquash {
		return "squash", nil
	}
	if settings.AllowMerge {
		return "merge", nil
	}
	if settings.AllowRebase {
		return "rebase", nil
	}
	return "", errors.New("repository has no enabled merge method")
}

func mergeFailureStatus(err error) int {
	switch {
	case strings.Contains(err.Error(), "GitHub returned HTTP 403"):
		return http.StatusForbidden
	case strings.Contains(err.Error(), "GitHub returned HTTP 409"):
		return http.StatusConflict
	case strings.Contains(err.Error(), "GitHub returned HTTP 405"), strings.Contains(err.Error(), "GitHub returned HTTP 422"):
		return http.StatusConflict
	default:
		return http.StatusBadGateway
	}
}

func githubMergeFailure(err error) string {
	switch mergeFailureStatus(err) {
	case http.StatusForbidden:
		return "GitHub denied the merge because the configured credentials lack repository permission"
	case http.StatusConflict:
		return "GitHub refused the merge because its head or branch protection state changed; refresh and review the pull request"
	default:
		return "GitHub could not complete the merge: " + err.Error()
	}
}

func fullGitSHA(value string) bool {
	if len(value) != 40 || strings.ToLower(value) != value {
		return false
	}
	for _, character := range value {
		if !strings.ContainsRune("0123456789abcdef", character) {
			return false
		}
	}
	return true
}

// gitHubFailureDetail names why a GitHub read failed without exposing credentials: the HTTP status GitHub answered, or
// that GitHub could not be reached or answered unreadably. A 403 usually means the GitHub App lacks a permission.
func gitHubFailureDetail(err error) string {
	var status gitHubHTTPError
	switch {
	case errors.As(err, &status) && status.statusCode == http.StatusForbidden:
		return "GitHub answered 403: the GitHub App may lack the needed repository permission"
	case errors.As(err, &status):
		return fmt.Sprintf("GitHub answered %d", status.statusCode)
	}
	return "GitHub could not be reached or answered unreadably"
}
