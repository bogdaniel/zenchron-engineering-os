package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	observedProject  = "0123456789abcdef0123456789abcdef"
	observedProduct  = "fedcba9876543210fedcba9876543210"
	observedRemote   = "github.com/acme/widget"
	observedGitHubID = 42
	otherGitHubID    = 77
)

func sha(character string) string { return strings.Repeat(character, 40) }

type fakeObservedPull struct {
	number int
	head   string
	target string
	draft  bool
}

// observationGitHub is a fake GitHub for one repository, acme/widget. A tree and a merge base exist for every head.
type observationGitHub struct {
	mu         sync.Mutex
	repoID     int64
	otherID    int64
	pullRepoID int64
	pulls      []fakeObservedPull
	finished   map[int]string
	branches   map[string]string
	listStatus int
	oversized  map[string]bool
	unrelated  map[string]bool
	calls      map[string]int
	// checks are the check runs of a commit; checkStatus fails a commit's reads; checkTotal overrides total_count.
	checks      map[string][]map[string]any
	checkStatus map[string]int
	checkTotal  map[string]int
	checkReads  map[string]int
	// rules are the required status checks the rulesets of a branch name, as {"context", "integration_id"} records.
	rules      map[string][]map[string]any
	ruleStatus int
}

func treeOf(head string) string      { return "e" + head[1:] }
func mergeBaseOf(head string) string { return "d" + head[1:] }

func (fake *observationGitHub) serve(w http.ResponseWriter, r *http.Request) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if r.URL.Path == "/repos/acme/other" {
		fake.calls["repository"]++
		_ = json.NewEncoder(w).Encode(map[string]int64{"id": fake.otherID})
		return
	}
	if r.URL.Path == "/repos/acme/other/pulls" {
		fake.calls["other list"]++
		_ = json.NewEncoder(w).Encode([]any{})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/repos/acme/widget")
	switch {
	case path == "":
		fake.calls["repository"]++
		_ = json.NewEncoder(w).Encode(map[string]int64{"id": fake.repoID})
	case path == "/pulls":
		fake.calls["list"]++
		if fake.listStatus != 0 {
			w.WriteHeader(fake.listStatus)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		records := []map[string]any{}
		for index := (page - 1) * 100; index < min(page*100, len(fake.pulls)); index++ {
			records = append(records, fake.pullJSON(fake.pulls[index], "open"))
		}
		_ = json.NewEncoder(w).Encode(records)
	case strings.HasPrefix(path, "/pulls/"):
		fake.calls["pull"]++
		number, _ := strconv.Atoi(strings.TrimPrefix(path, "/pulls/"))
		record := fake.pullJSON(fakeObservedPull{number: number, head: sha("b"), target: "main"}, "open")
		if state := fake.finished[number]; state != "" {
			record["state"] = "closed"
			if state == "merged" {
				record["merged_at"] = time.Now().UTC()
			}
		}
		_ = json.NewEncoder(w).Encode(record)
	case strings.HasPrefix(path, "/rules/branches/"):
		fake.calls["rules"]++
		if fake.ruleStatus != 0 {
			w.WriteHeader(fake.ruleStatus)
			return
		}
		required := fake.rules[strings.TrimPrefix(path, "/rules/branches/")]
		if len(required) == 0 {
			_ = json.NewEncoder(w).Encode([]any{})
			return
		}
		_ = json.NewEncoder(w).Encode([]any{map[string]any{"type": "required_status_checks",
			"parameters": map[string]any{"required_status_checks": required}}})
	case strings.HasPrefix(path, "/branches/"):
		fake.calls["branch"]++
		tip, ok := fake.branches[strings.TrimPrefix(path, "/branches/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"commit": map[string]string{"sha": tip}})
	case strings.HasPrefix(path, "/commits/") && strings.HasSuffix(path, "/check-runs"):
		commit := strings.TrimSuffix(strings.TrimPrefix(path, "/commits/"), "/check-runs")
		fake.calls["checks"]++
		fake.checkReads[commit]++
		if status := fake.checkStatus[commit]; status != 0 {
			w.WriteHeader(status)
			return
		}
		runs := append([]map[string]any{}, fake.checks[commit]...)
		total := cmp.Or(fake.checkTotal[commit], len(runs))
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": total, "check_runs": runs})
	case strings.HasPrefix(path, "/git/commits/"):
		fake.calls["commit"]++
		head := strings.TrimPrefix(path, "/git/commits/")
		_ = json.NewEncoder(w).Encode(map[string]any{"sha": head, "tree": map[string]string{"sha": treeOf(head)}})
	case strings.HasPrefix(path, "/compare/"):
		fake.calls["compare"]++
		_, head, _ := strings.Cut(strings.TrimPrefix(path, "/compare/"), "...")
		switch {
		case fake.oversized[head]:
			_, _ = w.Write([]byte(strings.Repeat(" ", maxGitHubResponseSize+1)))
		case fake.unrelated[head]:
			http.NotFound(w, r)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"merge_base_commit": map[string]string{"sha": mergeBaseOf(head)}})
		}
	default:
		http.NotFound(w, r)
	}
}

func (fake *observationGitHub) pullJSON(pull fakeObservedPull, state string) map[string]any {
	return map[string]any{"number": pull.number, "state": state, "draft": pull.draft,
		"head": map[string]any{"ref": "feature", "sha": pull.head},
		"base": map[string]any{"ref": pull.target, "repo": map[string]int64{"id": fake.pullRepoID}}}
}

type observationHarness struct {
	t        *testing.T
	fake     *observationGitHub
	registry *workerRegistry
	products *productStore
	runs     *agentRunStore
	store    *pullRequestObservationStore
	path     string
}

func newObservationHarness(t *testing.T) *observationHarness {
	t.Helper()
	fake := &observationGitHub{repoID: observedGitHubID, otherID: otherGitHubID, pullRepoID: observedGitHubID, finished: map[int]string{},
		branches: map[string]string{"main": sha("a")}, oversized: map[string]bool{}, unrelated: map[string]bool{},
		calls: map[string]int{}, checks: map[string][]map[string]any{}, checkStatus: map[string]int{}, checkTotal: map[string]int{},
		checkReads: map[string]int{}, rules: map[string][]map[string]any{}}
	server := httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(server.Close)
	registry := newWorkerRegistry()
	registry.github.apiURL, registry.github.token = server.URL, "token"
	products := newProductStore()
	now := time.Now().UTC()
	products.items[observedProduct] = product{ID: observedProduct, Name: "Widget", RepositoryIDs: []string{observedProject},
		AccessRepositories: map[string]string{observedProject: observedRemote}, CreatedAt: now, UpdatedAt: now}
	harness := &observationHarness{t: t, fake: fake, registry: registry, products: products,
		runs: newAgentRunStore(registry, newAgentProfileStore()), path: filepath.Join(t.TempDir(), "pull-request-observations.json")}
	harness.reopen()
	return harness
}

func (harness *observationHarness) reopen() {
	harness.t.Helper()
	store, err := openPullRequestObservationStore(harness.path, harness.products, harness.runs)
	if err != nil {
		harness.t.Fatal(err)
	}
	harness.store = store
}

func (harness *observationHarness) tick() { harness.store.reconcile(context.Background()) }

func (harness *observationHarness) setPulls(pulls ...fakeObservedPull) {
	harness.fake.mu.Lock()
	defer harness.fake.mu.Unlock()
	harness.fake.pulls = pulls
}

func (harness *observationHarness) withFake(change func(*observationGitHub)) {
	harness.fake.mu.Lock()
	defer harness.fake.mu.Unlock()
	change(harness.fake)
}

// finish closes or merges a pull request on the fake GitHub and drops it from the open list.
func (harness *observationHarness) finish(number int, state string) {
	harness.withFake(func(fake *observationGitHub) {
		fake.finished[number] = state
		fake.pulls = nil
	})
}

func (harness *observationHarness) calls(kind string) int {
	harness.fake.mu.Lock()
	defer harness.fake.mu.Unlock()
	return harness.fake.calls[kind]
}

func (harness *observationHarness) totalCalls() int {
	harness.fake.mu.Lock()
	defer harness.fake.mu.Unlock()
	total := 0
	for _, count := range harness.fake.calls {
		total += count
	}
	return total
}

func (harness *observationHarness) item(number int) (pullRequestObservation, bool) {
	harness.store.mu.Lock()
	defer harness.store.mu.Unlock()
	item, found := harness.store.items[observationKey(observedGitHubID, number)]
	return item, found
}

func (harness *observationHarness) mustItem(number int) pullRequestObservation {
	harness.t.Helper()
	item, found := harness.item(number)
	if !found {
		harness.t.Fatalf("pull request #%d is not observed", number)
	}
	return item
}

func (harness *observationHarness) repository() (observedRepository, bool) {
	harness.store.mu.Lock()
	defer harness.store.mu.Unlock()
	repository, found := harness.store.repositories[observedRemote]
	return repository, found
}

func lastChange(item pullRequestObservation) observedChange {
	if len(item.History) == 0 {
		return observedChange{}
	}
	return item.History[len(item.History)-1]
}

func TestObservationRecordsAnObservedStandalonePullRequest(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	item := harness.mustItem(1)
	want := reviewSubject{Target: "main", Mode: subjectModeStandalone, Head: sha("b"), Base: sha("a"),
		MergeBase: mergeBaseOf(sha("b")), Tree: treeOf(sha("b"))}
	got := item.Current
	got.ObservedAt = time.Time{}
	if got != want || item.State != "open" || item.LastError != "" || len(item.History) != 1 ||
		item.History[0].Kind != "observed" || item.History[0].Previous != nil {
		t.Fatalf("observation = %#v", item)
	}
	if repository, _ := harness.repository(); repository.GitHubID != observedGitHubID || repository.LastError != "" {
		t.Fatalf("repository = %#v", repository)
	}
}

func TestObservationCoalescesAnUnchangedPullRequest(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	commits, compares := harness.calls("commit"), harness.calls("compare")
	harness.tick()
	if harness.calls("commit") != commits || harness.calls("compare") != compares || len(harness.mustItem(1).History) != 1 {
		t.Fatalf("an unchanged pull request was resolved again: commits %d->%d compares %d->%d history %d",
			commits, harness.calls("commit"), compares, harness.calls("compare"), len(harness.mustItem(1).History))
	}
}

func TestObservationSupersedesTheOldHeadOnSynchronize(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	harness.setPulls(fakeObservedPull{number: 1, head: sha("c"), target: "main"})
	harness.tick()
	item := harness.mustItem(1)
	change := lastChange(item)
	if item.Current.Head != sha("c") || len(item.History) != 2 || change.Kind != "head_changed" ||
		change.Previous == nil || change.Previous.Head != sha("b") {
		t.Fatalf("synchronize observation = %#v", item)
	}
	for index := range maxObservationHistory + 3 {
		harness.setPulls(fakeObservedPull{number: 1, head: fmt.Sprintf("%040x", index+1), target: "main"})
		harness.tick()
	}
	if item := harness.mustItem(1); len(item.History) != maxObservationHistory || lastChange(item).Kind != "head_changed" {
		t.Fatalf("history kept %d entries, want the newest %d", len(item.History), maxObservationHistory)
	}
}

func TestObservationRecordsABaseMoveWithoutAHeadChange(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	harness.withFake(func(fake *observationGitHub) { fake.branches["main"] = sha("9") })
	harness.tick()
	item := harness.mustItem(1)
	change := lastChange(item)
	if item.Current.Base != sha("9") || item.Current.Head != sha("b") || change.Kind != "base_changed" ||
		change.Previous == nil || change.Previous.Base != sha("a") {
		t.Fatalf("base move observation = %#v", item)
	}
}

func TestObservationTransitions(t *testing.T) {
	open := fakeObservedPull{number: 1, head: sha("b"), target: "main"}
	draft := open
	draft.draft = true
	retargeted := open
	retargeted.target = "release"
	for _, test := range []struct {
		name    string
		initial fakeObservedPull
		step    func(*observationHarness)
		kind    string
		state   string
	}{
		{name: "ready for review", initial: draft, step: func(h *observationHarness) { h.setPulls(open) },
			kind: "ready_for_review", state: "open"},
		{name: "converted to draft", initial: open, step: func(h *observationHarness) { h.setPulls(draft) },
			kind: "converted_to_draft", state: "open"},
		{name: "closed", initial: open, step: func(h *observationHarness) { h.finish(1, "closed") },
			kind: "closed", state: "closed"},
		{name: "merged", initial: open, step: func(h *observationHarness) { h.finish(1, "merged") },
			kind: "merged", state: "merged"},
		{name: "reopened", initial: open, step: func(h *observationHarness) {
			h.finish(1, "closed")
			h.tick()
			h.setPulls(open)
		}, kind: "reopened", state: "open"},
		{name: "retargeted", initial: open, step: func(h *observationHarness) {
			h.withFake(func(fake *observationGitHub) { fake.branches["release"] = sha("7") })
			h.setPulls(retargeted)
		}, kind: "retargeted", state: "open"},
	} {
		t.Run(test.name, func(t *testing.T) {
			harness := newObservationHarness(t)
			harness.setPulls(test.initial)
			harness.tick()
			before := len(harness.mustItem(1).History)
			test.step(harness)
			harness.tick()
			item := harness.mustItem(1)
			if lastChange(item).Kind != test.kind || item.State != test.state || item.Draft != (test.kind == "converted_to_draft") {
				t.Fatalf("observation = %#v", item)
			}
			if test.name != "reopened" && len(item.History) != before+1 {
				t.Fatalf("history grew from %d to %d, want exactly one transition", before, len(item.History))
			}
			if test.kind == "retargeted" && (item.Current.Target != "release" || item.Current.Base != sha("7") ||
				lastChange(item).Previous.Target != "main") {
				t.Fatalf("retargeted subject = %#v", item)
			}
		})
	}
}

func TestObservationClassifiesOnlyPublishedRunsAsDelivery(t *testing.T) {
	harness := newObservationHarness(t)
	harness.runs.items["run-1"] = agentRun{ID: "run-1", Repository: "github.com/Acme/Widget", PullRequestNumber: 1,
		Branch: "zenchron/agent-run/run-1", CommitSHA: sha("c"), CreatedAt: time.Now().UTC()}
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	if item := harness.mustItem(1); item.Current.Mode != subjectModeStandalone || item.Current.RunID != "" {
		t.Fatalf("an unpublished run made the pull request a delivery: %#v", item.Current)
	}
	published := harness.runs.items["run-1"]
	published.Publication = publicationPublished
	harness.runs.items["run-1"] = published
	harness.tick()
	item := harness.mustItem(1)
	// A head pushed outside the run is recorded beside the run's head, never relabelled standalone.
	if item.Current.Mode != subjectModeDelivery || item.Current.RunID != "run-1" || item.Current.RunHead != sha("c") ||
		item.Current.Head != sha("b") || lastChange(item).Kind != "producer_changed" {
		t.Fatalf("delivery observation = %#v", item)
	}
}

func TestObservationIsolatesAFailingPullRequest(t *testing.T) {
	harness := newObservationHarness(t)
	harness.withFake(func(fake *observationGitHub) {
		fake.oversized[sha("1")], fake.unrelated[sha("3")] = true, true
	})
	harness.setPulls(fakeObservedPull{number: 1, head: sha("1"), target: "main"},
		fakeObservedPull{number: 2, head: sha("2"), target: "main"},
		fakeObservedPull{number: 3, head: sha("3"), target: "main"})
	harness.tick()
	oversized, healthy, unrelated := harness.mustItem(1), harness.mustItem(2), harness.mustItem(3)
	if !strings.Contains(oversized.LastError, "size limit") || oversized.Current.Head != "" ||
		!strings.Contains(unrelated.LastError, "404") || unrelated.Current.Head != "" {
		t.Fatalf("failing pull requests = %#v / %#v", oversized, unrelated)
	}
	if healthy.Current.Head != sha("2") || healthy.LastError != "" {
		t.Fatalf("a failing pull request blocked its neighbour: %#v", healthy)
	}
	if repository, _ := harness.repository(); repository.LastError != "" {
		t.Fatalf("a per-PR failure was recorded on the repository: %q", repository.LastError)
	}
	harness.withFake(func(fake *observationGitHub) { delete(fake.oversized, sha("1")) })
	harness.tick()
	if item := harness.mustItem(1); item.Current.Head != sha("1") || item.LastError != "" {
		t.Fatalf("a recovered pull request was not resolved: %#v", item)
	}
}

func TestObservationKeepsRecordsWhenGitHubRefusesTheRepository(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			harness := newObservationHarness(t)
			harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
			harness.tick()
			before := harness.mustItem(1)
			harness.withFake(func(fake *observationGitHub) { fake.listStatus = status })
			harness.finish(1, "merged")
			harness.tick()
			repository, _ := harness.repository()
			after := harness.mustItem(1)
			if !strings.Contains(repository.LastError, strconv.Itoa(status)) || after.State != "open" ||
				after.Current != before.Current || len(after.History) != len(before.History) || harness.calls("pull") != 0 {
				t.Fatalf("after HTTP %d: repository %#v, item %#v, closure lookups %d", status, repository, after, harness.calls("pull"))
			}
			harness.withFake(func(fake *observationGitHub) { fake.listStatus = 0 })
			harness.tick()
			if repository, _ := harness.repository(); repository.LastError != "" || harness.mustItem(1).State != "merged" {
				t.Fatalf("observation did not recover: %#v %#v", repository, harness.mustItem(1))
			}
		})
	}
}

func TestObservationDoesNotInferClosureFromAnIncompleteList(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	var many []fakeObservedPull
	for number := 2; number <= maxObservedPullRequestPages*100+2; number++ {
		many = append(many, fakeObservedPull{number: number, head: fmt.Sprintf("%040x", number), target: "main"})
	}
	harness.finish(1, "closed")
	harness.setPulls(many...)
	harness.tick()
	if item := harness.mustItem(1); item.State != "open" || harness.calls("pull") != 0 {
		t.Fatalf("an incomplete list closed a pull request: %#v, lookups %d", item, harness.calls("pull"))
	}
}

func TestObservationRefusesAChangedRepositoryID(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	before := harness.mustItem(1)
	harness.withFake(func(fake *observationGitHub) { fake.pullRepoID = observedGitHubID + 1 })
	harness.setPulls(fakeObservedPull{number: 1, head: sha("c"), target: "main"})
	harness.tick()
	repository, _ := harness.repository()
	if !strings.Contains(repository.LastError, "repository ID") || harness.mustItem(1).Current != before.Current {
		t.Fatalf("a changed repository was observed: %#v %#v", repository, harness.mustItem(1))
	}
}

func TestObservationRefusesAChangedRepositoryIDWithNoOpenPullRequests(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	harness.withFake(func(fake *observationGitHub) { fake.repoID, fake.pullRepoID = observedGitHubID+1, observedGitHubID+1 })
	harness.finish(1, "merged")
	harness.tick()
	repository, _ := harness.repository()
	if item := harness.mustItem(1); item.State != "open" || !strings.Contains(repository.LastError, "repository ID") {
		t.Fatalf("another repository's pull request closed a record: %#v, repository %#v", item, repository)
	}
}

func TestObservationBoundsGitHubCallsPerTick(t *testing.T) {
	harness := newObservationHarness(t)
	var pulls []fakeObservedPull
	for number := 1; number <= 2*maxPullRequestObservationCalls; number++ {
		pulls = append(pulls, fakeObservedPull{number: number, head: fmt.Sprintf("%040x", number), target: "main"})
	}
	harness.setPulls(pulls...)
	for tick := 1; ; tick++ {
		before := harness.totalCalls()
		harness.tick()
		if spent := harness.totalCalls() - before; spent > maxPullRequestObservationCalls {
			t.Fatalf("tick %d made %d GitHub calls, limit %d", tick, spent, maxPullRequestObservationCalls)
		}
		resolved := 0
		for _, pull := range pulls {
			if item, found := harness.item(pull.number); found && item.Current.Head == pull.head {
				resolved++
			}
		}
		if tick == 1 && resolved != (maxPullRequestObservationCalls-3)/2 {
			t.Fatalf("first tick resolved %d pull requests, want %d", resolved, (maxPullRequestObservationCalls-3)/2)
		}
		if resolved == len(pulls) {
			return
		}
		if tick > 10 {
			t.Fatalf("only %d of %d pull requests resolved after %d ticks", resolved, len(pulls), tick)
		}
	}
}

func TestObservationScopeFollowsProductLinksNotWorkerLiveness(t *testing.T) {
	harness := newObservationHarness(t)
	linked := harness.products.items[observedProduct]
	linked.AccessRepositories = nil
	harness.products.items[observedProduct] = linked
	// The project is known only from a worker that is offline; a second product links the same repository spelled
	// differently, and both resolve to one observed repository.
	harness.registry.projects["worker:"+observedProject] = projectRecord{ID: observedProject,
		GitRemote: "github.com/Acme/Widget", LastSeen: time.Now().Add(-time.Hour)}
	other := "abcdefabcdefabcdefabcdefabcdefab"
	now := time.Now().UTC()
	harness.products.items[other] = product{ID: other, Name: "Other", RepositoryIDs: []string{"11111111111111111111111111111111"},
		AccessRepositories: map[string]string{"11111111111111111111111111111111": "github.com/ACME/widget"}, CreatedAt: now, UpdatedAt: now}
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	if harness.calls("list") != 1 {
		t.Fatalf("one repository was listed %d times", harness.calls("list"))
	}
	delete(harness.registry.projects, "worker:"+observedProject)
	delete(harness.products.items, other)
	harness.tick()
	if _, found := harness.item(1); !found || harness.calls("list") != 2 {
		t.Fatalf("observation stopped when the worker went away: lists %d", harness.calls("list"))
	}
	archived := harness.products.items[observedProduct]
	archived.ArchivedAt = &now
	harness.products.items[observedProduct] = archived
	harness.tick()
	if _, found := harness.repository(); found || harness.calls("list") != 2 {
		t.Fatalf("an unlinked repository is still observed: lists %d", harness.calls("list"))
	}
	if _, found := harness.item(1); found {
		t.Fatal("records of an unlinked repository were kept")
	}
}

func TestObservationScopeFollowsARelinkedProject(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	relinked := harness.products.items[observedProduct]
	relinked.AccessRepositories = map[string]string{observedProject: "github.com/acme/other"}
	harness.products.items[observedProduct] = relinked
	harness.tick()
	harness.store.mu.Lock()
	repositories := maps.Clone(harness.store.repositories)
	harness.store.mu.Unlock()
	other, observed := repositories["github.com/acme/other"]
	if _, stale := repositories[observedRemote]; stale || !observed || other.GitHubID != otherGitHubID ||
		!slices.Equal(other.ProjectIDs, []string{observedProject}) {
		t.Fatalf("scope after relink = %#v", repositories)
	}
}

func TestObservationKeepsRecordsWhenAProjectIsRelinkedToAnAlias(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	// acme/other is the same GitHub repository under an old name, so its records must survive the move.
	harness.withFake(func(fake *observationGitHub) { fake.otherID = observedGitHubID })
	relinked := harness.products.items[observedProduct]
	relinked.AccessRepositories = map[string]string{observedProject: "github.com/acme/other"}
	harness.products.items[observedProduct] = relinked
	harness.tick()
	if _, found := harness.item(1); !found {
		t.Fatal("records of a repository still in scope under another remote were deleted")
	}
}

func TestObservationNeedsGitHubAuthentication(t *testing.T) {
	harness := newObservationHarness(t)
	harness.runs.registry.github.token = ""
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	if harness.totalCalls() != 0 {
		t.Fatalf("observation without authentication made %d GitHub calls", harness.totalCalls())
	}
}
