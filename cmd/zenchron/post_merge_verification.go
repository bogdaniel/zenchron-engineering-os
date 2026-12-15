package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	postMergePending = "pending"
	postMergePassed  = "passed"
	postMergeFailed  = "failed"
	// postMergeMissingAfter is how long a merge may wait for its required checks before Action Required shows them as
	// missing. Main's CI has taken about 15 to 20 minutes.
	postMergeMissingAfter = 2 * time.Hour
	// ponytail: rechecks each unverified merge every background tick while young, then hourly for as long as it stays
	// unverified; batch by repository if many merges stay unverified.
	postMergeSlowRecheck = time.Hour
)

// postMergeVerification is T2 (#1027): the target branch's required checks on the exact commit a governed merge
// produced. Delivery waits for it to pass; adoption of a trusted revision stays with the managed runtime.
type postMergeVerification struct {
	Commit    string    `json:"commit"`
	Branch    string    `json:"branch"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
	// FailedAt and FailureReason keep the first failure, even after a re-run passes.
	FailedAt      time.Time `json:"failed_at,omitzero"`
	FailureReason string    `json:"failure_reason,omitempty"`
}

var mergeBranchPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,255}$`)

func validMergeBranch(branch string) bool {
	return mergeBranchPattern.MatchString(branch) && !strings.Contains(branch, "..") && !strings.HasPrefix(branch, "/") &&
		!strings.HasPrefix(branch, "-") && !strings.HasSuffix(branch, "/")
}

// newPostMergeVerification starts T2 for a merge into branch. An unusable branch is kept out of the record and leaves
// the verification pending with the reason, never passed.
func newPostMergeVerification(mergeCommit, branch string, now time.Time) *postMergeVerification {
	check := &postMergeVerification{Commit: mergeCommit, Branch: branch, State: postMergePending, CheckedAt: now,
		Reason: "Waiting for the branch's required checks on the merge commit."}
	if !validMergeBranch(branch) {
		check.Branch, check.Reason = "", "GitHub did not report a usable target branch; required checks cannot be read."
	}
	return check
}

// allowsDelivery reports whether the merge may deliver its work item: its required checks passed on the merge commit.
// Audits recorded before #1027 have no verification and keep their earlier meaning.
func (record mergeRecord) allowsDelivery() bool {
	return record.PostMerge == nil || record.PostMerge.State == postMergePassed
}

func validPostMerge(record *mergeRecord) bool {
	if record == nil || record.PostMerge == nil {
		return true
	}
	check := record.PostMerge
	return check.Commit != "" && check.Commit == record.MergeCommit && validCommitSHA(check.Commit) &&
		(check.Branch == "" || validMergeBranch(check.Branch)) &&
		(check.State == postMergePending || check.State == postMergePassed || check.State == postMergeFailed) &&
		len(check.Reason) <= maxStatusReasonBytes && len(check.FailureReason) <= maxStatusReasonBytes &&
		!check.CheckedAt.IsZero() && (check.State != postMergeFailed || !check.FailedAt.IsZero())
}

// due reports whether an unverified merge should be checked again now.
func (check postMergeVerification) due(mergedAt, now time.Time) bool {
	return check.State != postMergePassed &&
		(now.Sub(mergedAt) < postMergeMissingAfter || now.Sub(check.CheckedAt) >= postMergeSlowRecheck)
}

// needsAttention reports whether the verification failed or has gone unresolved long enough that a person must see it.
func (check postMergeVerification) needsAttention(mergedAt, now time.Time) bool {
	return check.State != postMergePassed &&
		(check.State == postMergeFailed || !check.FailedAt.IsZero() || now.Sub(mergedAt) >= postMergeMissingAfter)
}

// observed returns the verification after a check that found state for the reason.
func (check postMergeVerification) observed(state, reason string, now time.Time) postMergeVerification {
	reason = boundedUpdateReason(reason)
	if state == postMergeFailed && check.FailedAt.IsZero() {
		check.FailedAt, check.FailureReason = now, reason
	}
	check.State, check.Reason, check.CheckedAt = state, reason, now
	return check
}

// reconcilePostMerge checks the required checks of each due, unverified governed merge on its exact merge commit and
// records the result. It only reads GitHub: it never reverts, re-runs checks or advances trust.
func (store *agentRunStore) reconcilePostMerge(ctx context.Context) {
	if store == nil || store.registry == nil {
		return
	}
	now := time.Now().UTC()
	store.mu.Lock()
	var due []agentRun
	for _, run := range store.items {
		if run.MergeAudit != nil && run.MergeAudit.PostMerge != nil && run.MergeAudit.PostMerge.due(run.MergeAudit.At, now) {
			due = append(due, run)
		}
	}
	store.mu.Unlock()
	required := make(map[string]requiredChecksRead)
	for _, run := range due {
		if ctx.Err() != nil {
			return
		}
		check := *run.MergeAudit.PostMerge
		state, reason := postMergeVerdict(ctx, store.registry.github, run.Repository, check, required)
		// A young merge is rechecked every tick; it is written only when its result changes.
		if state == check.State && boundedUpdateReason(reason) == check.Reason && now.Sub(run.MergeAudit.At) < postMergeMissingAfter {
			continue
		}
		store.savePostMerge(run.ID, check.observed(state, reason, now))
	}
}

// requiredChecksRead caches one branch's required checks for a single reconciliation pass.
type requiredChecksRead struct {
	checks requiredChecks
	err    error
}

// postMergeVerdict reads T2 for check. Only a required check that completed without success fails it; anything GitHub
// cannot answer yet leaves it pending with the reason.
func postMergeVerdict(ctx context.Context, github gitHubClient, repository string, check postMergeVerification,
	required map[string]requiredChecksRead) (string, string) {
	if check.Branch == "" {
		return postMergePending, check.Reason
	}
	owner, name, ok := githubRepositoryParts(repository)
	if !ok {
		return postMergePending, "The run's repository is not a GitHub repository; required checks cannot be read."
	}
	if !github.authConfigured() {
		return postMergePending, "GitHub authentication is required to read the required checks."
	}
	base := "/repos/" + owner + "/" + name
	key := base + "#" + check.Branch
	read, cached := required[key]
	if !cached {
		read = readRequiredChecks(ctx, github, base, check.Branch)
		required[key] = read
	}
	if read.err != nil {
		return postMergePending, read.err.Error()
	}
	err := github.verifyRequiredChecks(ctx, base, check.Commit, read.checks)
	switch {
	case err == nil:
		return postMergePassed, ""
	case errors.Is(err, errRequiredCheckFailed):
		return postMergeFailed, err.Error()
	}
	return postMergePending, err.Error()
}

func readRequiredChecks(ctx context.Context, github gitHubClient, base, branch string) requiredChecksRead {
	var target trustedBranch
	if err := github.getJSON(ctx, base+"/branches/"+url.PathEscape(branch), &target); err != nil {
		return requiredChecksRead{err: errors.New("read target branch " + branch + ": " + err.Error())}
	}
	checks, err := github.requiredChecksFor(ctx, base, branch, target.Protected)
	return requiredChecksRead{checks: checks, err: err}
}

// savePostMerge stores a verification result on the run's merge audit, unless the audit changed meanwhile.
func (store *agentRunStore) savePostMerge(runID string, check postMergeVerification) {
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[runID]
	if !exists || item.MergeAudit == nil || item.MergeAudit.PostMerge == nil || item.MergeAudit.PostMerge.Commit != check.Commit {
		return
	}
	previous := item
	audit := *item.MergeAudit
	audit.PostMerge = &check
	item.MergeAudit = &audit
	store.items[runID] = item
	if err := store.persistLocked(); err != nil {
		store.items[runID] = previous
		log.Printf("could not persist post-merge verification of run %s; will retry: %v", runID, err)
	}
}

// unverifiedMerges returns the visible runs whose post-merge verification failed or is missing.
func (store *agentRunStore) unverifiedMerges(access requestAccess, now time.Time) []agentRun {
	store.mu.Lock()
	defer store.mu.Unlock()
	var runs []agentRun
	for _, run := range store.items {
		if run.MergeAudit != nil && run.MergeAudit.PostMerge != nil &&
			run.MergeAudit.PostMerge.needsAttention(run.MergeAudit.At, now) && access.allows(run.Repository) {
			runs = append(runs, run)
		}
	}
	return runs
}

// postMergeAction is the Action Required row of an unverified merge. Zenchron offers no action: it never reverts or
// advances trust; the owner decides.
func postMergeAction(run agentRun, graph *workGraph) actionRequiredItem {
	audit, check := run.MergeAudit, run.MergeAudit.PostMerge
	status := "Required checks have not succeeded on the merge commit within " + postMergeMissingAfter.String()
	switch {
	case check.State == postMergeFailed:
		status = "Required checks failed on the merge commit"
	case !check.FailedAt.IsZero():
		status = "Required checks failed on the merge commit and are being checked again"
	}
	reason := status + ": " + cmp.Or(check.Reason, check.FailureReason, "no reason recorded") +
		". The work item stays undelivered and the managed runtime keeps the previous trusted revision. Owner: " +
		cmp.Or(audit.DelegatedBy, audit.By) + ". Only the required checks succeeding on this exact commit, for example " +
		"after a re-run, delivers it; a fix forward or a revert needs a new governed merge by someone with merge authority."
	item := actionRequiredItem{ID: "post_merge:" + run.ID + ":" + check.Commit, Kind: actionPostMerge,
		Stage: "Post-merge verification", RunID: run.ID,
		Subject: "PR " + cmp.Or(run.PullRequestURL, "not recorded") + " · merge commit " + check.Commit,
		Reason:  reason, Options: []string{}, CanAct: false,
		ActionBlocker: "Zenchron takes no automatic action: it never reverts a merge or advances trust on its own."}
	if graph != nil {
		item.ObjectiveID, item.ObjectiveTitle, item.PlanRevision, item.GraphID = graph.ObjectiveID, graph.ObjectiveTitle,
			graph.PlanRevision, graph.ID
		item.UnitKey = run.UnitKey
	}
	return item
}
