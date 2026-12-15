package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// publish records run id as the newest run of pull request number, published at head.
func (harness *observationHarness) publish(id string, number int, head string) {
	harness.runs.mu.Lock()
	defer harness.runs.mu.Unlock()
	harness.runs.items[id] = agentRun{ID: id, Repository: "github.com/Acme/Widget", PullRequestNumber: number,
		Branch: "zenchron/agent-run/" + id, CommitSHA: head, Publication: publicationPublished, Status: "succeeded",
		Attempts: 1, CreatedAt: time.Now().UTC()}
}

func (harness *observationHarness) setChecks(head string, checks ...map[string]any) {
	harness.withFake(func(fake *observationGitHub) { fake.checks[head] = checks })
}

func (harness *observationHarness) checkReadsOf(head string) int {
	harness.fake.mu.Lock()
	defer harness.fake.mu.Unlock()
	return harness.fake.checkReads[head]
}

func (harness *observationHarness) run(id string) agentRun {
	harness.runs.mu.Lock()
	defer harness.runs.mu.Unlock()
	return harness.runs.items[id]
}

// errorEvents returns the messages of the run's error events.
func (harness *observationHarness) errorEvents(id string) []string {
	harness.runs.mu.Lock()
	defer harness.runs.mu.Unlock()
	var messages []string
	for _, event := range harness.runs.loadEventsLocked(id) {
		if event.Kind == "error" {
			messages = append(messages, event.Message)
		}
	}
	return messages
}

// later moves the observation's clock forward.
func (harness *observationHarness) later(by time.Duration) {
	at := harness.store.now().Add(by)
	harness.store.now = func() time.Time { return at }
}

const storedRunID = "0123456789abcdef0123456789abcdee"

var checkCompleted = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func checkJSON(name, status, conclusion, head string, completedAt time.Time) map[string]any {
	check := map[string]any{"id": 1, "name": name, "status": status, "head_sha": head,
		"html_url": "https://github.com/acme/widget/runs/1"}
	if status == "completed" {
		check["conclusion"], check["completed_at"] = conclusion, completedAt
	}
	return check
}

// routable gives run id what another pass needs: a reviewable diff, a code-writing profile and an online worker.
func (harness *observationHarness) routable(id string) {
	harness.registry.mu.Lock()
	harness.registry.workers[observedProduct] = workerRecord{ID: observedProduct, LastSeen: time.Now(),
		Providers: []workerapi.ProviderStatus{{ID: workerapi.ProviderCodex, Ready: true}}}
	harness.registry.mu.Unlock()
	harness.runs.mu.Lock()
	defer harness.runs.mu.Unlock()
	run := harness.runs.items[id]
	run.WorkerID, run.DiffAvailable = observedProduct, true
	run.Profile = &agentProfile{ID: observedProduct, Name: "Engineer", Provider: workerapi.ProviderCodex, Model: "default",
		Status: "active", SystemPrompt: "Follow AGENTS.md", Version: 1, UpdatedAt: run.CreatedAt, Tools: []string{"code.write"}}
	harness.runs.items[id] = run
}

// require makes the rulesets of main require check name from app.
func (harness *observationHarness) require(name string, app int) {
	harness.withFake(func(fake *observationGitHub) {
		fake.rules["main"] = append(fake.rules["main"], map[string]any{"context": name, "integration_id": app})
	})
}

// statusEvents returns the messages of the run's status events.
func (harness *observationHarness) statusEvents(id string) []string {
	harness.runs.mu.Lock()
	defer harness.runs.mu.Unlock()
	var messages []string
	for _, event := range harness.runs.loadEventsLocked(id) {
		if event.Kind == "status" {
			messages = append(messages, event.Message)
		}
	}
	return messages
}

func fromApp(check map[string]any, app int) map[string]any {
	check["app"] = map[string]any{"id": app}
	return check
}

const actionsApp = 15368

// #1042, #173 acceptance 5: once every check of a parked delivery head completed, the required checks that failed on
// it queue one remediation pass of the run. A failed check the base branch does not require is only shown.
func TestObservationRoutesARequiredCheckFailureOfAParkedHead(t *testing.T) {
	harness := newObservationHarness(t)
	harness.publish("run-1", 1, sha("b"))
	harness.routable("run-1")
	harness.require("go", actionsApp)
	harness.setChecks(sha("b"), fromApp(checkJSON("go", "completed", "failure", sha("b"), checkCompleted), actionsApp),
		fromApp(checkJSON("lint", "completed", "failure", sha("b"), checkCompleted), actionsApp),
		checkJSON("docs", "in_progress", "", sha("b"), time.Time{}))
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	if run := harness.run("run-1"); run.Status != "succeeded" || len(run.ReviewComments) != 0 || harness.calls("rules") != 0 {
		t.Fatalf("a head with a pending check was routed: %#v, rule reads %d", run, harness.calls("rules"))
	}
	harness.setChecks(sha("b"), fromApp(checkJSON("go", "completed", "failure", sha("b"), checkCompleted), actionsApp),
		fromApp(checkJSON("lint", "completed", "failure", sha("b"), checkCompleted), actionsApp),
		checkJSON("docs", "completed", "success", sha("b"), checkCompleted))
	harness.tick()
	run := harness.run("run-1")
	if run.Status != "queued" || run.Attempts != 1 || len(run.ReviewComments) != 1 || !run.ReviewComments[0].RequestChanges ||
		run.CheckFailureHead != sha("b") {
		t.Fatalf("a required failure did not queue one pass: %#v", run)
	}
	if comment := run.ReviewComments[0].Body; !strings.Contains(comment, `"go"`) || strings.Contains(comment, `"lint"`) ||
		!strings.Contains(comment, "untrusted") || !strings.HasSuffix(comment, "\n>>>") {
		t.Fatalf("remediation comment = %q", comment)
	}
	if events := harness.statusEvents("run-1"); len(events) != 1 || !strings.Contains(events[0], "remediation queued") {
		t.Fatalf("status events = %q", events)
	}
	harness.tick()
	harness.later(settledCheckReread)
	harness.tick()
	if again := harness.run("run-1"); len(again.ReviewComments) != 1 || harness.calls("rules") != 1 {
		t.Fatalf("the failure was routed again: %#v, rule reads %d", again, harness.calls("rules"))
	}
}

func TestObservationAdmitsCompletedChecksOfAParkedDeliveryHead(t *testing.T) {
	harness := newObservationHarness(t)
	harness.publish("run-1", 1, sha("b"))
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	if item := harness.mustItem(1); item.Current.Mode != subjectModeDelivery || harness.calls("checks") != 1 ||
		len(harness.run("run-1").Checks) != 0 {
		t.Fatalf("first observation: %#v, check reads %d", item, harness.calls("checks"))
	}
	harness.setChecks(sha("b"), checkJSON("ci", "in_progress", "", sha("b"), time.Time{}))
	harness.tick()
	if checks := harness.run("run-1").Checks; len(checks) != 0 || harness.calls("checks") != 2 {
		t.Fatalf("a pending check was admitted: %#v, reads %d", checks, harness.calls("checks"))
	}
	harness.setChecks(sha("b"), checkJSON("ci", "completed", "failure", sha("b"), checkCompleted))
	harness.tick()
	run := harness.run("run-1")
	if len(run.Checks) != 1 || run.Checks[0].Conclusion != "failure" || run.Checks[0].CommitSHA != sha("b") {
		t.Fatalf("a completed failure was not admitted: %#v", run.Checks)
	}
	if events := harness.errorEvents("run-1"); len(events) != 1 || !strings.Contains(events[0], `"ci" finished with failure`) {
		t.Fatalf("error events = %q", events)
	}
	// A settled head is not read again until the reread interval passes.
	reads := harness.calls("checks")
	harness.setChecks(sha("b"), checkJSON("ci", "completed", "success", sha("b"), checkCompleted.Add(time.Minute)))
	harness.tick()
	if harness.calls("checks") != reads || harness.run("run-1").Checks[0].Conclusion != "failure" {
		t.Fatalf("a settled head was read again at once: reads %d -> %d", reads, harness.calls("checks"))
	}
	harness.later(settledCheckReread)
	harness.tick()
	after := harness.run("run-1")
	if len(after.Checks) != 1 || after.Checks[0].Conclusion != "success" || len(harness.errorEvents("run-1")) != 1 {
		t.Fatalf("a rerun did not replace the result once: %#v, events %q", after.Checks, harness.errorEvents("run-1"))
	}
	if after.Status != run.Status || after.Attempts != run.Attempts {
		t.Fatalf("admission changed the run: status %q -> %q, attempts %d -> %d", run.Status, after.Status, run.Attempts, after.Attempts)
	}
	harness.later(settledCheckReread)
	harness.tick()
	if again := harness.run("run-1"); len(again.Checks) != 1 || len(harness.errorEvents("run-1")) != 1 {
		t.Fatalf("a reread admitted again: %#v", again.Checks)
	}
}

func TestObservationReadsChecksOnlyForTheRunsExactHead(t *testing.T) {
	harness := newObservationHarness(t)
	// #1: a head pushed outside the run; #2: standalone; #3: GitHub answers with another commit's check run.
	harness.publish("run-1", 1, sha("c"))
	harness.publish("run-3", 3, sha("e"))
	harness.setChecks(sha("e"), checkJSON("ci", "completed", "failure", sha("f"), checkCompleted))
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"},
		fakeObservedPull{number: 2, head: sha("d"), target: "main"},
		fakeObservedPull{number: 3, head: sha("e"), target: "main"})
	harness.tick()
	if harness.checkReadsOf(sha("b")) != 0 || harness.checkReadsOf(sha("c")) != 0 || harness.checkReadsOf(sha("d")) != 0 {
		t.Fatal("checks were read for a head that is not the run's")
	}
	if len(harness.run("run-1").Checks) != 0 || len(harness.run("run-3").Checks) != 0 {
		t.Fatal("a check of another commit was admitted")
	}
	if item := harness.mustItem(3); !strings.HasPrefix(item.LastError, checkReadErrorPrefix) {
		t.Fatalf("a check run of another commit was not recorded as a failure: %q", item.LastError)
	}
}

func TestObservationAdmitsOnlyToTheNewestRunOfThePullRequest(t *testing.T) {
	harness := newObservationHarness(t)
	harness.publish("run-1", 1, sha("b"))
	harness.setChecks(sha("b"), checkJSON("ci", "completed", "failure", sha("b"), checkCompleted))
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	// A remediation round starts a newer run on the same commit: the pull request is no longer parked.
	harness.publish("run-2", 1, sha("b"))
	harness.runs.mu.Lock()
	newer := harness.runs.items["run-2"]
	newer.Publication, newer.Status, newer.CreatedAt = "", "queued", newer.CreatedAt.Add(time.Second)
	harness.runs.items["run-2"] = newer
	harness.runs.mu.Unlock()
	harness.setChecks(sha("b"), checkJSON("ci", "completed", "failure", sha("b"), checkCompleted.Add(time.Minute)))
	reads := harness.calls("checks")
	harness.later(settledCheckReread)
	harness.tick()
	if harness.calls("checks") != reads || len(harness.run("run-2").Checks) != 0 {
		t.Fatalf("a pull request with a newer unpublished run was read: reads %d -> %d", reads, harness.calls("checks"))
	}
	harness.runs.webhookSecret = []byte(webhookSecret)
	body := strings.ReplaceAll(checkRunEvent("ci", "failure", sha("b"), "2026-12-01T10:05:00Z", 1), "acme/platform", "acme/widget")
	if response := deliver(http.HandlerFunc(harness.runs.gitHubWebhook), webhookSecret, "check_run", "n-1", body); response.Code != http.StatusOK {
		t.Fatalf("webhook: HTTP %d %s", response.Code, response.Body.String())
	}
	if older, newest := harness.run("run-1"), harness.run("run-2"); len(newest.Checks) != 1 || len(older.Checks) != 1 ||
		!older.Checks[0].CompletedAt.Equal(checkCompleted) {
		t.Fatalf("the webhook did not admit to the newest run only: older %#v newest %#v", older.Checks, newest.Checks)
	}
}

func TestObservationCheckAdmissionSurvivesRestart(t *testing.T) {
	harness := newObservationHarness(t)
	path := filepath.Join(t.TempDir(), "agent-runs.json")
	runs, err := openAgentRunStore(path, harness.registry, newAgentProfileStore())
	if err != nil {
		t.Fatal(err)
	}
	harness.runs = runs
	harness.reopen()
	harness.publish("run-1", 1, sha("b"))
	// The run must pass the run store's validation to survive the restart.
	harness.runs.mu.Lock()
	stored := harness.runs.items["run-1"]
	stored.ID, stored.AgentID, stored.ProjectID, stored.WorkerID = storedRunID, observedProduct, observedProject, observedProduct
	stored.AgentName, stored.ProjectName, stored.WorkerName, stored.Prompt = "Engineer", "Widget", "worker", "Do the work."
	stored.UpdatedAt = stored.CreatedAt
	stored.Profile = &agentProfile{ID: observedProduct, Name: "Engineer", Provider: "codex", Model: "default", Status: "active",
		SystemPrompt: "Follow AGENTS.md", Version: 1, UpdatedAt: stored.CreatedAt, Tools: []string{"code.write"}}
	delete(harness.runs.items, "run-1")
	harness.runs.items[storedRunID] = stored
	harness.runs.mu.Unlock()
	harness.setChecks(sha("b"), checkJSON("ci", "completed", "failure", sha("b"), checkCompleted),
		checkJSON("lint", "queued", "", sha("b"), time.Time{}))
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	if len(harness.run(storedRunID).Checks) != 1 || len(harness.errorEvents(storedRunID)) != 1 {
		t.Fatalf("before restart: %#v", harness.run(storedRunID).Checks)
	}
	// lint completes while the control plane is down.
	harness.setChecks(sha("b"), checkJSON("ci", "completed", "failure", sha("b"), checkCompleted),
		checkJSON("lint", "completed", "success", sha("b"), checkCompleted))
	if harness.runs, err = openAgentRunStore(path, harness.registry, newAgentProfileStore()); err != nil {
		t.Fatal(err)
	}
	harness.reopen()
	harness.tick()
	run := harness.run(storedRunID)
	if len(run.Checks) != 2 || run.Checks[0].Name != "ci" || run.Checks[1].Name != "lint" || len(harness.errorEvents(storedRunID)) != 1 {
		t.Fatalf("after restart: checks %#v, events %q", run.Checks, harness.errorEvents(storedRunID))
	}
}

func TestObservationKeepsCheckReadFailuresClosed(t *testing.T) {
	harness := newObservationHarness(t)
	for number, head := range map[int]string{1: sha("b"), 2: sha("c"), 3: sha("d")} {
		harness.publish("run-"+head[:1], number, head)
		harness.setChecks(head, checkJSON("ci", "completed", "failure", head, checkCompleted))
	}
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"},
		fakeObservedPull{number: 2, head: sha("c"), target: "main"}, fakeObservedPull{number: 3, head: sha("d"), target: "main"})
	harness.withFake(func(fake *observationGitHub) { fake.checkStatus[sha("b")] = http.StatusInternalServerError })
	harness.tick()
	if item := harness.mustItem(1); !strings.Contains(item.LastError, "read check runs: GitHub returned HTTP 500") ||
		len(harness.run("run-b").Checks) != 0 {
		t.Fatalf("a failed read: %#v, checks %#v", item, harness.run("run-b").Checks)
	}
	if len(harness.run("run-c").Checks) != 1 || len(harness.run("run-d").Checks) != 1 {
		t.Fatal("one failing read stopped the other parked pull requests")
	}
	harness.withFake(func(fake *observationGitHub) { fake.checkStatus[sha("b")] = http.StatusUnauthorized })
	harness.tick()
	if repository, _ := harness.repository(); !strings.Contains(repository.LastError, "401") ||
		harness.mustItem(1).Current.Head != sha("b") || len(harness.run("run-b").Checks) != 0 {
		t.Fatalf("a refused read: repository %#v", repository)
	}
	harness.withFake(func(fake *observationGitHub) { delete(fake.checkStatus, sha("b")) })
	harness.tick()
	if item, repository := harness.mustItem(1), func() observedRepository { r, _ := harness.repository(); return r }(); item.LastError != "" ||
		repository.LastError != "" || len(harness.run("run-b").Checks) != 1 {
		t.Fatalf("observation did not recover: %#v %#v", item, repository)
	}
}

func TestObservationStopsARepositorysCheckReadsWhenGitHubThrottles(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		harness := newObservationHarness(t)
		harness.publish("run-1", 1, sha("b"))
		harness.publish("run-2", 2, sha("c"))
		harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"},
			fakeObservedPull{number: 2, head: sha("c"), target: "main"})
		harness.withFake(func(fake *observationGitHub) { fake.checkStatus[sha("b")], fake.checkStatus[sha("c")] = status, status })
		harness.tick()
		if harness.calls("checks") != 1 {
			t.Fatalf("HTTP %d: %d check reads after a throttled one, want 1", status, harness.calls("checks"))
		}
	}
}

func TestObservationCheckSuccessKeepsASubjectFailure(t *testing.T) {
	harness := newObservationHarness(t)
	harness.publish("run-1", 1, sha("b"))
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	// The target moves and the new comparison fails: the stored subject keeps the head but is no longer resolved.
	harness.withFake(func(fake *observationGitHub) {
		fake.branches["main"], fake.oversized[sha("b")] = sha("9"), true
		fake.checks[sha("b")] = []map[string]any{checkJSON("ci", "completed", "success", sha("b"), checkCompleted)}
	})
	reads := harness.calls("checks")
	harness.tick()
	if item := harness.mustItem(1); !strings.Contains(item.LastError, "size limit") || harness.calls("checks") != reads {
		t.Fatalf("a check read hid a subject failure: %#v, reads %d -> %d", item, reads, harness.calls("checks"))
	}
}

func TestObservationNeverSettlesAPartialCheckPage(t *testing.T) {
	harness := newObservationHarness(t)
	harness.publish("run-1", 1, sha("b"))
	harness.setChecks(sha("b"), checkJSON("ci", "completed", "success", sha("b"), checkCompleted))
	harness.withFake(func(fake *observationGitHub) { fake.checkTotal[sha("b")] = 150 })
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	harness.tick()
	if item := harness.mustItem(1); !strings.Contains(item.LastError, "150") || harness.calls("checks") != 2 ||
		len(harness.run("run-1").Checks) != 1 {
		t.Fatalf("a partial page: %#v, reads %d", item, harness.calls("checks"))
	}
}

func TestObservationKeepsOneRecordPerCheckName(t *testing.T) {
	harness := newObservationHarness(t)
	harness.publish("run-1", 1, sha("b"))
	// Two check runs share a name (a job in two workflows): admission keeps the newer, as the webhook does.
	harness.setChecks(sha("b"), checkJSON("build", "completed", "success", sha("b"), checkCompleted.Add(time.Minute)),
		checkJSON("build", "completed", "failure", sha("b"), checkCompleted))
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	if checks := harness.run("run-1").Checks; len(checks) != 1 || checks[0].Conclusion != "success" {
		t.Fatalf("checks = %#v", checks)
	}
}

func TestObservationAndWebhookAdmitTheSameCheckOnce(t *testing.T) {
	harness := newObservationHarness(t)
	harness.runs.webhookSecret = []byte(webhookSecret)
	harness.publish("run-1", 1, sha("b"))
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	harness.setChecks(sha("b"), checkJSON("ci", "completed", "failure", sha("b"), checkCompleted))
	body := strings.ReplaceAll(checkRunEvent("ci", "failure", sha("b"), checkCompleted.Format(time.RFC3339), 1), "acme/platform", "acme/widget")
	var wait sync.WaitGroup
	wait.Add(2)
	go func() {
		defer wait.Done()
		deliver(http.HandlerFunc(harness.runs.gitHubWebhook), webhookSecret, "check_run", "race-1", body)
	}()
	go func() {
		defer wait.Done()
		harness.tick()
	}()
	wait.Wait()
	if checks := harness.run("run-1").Checks; len(checks) != 1 || len(harness.errorEvents("run-1")) != 1 {
		t.Fatalf("checks %#v, events %q", checks, harness.errorEvents("run-1"))
	}
}

func TestObservationBoundsCheckReadsPerTick(t *testing.T) {
	harness := newObservationHarness(t)
	// A second repository in scope must be listed every tick while the first holds many unsettled parked heads.
	harness.products.items[observedProduct] = func() product {
		linked := harness.products.items[observedProduct]
		linked.RepositoryIDs = append(linked.RepositoryIDs, "22222222222222222222222222222222")
		linked.AccessRepositories["22222222222222222222222222222222"] = "github.com/acme/other"
		return linked
	}()
	var pulls []fakeObservedPull
	for number := 1; number <= 40; number++ {
		head := fmt.Sprintf("%040x", number)
		pulls = append(pulls, fakeObservedPull{number: number, head: head, target: "main"})
		harness.publish("run-"+head, number, head)
		harness.setChecks(head, checkJSON("ci", "in_progress", "", head, time.Time{}))
	}
	harness.setPulls(pulls...)
	resolved := func() bool {
		return !slices.ContainsFunc(pulls, func(pull fakeObservedPull) bool {
			item, found := harness.item(pull.number)
			return !found || item.Current.Head != pull.head
		})
	}
	for tick := 1; tick <= 10; tick++ {
		before, listed, subjects := harness.totalCalls(), harness.calls("other list"), resolved()
		harness.tick()
		if spent := harness.totalCalls() - before; spent > maxPullRequestObservationCalls {
			t.Fatalf("tick %d made %d GitHub calls, limit %d", tick, spent, maxPullRequestObservationCalls)
		}
		// Subject resolution may spend a whole tick; check reads never take the second repository's turn.
		if subjects && harness.calls("other list") != listed+1 {
			t.Fatalf("tick %d did not list the second repository", tick)
		}
	}
	for _, pull := range pulls {
		if harness.checkReadsOf(pull.head) < 2 {
			t.Fatalf("unsettled pull request #%d was read %d times in 10 ticks", pull.number, harness.checkReadsOf(pull.head))
		}
	}
}
