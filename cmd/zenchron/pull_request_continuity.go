package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// graphDelivery is a WorkGraph's pull request (#988), kept apart from its candidates: opener is the integration run
// that created the pull request, whose branch every later round updates; head is the newest run whose candidate that
// branch carries.
type graphDelivery struct {
	opener, head agentRun
}

// delivery returns the pull request an integration unit already published, if any. A run that opened a pull request
// of its own without continuing one (before #988) is not a delivery, so the reviewed one stays the one updated.
func (graph *workGraph) delivery(unit *workUnit, runs map[string]agentRun) (graphDelivery, bool) {
	var delivery graphDelivery
	found := false
	for _, id := range unit.RunIDs {
		run, exists := runs[id]
		if !exists || run.Publication != publicationPublished || run.PullRequestNumber < 1 {
			continue
		}
		switch {
		case !found && run.DeliveryRunID == "":
			delivery, found = graphDelivery{opener: run, head: run}, true
		case found && run.DeliveryRunID == delivery.opener.ID:
			delivery.head = run
		}
	}
	return delivery, found
}

// newestRunForPullRequestLocked returns the newest run on a pull request: after a remediation round (#988) several runs
// share one, and the newest carries the candidate it shows. It requires the run-store lock.
func (store *agentRunStore) newestRunForPullRequestLocked(repository string, number int, published bool) (agentRun, bool) {
	var newest agentRun
	found := false
	for _, item := range store.items {
		if number < 1 || !sameRepository(item.Repository, repository) || item.PullRequestNumber != number ||
			published && item.Publication != publicationPublished {
			continue
		}
		if !found || item.CreatedAt.After(newest.CreatedAt) {
			newest, found = item, true
		}
	}
	return newest, found
}

// archivedRunForPullRequest reads the durable records because the archive index alone omits PR identity.
func (store *agentRunStore) archivedRunForPullRequest(repository string, number int) (agentRun, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	var newest agentRun
	found := false
	for id := range store.archived {
		item, archived, err := store.archivedLocked(id)
		if err != nil {
			return agentRun{}, false, err
		}
		if !archived || !sameRepository(item.Repository, repository) || item.PullRequestNumber != number {
			continue
		}
		if !found || item.CreatedAt.After(newest.CreatedAt) {
			newest, found = item, true
		}
	}
	return newest, found, nil
}

// pullRequestBranch is the branch the run's pull request comes from: its delivery's when the run continues one (#988),
// otherwise its own.
func (run agentRun) pullRequestBranch() string {
	if run.DeliveryRunID == "" {
		return run.Branch
	}
	return workerapi.AgentRunBranch(run.DeliveryRunID)
}

// publishBranch is the branch a publication pushes to when it is not the run's own: the delivery's.
func publishBranch(run agentRun) string {
	if !run.PublishOnly || run.DeliveryRunID == "" {
		return ""
	}
	return run.pullRequestBranch()
}

// continuePullRequest records the pushed candidate on the pull request it continues, once GitHub shows it there.
func (store *agentRunStore) continuePullRequest(ctx context.Context, item agentRun) (string, string, int, string) {
	pull, refusal := store.deliveryPullRequest(ctx, item)
	if refusal == "" && (pull.Head.SHA != item.CommitSHA || !strings.HasPrefix(pull.HTMLURL, "https://github.com/")) {
		refusal = fmt.Sprintf("the branch was pushed, but pull request #%d does not show the candidate yet; retry publication", pull.Number)
	}
	if refusal != "" {
		return publicationPullRequestFailed, truncateUTF8(refusal, 255), 0, ""
	}
	return publicationPublished, "", pull.Number, pull.HTMLURL
}

// deliveryPullRequest reads the pull request a run continues and refuses one Zenchron may no longer update: closed,
// merged, moved to another branch, or showing a commit that is neither the delivery's head nor this candidate (changed
// outside Zenchron). A refusal never falls back to opening a second pull request.
func (store *agentRunStore) deliveryPullRequest(ctx context.Context, item agentRun) (gitHubPullRequest, string) {
	// #992: the opener may be archived once its graph was recovered; an unreadable record refuses, never reopens.
	opener, exists, err := store.anyRun(item.DeliveryRunID)
	owner, repository, isGitHub := githubRepositoryParts(item.Repository)
	if err != nil || !exists || opener.PullRequestNumber < 1 || !isGitHub {
		return gitHubPullRequest{}, "the pull request this candidate continues is no longer known to Zenchron"
	}
	pull, err := store.registry.github.pullRequest(ctx, owner, repository, opener.PullRequestNumber)
	switch {
	case err != nil:
		return pull, fmt.Sprintf("GitHub could not report pull request #%d; publication was not attempted", opener.PullRequestNumber)
	case pull.State != "open" || pull.MergedAt != nil:
		return pull, fmt.Sprintf("pull request #%d is closed or merged; Zenchron does not open a second one for its remediation. "+
			"Recover the WorkGraph or record the supersession explicitly", opener.PullRequestNumber)
	case pull.Head.Ref != workerapi.AgentRunBranch(opener.ID):
		return pull, fmt.Sprintf("pull request #%d no longer comes from its run branch", opener.PullRequestNumber)
	case pull.Head.SHA != item.DeliveryHead && pull.Head.SHA != item.CommitSHA:
		return pull, fmt.Sprintf("pull request #%d was changed outside Zenchron: it shows %s, not %s",
			opener.PullRequestNumber, pull.Head.SHA, item.DeliveryHead)
	}
	pull.Number = opener.PullRequestNumber
	return pull, ""
}
