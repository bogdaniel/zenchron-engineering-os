package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// reconcileRepository observes one repository's open pull requests and the stored ones that left the open list. A
// failure of one pull request is recorded on it and does not stop the others; a failure to list, a changed repository
// ID or revoked access stops this repository for the tick and keeps every record as it was. It returns the parked
// delivery heads whose check runs to read, and the repository's GitHub ID when its open list was read in full, or 0.
func (store *pullRequestObservationStore) reconcileRepository(
	ctx context.Context, tick *observationTick, remote string,
) ([]parkedHead, int64) {
	store.mu.Lock()
	repository, found := store.repositories[remote]
	prefix := strconv.FormatInt(repository.GitHubID, 10) + "/"
	stored := map[int]pullRequestObservation{}
	room := maxObservedPullRequests - len(store.items)
	for key, item := range store.items {
		if strings.HasPrefix(key, prefix) {
			stored[item.Number] = item
		}
		if finished(item) {
			room++
		}
	}
	store.mu.Unlock()
	if !found {
		return nil, 0
	}
	owner, name, _ := githubRepositoryParts(remote)
	pulls, complete, err := tick.listOpen(ctx, owner, name)
	if errors.Is(err, errObservationBudgetSpent) {
		return nil, 0
	}
	if err != nil {
		store.saveRepository(remote, repository.GitHubID, nil, fmt.Errorf("list open pull requests: %w", err))
		return nil, 0
	}
	for _, pull := range pulls {
		if pull.Base.Repo.ID != repository.GitHubID {
			store.saveRepository(remote, repository.GitHubID, nil, repositoryIDMismatch(pull.Base.Repo.ID, repository.GitHubID))
			return nil, 0
		}
	}
	// Pull requests whose last resolution failed go last, so a failing one cannot starve the others of the budget.
	slices.SortStableFunc(pulls, byFailureLast(stored))
	updates := map[int]pullRequestObservation{}
	open := map[int]bool{}
	var problem error
	refused := 0
	for _, pull := range pulls {
		open[pull.Number] = true
		item, known := stored[pull.Number]
		if !known && room == 0 {
			refused++
			continue
		}
		if !known {
			room--
			item = pullRequestObservation{Number: pull.Number, State: "open", Draft: pull.Draft}
		}
		next, err := store.observe(ctx, tick, owner, name, remote, item, known, pull)
		if !known || !reflect.DeepEqual(next, item) {
			updates[pull.Number] = next
		}
		if unauthorized(err) {
			problem = err
			break
		}
	}
	if problem == nil && complete {
		problem = store.observeClosures(ctx, tick, owner, name, repository.GitHubID, stored, open, updates)
	}
	if problem == nil && refused > 0 {
		problem = fmt.Errorf("observation limit of %d pull requests reached; %d open pull requests are not observed",
			maxObservedPullRequests, refused)
	}
	store.saveRepository(remote, repository.GitHubID, updates, problem)
	if problem != nil {
		return nil, 0
	}
	listed := int64(0)
	if complete {
		listed = repository.GitHubID
	}
	return store.parkedHeads(remote, repository.GitHubID, pulls, stored, updates), listed
}

// observe brings one open pull request's record up to date. Its subject is resolved again only when the target, head,
// target tip or producing run changed; a change the budget cannot pay for stays pending until a later tick.
func (store *pullRequestObservationStore) observe(
	ctx context.Context, tick *observationTick, owner, name, remote string, item pullRequestObservation, known bool,
	pull gitHubPullRequest,
) (pullRequestObservation, error) {
	now := time.Now().UTC()
	if known && finished(item) {
		item.History = appendChange(item.History, observedChange{Kind: "reopened", At: now})
	}
	if known && item.Draft != pull.Draft {
		kind := "ready_for_review"
		if pull.Draft {
			kind = "converted_to_draft"
		}
		item.History = appendChange(item.History, observedChange{Kind: kind, At: now})
	}
	item.State, item.Draft = "open", pull.Draft
	base, err := tick.branchTip(ctx, owner, name, pull.Base.Ref)
	if errors.Is(err, errObservationBudgetSpent) {
		return item, nil
	}
	if err != nil {
		item.LastError = observationError(err)
		return item, err
	}
	var producer *agentRun
	if run, published := store.runs.publishedRunForPullRequest(remote, pull.Number); published {
		producer = &run
	}
	kind := subjectChange(item.Current, pull, base, producer)
	if kind == "" || !tick.spend(2) {
		return item, nil
	}
	subject, err := tick.client.pullRequestSubject(ctx, owner, name, pull, base, producer)
	if err != nil {
		item.LastError = observationError(err)
		return item, err
	}
	change := observedChange{Kind: kind, At: subject.ObservedAt}
	if item.Current.Head != "" {
		previous := item.Current
		change.Previous = &previous
	}
	item.Current, item.LastError = subject, ""
	item.History = appendChange(item.History, change)
	return item, nil
}

// subjectChange names why a stored subject no longer describes the pull request, or "" when it still does.
func subjectChange(current reviewSubject, pull gitHubPullRequest, base string, producer *agentRun) string {
	runID, runHead := "", ""
	if producer != nil {
		runID, runHead = producer.ID, producer.CommitSHA
	}
	switch {
	case current.Head == "":
		return "observed"
	case current.Target != pull.Base.Ref:
		return "retargeted"
	case current.Head != pull.Head.SHA:
		return "head_changed"
	case current.Base != base:
		return "base_changed"
	case current.RunID != runID || current.RunHead != runHead:
		return "producer_changed"
	}
	return ""
}

// observeClosures reads each stored open pull request missing from a complete open list, within the budget, and
// records it closed or merged. It is never called for an incomplete list, so a closure is never inferred. A pull
// request of another repository ID stops the repository, as a listed one does, so an empty list cannot skip the pin.
func (store *pullRequestObservationStore) observeClosures(
	ctx context.Context, tick *observationTick, owner, name string, gitHubID int64, stored map[int]pullRequestObservation,
	open map[int]bool, updates map[int]pullRequestObservation,
) error {
	for _, number := range slices.Sorted(maps.Keys(stored)) {
		item := stored[number]
		if open[number] || finished(item) {
			continue
		}
		if !tick.spend(1) {
			return nil
		}
		pull, err := tick.client.pullRequest(ctx, owner, name, number)
		if unauthorized(err) {
			return err
		}
		if err != nil {
			item.LastError = observationError(fmt.Errorf("read pull request: %w", err))
			updates[number] = item
			continue
		}
		if pull.Base.Repo.ID != gitHubID {
			return repositoryIDMismatch(pull.Base.Repo.ID, gitHubID)
		}
		if pull.State != "closed" {
			continue
		}
		item.State, item.LastError = "closed", ""
		if pull.MergedAt != nil {
			item.State = "merged"
		}
		item.History = appendChange(item.History, observedChange{Kind: item.State, At: time.Now().UTC()})
		updates[number] = item
	}
	return nil
}

func repositoryIDMismatch(reported, pinned int64) error {
	return fmt.Errorf("GitHub reports repository ID %d where %d is pinned; observation refused", reported, pinned)
}

// saveRepository applies one repository's observations and its outcome in a single write. In-memory state changes only
// when the write succeeded.
func (store *pullRequestObservationStore) saveRepository(
	remote string, gitHubID int64, updates map[int]pullRequestObservation, problem error,
) {
	store.mu.Lock()
	defer store.mu.Unlock()
	repository, found := store.repositories[remote]
	if !found || repository.GitHubID != gitHubID {
		return
	}
	lastError := observationError(problem)
	if len(updates) == 0 && repository.LastError == lastError {
		return
	}
	if lastError != "" && lastError != repository.LastError {
		log.Printf("pull request observation of %s: %s", remote, lastError)
	}
	repository.LastError = lastError
	repositories := maps.Clone(store.repositories)
	repositories[remote] = repository
	items := maps.Clone(store.items)
	for _, number := range slices.Sorted(maps.Keys(updates)) {
		key := observationKey(gitHubID, number)
		if _, exists := items[key]; !exists && len(items) >= maxObservedPullRequests && !evictOldestFinished(items) {
			continue
		}
		items[key] = updates[number]
	}
	if err := store.persistLocked(repositories, items); err != nil {
		log.Printf("save pull request observations: %v", err)
		return
	}
	store.repositories, store.items = repositories, items
}
