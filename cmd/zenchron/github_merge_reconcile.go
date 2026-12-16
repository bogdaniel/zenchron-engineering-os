package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

var (
	// errMergeOutcomeUnknown: GitHub may have merged, and one read of the pull request could not settle it.
	errMergeOutcomeUnknown = errors.New("GitHub merge outcome is unknown")
	// errMergeNotApplied: the read of the pull request shows this request's merge did not land.
	errMergeNotApplied = errors.New("GitHub did not apply the merge")
)

// mergeOutcomeAmbiguous reports whether a merge request that failed after it was sent may still have merged: no
// answer, a 5xx, or a success answer Zenchron could not read. A 4xx, 422 included, is GitHub's definite refusal.
func mergeOutcomeAmbiguous(err error) bool {
	if errors.Is(err, errGitHubUnprocessableEntity) {
		return false
	}
	var answered gitHubHTTPError
	if errors.As(err, &answered) {
		return answered.statusCode >= http.StatusInternalServerError
	}
	return true
}

// mergeOutcomeState is what one read of a pull request says about a merge request whose answer was lost.
type mergeOutcomeState struct {
	State          string     `json:"state"`
	MergedAt       *time.Time `json:"merged_at"`
	MergeCommitSHA string     `json:"merge_commit_sha"`
	MergedBy       struct {
		Login string `json:"login"`
	} `json:"merged_by"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// reconcileMerge reads the pull request once after a merge request with no definite outcome and never sends a second
// merge. The read outlives a cancelled caller so a closed dashboard tab still settles the outcome; the client's
// timeout bounds it. The cause is formatted, not wrapped, so the result is classified by the read alone.
func (client gitHubClient) reconcileMerge(
	ctx context.Context, owner, repository string, number int, base, head string, cause error,
) (gitHubMergeResult, error) {
	var pull mergeOutcomeState
	path := "/repos/" + owner + "/" + repository + "/pulls/" + strconv.Itoa(number)
	if err := client.get(context.WithoutCancel(ctx), path, nil, &pull); err != nil {
		return gitHubMergeResult{}, fmt.Errorf("%w: the merge request failed (%v) and Zenchron could not confirm the "+
			"pull request's state (%s)", errMergeOutcomeUnknown, cause, gitHubFailureDetail(err))
	}
	return pull.outcome(base, head, cause)
}

// outcome settles a merge request of head from the pull request's state. ponytail: a merge by someone else at the same
// exact head is recorded as this request's, whenever it happened: in the window around the request, or later while an
// unknown outcome is remembered (until a request merges the pull request itself or a restart); compare merged_by with
// the integration identity's login once #1074's actorLogin is on main.
func (pull mergeOutcomeState) outcome(base, head string, cause error) (gitHubMergeResult, error) {
	switch {
	case pull.MergedAt != nil && pull.Base.Ref != base:
		// A retargeted pull request merged at the same head into another branch is not the merge this request governed.
		return gitHubMergeResult{}, fmt.Errorf("%w: pull request was merged into %q, not the reviewed base %q",
			errMergeNotApplied, pull.Base.Ref, base)
	case pull.MergedAt != nil && pull.Head.SHA == head && fullGitSHA(pull.MergeCommitSHA):
		return gitHubMergeResult{SHA: pull.MergeCommitSHA, Merged: true, Message: "merged; confirmed by re-reading the " +
			"pull request after GitHub did not confirm the merge (merged by @" + pull.MergedBy.Login + ")"}, nil
	case pull.MergedAt != nil && pull.Head.SHA != head:
		return gitHubMergeResult{}, fmt.Errorf("%w: pull request was merged at %s, not the reviewed head",
			errMergeNotApplied, shortSHA(pull.Head.SHA))
	case pull.MergedAt != nil:
		return gitHubMergeResult{}, fmt.Errorf("%w: the merge request failed (%v) and GitHub reports the pull request "+
			"merged without a readable merge commit", errMergeOutcomeUnknown, cause)
	case pull.State != "open":
		return gitHubMergeResult{}, fmt.Errorf("%w: pull request was closed without a merge", errMergeNotApplied)
	case pull.Head.SHA != head:
		return gitHubMergeResult{}, fmt.Errorf("%w: pull request head changed to %s", errMergeNotApplied,
			shortSHA(pull.Head.SHA))
	}
	return gitHubMergeResult{}, fmt.Errorf("%w: the merge request failed (%v) and the pull request is still open at "+
		"the reviewed head; GitHub may yet complete it", errMergeOutcomeUnknown, cause)
}

func shortSHA(sha string) string {
	return sha[:min(len(sha), 12)]
}

// uncertainMerge is a merge request GitHub may have applied without saying so: what its audit needs, taken from the
// request that sent it.
type uncertainMerge struct {
	operator      string
	grant         *deliveryDelegation
	delegated     agentRun
	branch        string
	head          string
	passedChecks  []string
	prerequisites []mergePrerequisite
}

// uncertainMerges holds the merge requests whose outcome is unknown, by repository and pull request number, until a
// later merge request of the same pull request settles them. ponytail: in memory, so a restart forgets them and their
// merges stay unrecorded; persist them with #1074's unknown action-audit rows if that matters.
type uncertainMerges struct {
	mu    sync.Mutex
	items map[string]uncertainMerge
}

func uncertainMergeKey(owner, repository string, number int) string {
	return owner + "/" + repository + "#" + strconv.Itoa(number)
}

func (merges *uncertainMerges) remember(key string, merge uncertainMerge) {
	merges.mu.Lock()
	defer merges.mu.Unlock()
	if merges.items == nil {
		merges.items = make(map[string]uncertainMerge)
	}
	merges.items[key] = merge
}

func (merges *uncertainMerges) take(key string) (uncertainMerge, bool) {
	merges.mu.Lock()
	defer merges.mu.Unlock()
	merge, found := merges.items[key]
	delete(merges.items, key)
	return merge, found
}

// recordSettledMerge settles an earlier merge request of this pull request and head whose outcome was unknown, with
// one read. When GitHub has since merged it at that head, it records that merge on the earlier request's authority,
// answers, and returns true; no merge request is sent. Otherwise the request proceeds through every gate as a new one.
func (registry *workerRegistry) recordSettledMerge(
	ctx context.Context, w http.ResponseWriter, owner, repository string, number int, head string,
) bool {
	key := uncertainMergeKey(owner, repository, number)
	merge, found := registry.uncertainMerges.take(key)
	if !found {
		return false
	}
	if merge.head != head {
		registry.uncertainMerges.remember(key, merge)
		return false
	}
	result, err := registry.github.reconcileMerge(ctx, owner, repository, number, merge.branch, merge.head,
		errors.New("an earlier merge request was not confirmed"))
	if errors.Is(err, errMergeOutcomeUnknown) {
		registry.uncertainMerges.remember(key, merge)
	}
	if err != nil {
		return false
	}
	registry.recordGovernedMerge(owner+"/"+repository, merge.branch, number, merge.operator, merge.grant, merge.delegated, merge.head,
		result.SHA, merge.passedChecks, merge.prerequisites)
	writeMergeResult(w, result, merge.head)
	return true
}
