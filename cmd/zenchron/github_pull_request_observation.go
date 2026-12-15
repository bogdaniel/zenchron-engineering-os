package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The observation's bounds. Every GitHub request of a tick, listing included, spends from one call budget, so a tick
// costs at most maxPullRequestObservationCalls requests of the shared GitHub quota (1,800 an hour at one tick a minute).
// ponytail: fixed budget without conditional requests or Retry-After; add ETags (304s are free) if the quota is strained.
const (
	maxPullRequestObservationCalls = 30
	maxObservedPullRequestPages    = 5
	maxObservedPullRequests        = 500
	maxObservedRepositories        = 20
	maxObservationHistory          = 10
	maxObservationErrorSize        = 255
	pullRequestObservationTimeout  = 30 * time.Second
)

var errObservationBudgetSpent = errors.New("the GitHub call budget of this tick is spent")

// observedChange is one change the observation saw. Previous is the subject it replaced, when the change replaced one.
type observedChange struct {
	Kind     string         `json:"kind"`
	At       time.Time      `json:"at"`
	Previous *reviewSubject `json:"previous,omitempty"`
}

// pullRequestObservation is what the host last observed of one pull request. Current is empty until a subject resolved;
// LastError is the latest failure of this pull request alone.
type pullRequestObservation struct {
	Number    int              `json:"number"`
	State     string           `json:"state"`
	Draft     bool             `json:"draft"`
	Current   reviewSubject    `json:"current"`
	History   []observedChange `json:"history,omitempty"`
	LastError string           `json:"last_error,omitempty"`
}

// observedRepository is a repository in scope: GitHubID is pinned when it is first observed, and ProjectIDs are the
// product-linked projects that brought it into scope.
type observedRepository struct {
	GitHubID   int64    `json:"github_id"`
	ProjectIDs []string `json:"project_ids"`
	LastError  string   `json:"last_error,omitempty"`
}

type pullRequestObservationState struct {
	Version      int                               `json:"version"`
	Repositories map[string]observedRepository     `json:"repositories"`
	Items        map[string]pullRequestObservation `json:"items"`
}

// pullRequestObservationStore is the only poller of GitHub pull requests (#1015). Lock order: mu is never held while
// calling GitHub, the product store or the run store; those take their own locks with mu released.
type pullRequestObservationStore struct {
	mu           sync.Mutex
	path         string
	repositories map[string]observedRepository // key: lowercase github.com/owner/name
	items        map[string]pullRequestObservation
	products     *productStore
	runs         *agentRunStore
	rotation     int
	checkReads   map[checkReadKey]checkRead // in memory: a restart costs one more read of each parked head
	access       *accessPolicy              // nil without a policy: routed check failures are then unenforced
	now          func() time.Time
}

func observationKey(repositoryID int64, number int) string {
	return strconv.FormatInt(repositoryID, 10) + "/" + strconv.Itoa(number)
}

func openPullRequestObservationStore(path string, products *productStore, runs *agentRunStore) (*pullRequestObservationStore, error) {
	store := &pullRequestObservationStore{path: path, repositories: map[string]observedRepository{},
		items: map[string]pullRequestObservation{}, products: products, runs: runs, checkReads: map[checkReadKey]checkRead{},
		now: time.Now}
	var state pullRequestObservationState
	exists, err := loadStateFile(path, &state)
	if err != nil {
		return nil, fmt.Errorf("load pull request observations: %w", err)
	}
	if !exists {
		return store, nil
	}
	if err := state.validate(); err != nil {
		return nil, fmt.Errorf("load pull request observations: %w", err)
	}
	store.repositories, store.items = state.Repositories, state.Items
	return store, nil
}

func (state pullRequestObservationState) validate() error {
	if state.Version != stateFileVersion || state.Repositories == nil || state.Items == nil {
		return errors.New("unsupported or invalid state")
	}
	if len(state.Repositories) > maxObservedRepositories || len(state.Items) > maxObservedPullRequests {
		return errors.New("state exceeds the observation limits")
	}
	for remote, repository := range state.Repositories {
		if _, _, ok := githubRepositoryParts(remote); !ok || remote != strings.ToLower(remote) ||
			repository.GitHubID < 1 || len(repository.ProjectIDs) == 0 {
			return fmt.Errorf("invalid repository %q", remote)
		}
	}
	for key, item := range state.Items {
		repositoryID, number, found := strings.Cut(key, "/")
		id, err := strconv.ParseInt(repositoryID, 10, 64)
		if !found || err != nil || id < 1 || number != strconv.Itoa(item.Number) || item.Number < 1 ||
			!slices.Contains([]string{"open", "closed", "merged"}, item.State) || len(item.History) > maxObservationHistory {
			return fmt.Errorf("invalid pull request %q", key)
		}
	}
	return nil
}

// linkedProjects returns each project an active product links, with the repository recorded when it was linked, or ""
// when none was recorded.
func (store *productStore) linkedProjects() map[string]string {
	store.mu.RLock()
	defer store.mu.RUnlock()
	linked := map[string]string{}
	for _, item := range store.items {
		if !item.active() {
			continue
		}
		for _, id := range item.RepositoryIDs {
			if linked[id] == "" {
				linked[id] = item.AccessRepositories[id]
			}
		}
	}
	return linked
}

// observationTick is one reconcile's GitHub budget and its cache of target tips.
type observationTick struct {
	client gitHubClient
	calls  int
	tips   map[string]string
}

func (tick *observationTick) spend(calls int) bool {
	if tick.calls < calls {
		return false
	}
	tick.calls -= calls
	return true
}

func (tick *observationTick) branchTip(ctx context.Context, owner, name, ref string) (string, error) {
	key := owner + "/" + name + "\x00" + ref
	if tip, cached := tick.tips[key]; cached {
		return tip, nil
	}
	if !tick.spend(1) {
		return "", errObservationBudgetSpent
	}
	tip, err := tick.client.branchTip(ctx, owner, name, ref)
	if err != nil {
		return "", err
	}
	tick.tips[key] = tip
	return tip, nil
}

// listOpen reads the open pull requests through the shared pager, spending one call per page it requests.
func (tick *observationTick) listOpen(ctx context.Context, owner, name string) ([]gitHubPullRequest, bool, error) {
	if !tick.spend(1) {
		return nil, false, errObservationBudgetSpent
	}
	var pulls []gitHubPullRequest
	spent := false
	complete, err := tick.client.pagePullRequests(ctx, owner, name, "open", maxObservedPullRequestPages,
		func(page []gitHubPullRequest) bool {
			pulls = append(pulls, page...)
			if len(page) == 100 && !tick.spend(1) {
				spent = true
				return false
			}
			return true
		})
	if err == nil && spent {
		err = errObservationBudgetSpent
	}
	return pulls, complete, err
}

// reconcile observes every repository in scope once, then re-reads the check runs of parked delivery heads with what is
// left of the tick's call budget, within its deadline.
func (store *pullRequestObservationStore) reconcile(ctx context.Context) {
	client := store.runs.registry.github
	if !client.authConfigured() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, pullRequestObservationTimeout)
	defer cancel()
	tick := &observationTick{client: client, calls: maxPullRequestObservationCalls, tips: map[string]string{}}
	store.refreshScope(ctx, tick)
	store.mu.Lock()
	remotes := slices.Sorted(maps.Keys(store.repositories))
	// Each tick starts at the next repository, so a busy one cannot starve the rest of the budget forever.
	store.rotation++
	start := store.rotation
	store.mu.Unlock()
	var parked []parkedHead
	listed := map[int64]bool{}
	for index := range remotes {
		if ctx.Err() != nil || tick.calls == 0 {
			break
		}
		heads, repositoryID := store.reconcileRepository(ctx, tick, remotes[(start+index)%len(remotes)])
		parked = append(parked, heads...)
		listed[repositoryID] = repositoryID != 0
	}
	store.observeChecks(ctx, tick, parked, listed)
	store.routeFailedChecks(ctx, tick, parked)
}

// refreshScope keeps a repository in scope while an active product links one of its projects, whether or not a worker
// is online, and pins the GitHub ID of a repository entering scope.
func (store *pullRequestObservationStore) refreshScope(ctx context.Context, tick *observationTick) {
	linked := store.products.linkedProjects()
	for projectID, remote := range linked {
		if remote == "" {
			remote, _ = store.runs.registry.repositoryOf(projectID)
		}
		linked[projectID] = strings.ToLower(remote)
	}
	store.mu.Lock()
	current := maps.Clone(store.repositories)
	store.mu.Unlock()
	next := map[string]observedRepository{}
	covered := map[string]bool{}
	for remote, repository := range current {
		// A project leaves a repository when it is unlinked or now resolves to another remote; one that resolves to no
		// remote (its worker is gone) stays. ponytail: a project linked by an alias of the covering remote (a renamed
		// repository) is resolved again every tick for one call; record the linked remote per project if that shows.
		repository.ProjectIDs = slices.DeleteFunc(slices.Clone(repository.ProjectIDs), func(id string) bool {
			want, kept := linked[id]
			return !kept || (want != "" && want != remote)
		})
		if len(repository.ProjectIDs) == 0 {
			continue
		}
		next[remote] = repository
		for _, id := range repository.ProjectIDs {
			covered[id] = true
		}
	}
	for _, projectID := range slices.Sorted(maps.Keys(linked)) {
		if covered[projectID] {
			continue
		}
		remote := linked[projectID]
		owner, name, isGitHub := githubRepositoryParts(remote)
		if !isGitHub {
			continue
		}
		if repository, found := next[remote]; found {
			repository.ProjectIDs = append(repository.ProjectIDs, projectID)
			next[remote] = repository
			continue
		}
		if len(next) >= maxObservedRepositories {
			log.Printf("pull request observation refuses %s: at most %d repositories are observed", remote, maxObservedRepositories)
			continue
		}
		if !tick.spend(1) {
			break
		}
		// ponytail: trust on first use; the ID pinned here detects a later replacement, not a wrong first remote.
		id, err := tick.client.repositoryID(ctx, owner, name)
		if err != nil || id < 1 {
			log.Printf("pull request observation could not pin the GitHub ID of %s: %v", remote, err)
			continue
		}
		if same := remoteWithGitHubID(next, id); same != "" {
			repository := next[same]
			repository.ProjectIDs = append(repository.ProjectIDs, projectID)
			next[same] = repository
			continue
		}
		next[remote] = observedRepository{GitHubID: id, ProjectIDs: []string{projectID}}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if reflect.DeepEqual(next, store.repositories) {
		return
	}
	items := maps.Clone(store.items)
	for remote, repository := range store.repositories {
		if _, kept := next[remote]; kept {
			continue
		}
		if remoteWithGitHubID(next, repository.GitHubID) != "" {
			continue
		}
		prefix := strconv.FormatInt(repository.GitHubID, 10) + "/"
		maps.DeleteFunc(items, func(key string, _ pullRequestObservation) bool { return strings.HasPrefix(key, prefix) })
	}
	if err := store.persistLocked(next, items); err != nil {
		log.Printf("save pull request observations: %v", err)
		return
	}
	store.repositories, store.items = next, items
}

func remoteWithGitHubID(repositories map[string]observedRepository, id int64) string {
	for remote, repository := range repositories {
		if repository.GitHubID == id {
			return remote
		}
	}
	return ""
}

func (store *pullRequestObservationStore) persistLocked(
	repositories map[string]observedRepository, items map[string]pullRequestObservation,
) error {
	return writeStateFile(store.path, pullRequestObservationState{Version: stateFileVersion,
		Repositories: repositories, Items: items})
}

func observationError(err error) string {
	if err == nil {
		return ""
	}
	return truncateUTF8(err.Error(), maxObservationErrorSize)
}

func unauthorized(err error) bool {
	var httpErr gitHubHTTPError
	return errors.As(err, &httpErr) && httpErr.statusCode == http.StatusUnauthorized
}

func finished(item pullRequestObservation) bool { return item.State != "open" }

func lastObservedAt(item pullRequestObservation) time.Time {
	if len(item.History) == 0 {
		return time.Time{}
	}
	return item.History[len(item.History)-1].At
}

func appendChange(history []observedChange, change observedChange) []observedChange {
	history = append(slices.Clone(history), change)
	return history[max(0, len(history)-maxObservationHistory):]
}

// evictOldestFinished drops the closed or merged record observed longest ago, reporting whether one existed.
func evictOldestFinished(items map[string]pullRequestObservation) bool {
	oldest := ""
	for key, item := range items {
		if finished(item) && (oldest == "" || lastObservedAt(item).Before(lastObservedAt(items[oldest]))) {
			oldest = key
		}
	}
	if oldest == "" {
		return false
	}
	delete(items, oldest)
	return true
}

func byFailureLast(stored map[int]pullRequestObservation) func(left, right gitHubPullRequest) int {
	return func(left, right gitHubPullRequest) int {
		failed := func(pull gitHubPullRequest) int {
			if stored[pull.Number].LastError != "" {
				return 1
			}
			return 0
		}
		return cmp.Compare(failed(left), failed(right))
	}
}
