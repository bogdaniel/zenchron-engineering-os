package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// The pull request observation re-reads the check runs of parked delivery heads (#173) after every repository of the
// tick was listed and observed, so check reads only spend what subjects and closures left of the budget.

const (
	// settledCheckReread is how long a parked head whose check runs all completed waits before it is read again, for a
	// rerun or a late check.
	settledCheckReread   = 10 * time.Minute
	checkReadErrorPrefix = "read check runs: "
)

// checkReadKey names one observed pull request: its repository's pinned GitHub ID and its number.
type checkReadKey struct {
	repositoryID int64
	number       int
}

// checkRead is when a parked head's check runs were last read, and whether every one had completed and was admitted.
type checkRead struct {
	head    string
	at      time.Time
	settled bool
}

// parkedHead is an open delivery pull request whose head is the exact commit of its newest run, a published one.
type parkedHead struct {
	key    checkReadKey
	remote string
	runID  string
	commit string
	target string
}

// parkedHeads returns the listed pull requests whose check runs are re-read: open delivery pull requests whose current
// subject is resolved for this head and target, with no failure other than a check read, produced by the pull
// request's newest run, published at this exact head. A head pushed outside the run and standalone pull requests are
// never read.
func (store *pullRequestObservationStore) parkedHeads(
	remote string, gitHubID int64, pulls []gitHubPullRequest, stored, updates map[int]pullRequestObservation,
) []parkedHead {
	var parked []parkedHead
	for _, pull := range pulls {
		item, found := updates[pull.Number]
		if !found {
			item, found = stored[pull.Number]
		}
		if !found || item.State != "open" || item.Current.Mode != subjectModeDelivery || item.Current.Head != pull.Head.SHA ||
			item.Current.Target != pull.Base.Ref || item.LastError != "" && !strings.HasPrefix(item.LastError, checkReadErrorPrefix) {
			continue
		}
		run, found := store.runs.newestRunForPullRequest(remote, pull.Number)
		if !found || run.Publication != publicationPublished || run.ID != item.Current.RunID ||
			run.CommitSHA != pull.Head.SHA || item.Current.RunHead != run.CommitSHA {
			continue
		}
		parked = append(parked, parkedHead{key: checkReadKey{gitHubID, pull.Number}, remote: remote, runID: run.ID,
			commit: run.CommitSHA, target: pull.Base.Ref})
	}
	return parked
}

// observeChecks reads the check runs of the parked heads that are due, never read or unsettled first and then least
// recently read, one call each from what is left of the tick's budget, and admits completed ones through the run
// store's admitCheckRun. listed are the repositories whose open pull requests were listed this tick.
func (store *pullRequestObservationStore) observeChecks(
	ctx context.Context, tick *observationTick, parked []parkedHead, listed map[int64]bool,
) {
	stopped := map[int64]bool{}
	for _, head := range store.dueHeads(parked, listed) {
		if ctx.Err() != nil {
			return
		}
		if stopped[head.key.repositoryID] {
			continue
		}
		if !tick.spend(1) {
			return
		}
		settled, err := store.admitChecks(ctx, tick.client, head)
		if unauthorized(err) {
			stopped[head.key.repositoryID] = true
			store.saveRepository(head.remote, head.key.repositoryID, nil, fmt.Errorf("read check runs: %w", err))
			continue
		}
		if throttled(err) {
			// ponytail: a refusal or rate limit stops the repository's reads for this tick; honour Retry-After if it recurs.
			stopped[head.key.repositoryID] = true
		}
		store.recordCheckRead(head, settled, err)
	}
}

// dueHeads forgets the reads of pull requests no longer parked in a listed repository and orders the heads to read.
// A settled head is due again only after settledCheckReread.
// ponytail: an unsettled head (pending checks, none at all, or a failed read) is read every tick from the leftover
// budget; back off per head if many parked pull requests have no CI.
func (store *pullRequestObservationStore) dueHeads(parked []parkedHead, listed map[int64]bool) []parkedHead {
	store.mu.Lock()
	defer store.mu.Unlock()
	now := store.now()
	current := map[checkReadKey]bool{}
	for _, head := range parked {
		current[head.key] = true
	}
	maps.DeleteFunc(store.checkReads, func(key checkReadKey, _ checkRead) bool {
		return listed[key.repositoryID] && !current[key]
	})
	last := func(head parkedHead) checkRead {
		read := store.checkReads[head.key]
		if read.head != head.commit {
			return checkRead{}
		}
		return read
	}
	due := slices.DeleteFunc(slices.Clone(parked), func(head parkedHead) bool {
		read := last(head)
		return read.settled && now.Sub(read.at) < settledCheckReread
	})
	slices.SortStableFunc(due, func(left, right parkedHead) int {
		a, b := last(left), last(right)
		if a.settled != b.settled {
			if a.settled {
				return 1
			}
			return -1
		}
		return cmp.Or(a.at.Compare(b.at), cmp.Compare(left.key.repositoryID, right.key.repositoryID),
			cmp.Compare(left.key.number, right.key.number))
	})
	return due
}

// admitChecks reads the first page of the head's check runs and admits each completed one. It admits nothing when
// GitHub answers with a check run of another commit. The head is settled when it has check runs, all on the page, all
// completed and admitted or deliberately ignored.
// ponytail: one page of 100; more check runs are an error and the head stays unsettled. Paginate if a repository runs
// more than 100.
func (store *pullRequestObservationStore) admitChecks(ctx context.Context, client gitHubClient, head parkedHead) (bool, error) {
	owner, name, _ := githubRepositoryParts(head.remote)
	reports, total, err := client.commitCheckRunsPage(ctx, owner, name, head.commit, 1)
	if err != nil {
		return false, err
	}
	for _, report := range reports {
		if report.HeadSHA != head.commit {
			return false, fmt.Errorf("GitHub returned a check run of commit %.12s for %.12s", report.HeadSHA, head.commit)
		}
	}
	settled := len(reports) > 0
	var problem error
	if total > len(reports) {
		settled, problem = false, fmt.Errorf("only %d of %d check runs were read", len(reports), total)
	}
	for _, report := range reports {
		if report.Status != "completed" {
			settled = false
			continue
		}
		outcome, status := store.runs.admitCheckRun(head.runID, report)
		switch {
		case status == http.StatusNotFound || status == http.StatusConflict || outcome == deferredOutcome:
			// The run was archived or moved to another commit; the next tick's gate decides again.
			return false, nil
		case status != 0:
			return false, fmt.Errorf("admit check %q: %s", report.Name, outcome)
		case outcome == checkLimitReached:
			settled, problem = false, fmt.Errorf("the run holds the maximum of %d checks; %q is not recorded", maxRunChecks, report.Name)
		case outcome == checkNotAdmissible:
			settled, problem = false, fmt.Errorf("check run %d is not admissible", report.ID)
		}
	}
	return settled, problem
}

// recordCheckRead remembers the read in memory and records its failure on the pull request, or clears an earlier
// check read failure. A subject failure on the record is left as it is: it is not this read's to clear.
func (store *pullRequestObservationStore) recordCheckRead(head parkedHead, settled bool, problem error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.checkReads[head.key] = checkRead{head: head.commit, at: store.now(), settled: settled && problem == nil}
	key := observationKey(head.key.repositoryID, head.key.number)
	item, found := store.items[key]
	if !found || item.LastError != "" && !strings.HasPrefix(item.LastError, checkReadErrorPrefix) {
		return
	}
	lastError := ""
	if problem != nil {
		lastError = observationError(fmt.Errorf(checkReadErrorPrefix+"%w", problem))
	}
	if item.LastError == lastError {
		return
	}
	item.LastError = lastError
	items := maps.Clone(store.items)
	items[key] = item
	if err := store.persistLocked(store.repositories, items); err != nil {
		log.Printf("save pull request observations: %v", err)
		return
	}
	store.items = items
}

func throttled(err error) bool {
	var httpErr gitHubHTTPError
	return errors.As(err, &httpErr) &&
		(httpErr.statusCode == http.StatusForbidden || httpErr.statusCode == http.StatusTooManyRequests)
}
