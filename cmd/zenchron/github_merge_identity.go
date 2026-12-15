package main

import (
	"context"
	"errors"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// mergeAttempt is one governed merge request, the identity it is bound to and its audit record.
type mergeAttempt struct {
	owner, repository string
	number            int
	head              string
	// asDelegate merges under a product delivery delegation instead of a human GitHub approval (#632).
	asDelegate string
	operator   string
	binding    gitHubBinding
	audit      gitHubActionAudit
}

// parseMergeAttempt reads the merge request; it answers malformed input itself.
func parseMergeAttempt(w http.ResponseWriter, r *http.Request) (mergeAttempt, bool) {
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil || number < 1 {
		http.Error(w, "pull request number is invalid", http.StatusBadRequest)
		return mergeAttempt{}, false
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		http.Error(w, "merge request must use application/json", http.StatusUnsupportedMediaType)
		return mergeAttempt{}, false
	}
	var input struct {
		HeadSHA    string `json:"head_sha"`
		AsDelegate string `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return mergeAttempt{}, false
	}
	input.HeadSHA = strings.ToLower(strings.TrimSpace(input.HeadSHA))
	if !fullGitSHA(input.HeadSHA) {
		http.Error(w, "expected head SHA must be a full lowercase Git commit SHA", http.StatusBadRequest)
		return mergeAttempt{}, false
	}
	return mergeAttempt{number: number, head: input.HeadSHA, asDelegate: input.AsDelegate, operator: accessFor(r).user}, true
}

// mergeConflict names why the bound integration identity may not merge pull: it authored it, or it is the same account
// as the review or engineering identity. The legacy binding is the engineering identity itself, so it is not checked.
func (registry *workerRegistry) mergeConflict(
	ctx context.Context, binding gitHubBinding, actor string, pull gitHubPullRequest,
) (int, string) {
	if binding.legacy() {
		return 0, ""
	}
	if strings.EqualFold(actor, pull.User.Login) {
		return http.StatusConflict, "the integration GitHub identity authored this pull request and cannot merge it"
	}
	for _, role := range []gitHubRole{gitHubRoleReview, gitHubRoleEngineering} {
		client := registry.gitHubFor(role)
		if !client.authConfigured() {
			continue
		}
		login, err := client.actorLogin(ctx)
		if err != nil {
			return http.StatusServiceUnavailable, "the " + string(role) +
				" GitHub identity could not be confirmed distinct from the integration identity; nothing was merged"
		}
		if strings.EqualFold(login, actor) {
			return http.StatusConflict, "the integration and " + string(role) +
				" GitHub identities are the same account; nothing was merged"
		}
	}
	return 0, ""
}

// sendAuditedMerge records the merge as unknown, merges through the bound identity only, and records the outcome. A
// merge that cannot be audited first is not sent.
func (registry *workerRegistry) sendAuditedMerge(
	w http.ResponseWriter, r *http.Request, merge *mergeAttempt, method string,
) (gitHubMergeResult, bool) {
	merge.audit.Outcome = gitHubActionUnknown
	if err := registry.appendGitHubActionAudit(merge.audit); err != nil {
		log.Printf("GitHub merge could not be audited before it was sent: %v", err)
		http.Error(w, "the GitHub action audit is unavailable; nothing was merged", http.StatusServiceUnavailable)
		return gitHubMergeResult{}, false
	}
	result, err := merge.binding.client.mergePullRequest(r.Context(), merge.owner, merge.repository, merge.number,
		merge.head, method)
	merge.audit.Outcome, merge.audit.ObjectID = gitHubActionSucceeded, result.SHA
	var answered gitHubHTTPError
	switch {
	case errors.As(err, &answered):
		merge.audit.Outcome, merge.audit.Reason = gitHubActionFailed, gitHubFailureDetail(err)
	case err != nil:
		merge.audit.Outcome = gitHubActionUnknown
		merge.audit.Reason = "GitHub did not confirm the merge; check the pull request on GitHub before retrying"
	}
	registry.auditOrLog(merge.audit)
	if err != nil {
		http.Error(w, githubMergeFailure(err), mergeFailureStatus(err))
		return gitHubMergeResult{}, false
	}
	return result, true
}
