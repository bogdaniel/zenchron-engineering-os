package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// outboxProvider is a fake GitHub for pull request 23 of acme/platform that keeps the reviews it creates, so a
// publication can be reconciled against them. Each POST takes the next of modes ("create" when none is left):
//   - create: store the review and answer its id;
//   - createThenStall: store the review, then never answer (the client times out);
//   - stall: store nothing and never answer;
//   - createThen502: store the review, then answer HTTP 502;
//   - createUnreadable: store the review, then answer {} without its id;
//   - blockThenCreate: signal posted, wait for release, then store the review and answer its id.
type outboxProvider struct {
	mu       sync.Mutex
	url      string
	head     string
	actor    string
	modes    []string
	listed   []gitHubReview
	posts    []map[string]string
	nextID   int64
	posted   chan struct{}
	release  chan struct{}
	pullGets int
}

func newOutboxProvider(t *testing.T) *outboxProvider {
	t.Helper()
	provider := &outboxProvider{head: testPullRequestHead, actor: "zenchron-bot", nextID: 9000,
		posted: make(chan struct{}, 4), release: make(chan struct{})}
	server := httptest.NewServer(http.HandlerFunc(provider.serve(t)))
	t.Cleanup(server.Close)
	provider.url = server.URL
	return provider
}

func (provider *outboxProvider) serve(t *testing.T) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		provider.mu.Lock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]string{"login": provider.actor})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/platform/pulls/23":
			provider.pullGets++
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 23, "state": "open",
				"user": map[string]string{"login": "maya"}, "head": map[string]string{"sha": provider.head}})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/platform/pulls/23/reviews":
			_ = json.NewEncoder(w).Encode(provider.listed)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/platform/pulls/23/reviews":
			provider.post(t, w, r)
			return
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
		provider.mu.Unlock()
	}
}

// post handles a review POST with provider.mu held, and releases it.
func (provider *outboxProvider) post(t *testing.T, w http.ResponseWriter, r *http.Request) {
	var payload map[string]string
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		t.Errorf("review payload: %v", err)
	}
	provider.posts = append(provider.posts, payload)
	mode := "create"
	if len(provider.modes) > 0 {
		mode, provider.modes = provider.modes[0], provider.modes[1:]
	}
	if mode == "blockThenCreate" {
		provider.mu.Unlock()
		provider.posted <- struct{}{}
		<-provider.release
		provider.mu.Lock()
	}
	var id int64
	if mode != "stall" {
		id = provider.storeLocked(payload)
	}
	provider.mu.Unlock()
	switch mode {
	case "createThenStall", "stall":
		<-r.Context().Done()
	case "createThen502":
		w.WriteHeader(http.StatusBadGateway)
	case "createUnreadable":
		_, _ = w.Write([]byte("{}"))
	default:
		_, _ = w.Write([]byte(`{"id":` + strconv.FormatInt(id, 10) + `}`))
	}
}

func (provider *outboxProvider) storeLocked(payload map[string]string) int64 {
	provider.nextID++
	review := gitHubReview{ID: provider.nextID, State: map[string]string{"APPROVE": "APPROVED",
		"REQUEST_CHANGES": "CHANGES_REQUESTED"}[payload["event"]], CommitID: payload["commit_id"], Body: payload["body"],
		AuthorAssociation: "OWNER"}
	if review.State == "" {
		review.State = "COMMENTED"
	}
	review.User.Login = provider.actor
	provider.listed = append(provider.listed, review)
	return review.ID
}

func (provider *outboxProvider) counts() (posts, listed int) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	return len(provider.posts), len(provider.listed)
}

// outboxRegistry is a control plane publishing through the legacy personal-token binding to provider, with the GitHub
// action audit at auditPath. A second registry on the same audit path is the control plane after a restart.
func outboxRegistry(t *testing.T, provider *outboxProvider, auditPath string) *workerRegistry {
	t.Helper()
	clearGitHubRoleEnvironment(t)
	t.Setenv("ZENCHRON_GITHUB_TOKEN", "test-token")
	registry := newWorkerRegistry()
	registry.github.apiURL = provider.url
	registry.github.client = &http.Client{Timeout: 300 * time.Millisecond}
	registry.actionAuditPath = auditPath
	registry.projects["worker:project"] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/platform"}
	return registry
}

func reviewPayload(body, event, head string) string {
	return `{"body":"` + body + `","event":"` + event + `","head_sha":"` + head + `"}`
}

// auditLines reads the GitHub action audit as JSON objects.
func auditLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(contents)), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("audit line %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func lastAudit(t *testing.T, path string) map[string]any {
	t.Helper()
	records := auditLines(t, path)
	return records[len(records)-1]
}

func TestReviewIntentTimeoutWithReviewCreatedIsReconciledNotRepublished(t *testing.T) {
	provider := newOutboxProvider(t)
	provider.modes = []string{"createThenStall"}
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	registry := outboxRegistry(t, provider, auditPath)
	body := reviewPayload("Please fix the retry.", "REQUEST_CHANGES", testPullRequestHead)
	if response := submitReviewForHead(t, registry, body); response.Code != http.StatusBadGateway {
		t.Fatalf("timed-out publication = %d %s", response.Code, response.Body.String())
	}
	if record := lastAudit(t, auditPath); record["outcome"] != gitHubActionUnknown {
		t.Fatalf("timed-out publication audited as %v", record)
	}
	response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"already_published"`) {
		t.Fatalf("resubmission = %d %s", response.Code, response.Body.String())
	}
	if posts, listed := provider.counts(); posts != 1 || listed != 1 {
		t.Fatalf("GitHub received %d POSTs and lists %d reviews, want one of each", posts, listed)
	}
	if record := lastAudit(t, auditPath); record["outcome"] != gitHubActionSucceeded || record["object_id"] != "9001" ||
		record["operation_id"] == nil {
		t.Fatalf("reconciled receipt = %v", record)
	}
}

func TestReviewIntentTimeoutWithoutReviewPublishesOnce(t *testing.T) {
	provider := newOutboxProvider(t)
	provider.modes = []string{"stall"}
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	registry := outboxRegistry(t, provider, auditPath)
	body := reviewPayload("Please fix the retry.", "REQUEST_CHANGES", testPullRequestHead)
	if response := submitReviewForHead(t, registry, body); response.Code != http.StatusBadGateway {
		t.Fatalf("timed-out publication = %d %s", response.Code, response.Body.String())
	}
	// GitHub may still be creating the review: right after the timeout an empty listing proves nothing.
	if response := submitReviewForHead(t, registry, body); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "not confirmed") {
		t.Fatalf("immediate resubmission = %d %s", response.Code, response.Body.String())
	}
	if posts, _ := provider.counts(); posts != 1 {
		t.Fatalf("immediate resubmission posted again: %d POSTs", posts)
	}
	ageGitHubActionAudit(t, auditPath)
	response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), body)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"submitted"`) {
		t.Fatalf("resubmission after the timeout window = %d %s", response.Code, response.Body.String())
	}
	if posts, listed := provider.counts(); posts != 2 || listed != 1 {
		t.Fatalf("GitHub received %d POSTs and lists %d reviews, want 2 and 1", posts, listed)
	}
	records := auditLines(t, auditPath)
	if outcomes := outcomesOf(operationRecords(records, records[0])); !slices.Equal(outcomes,
		[]any{"unknown", "unknown", "failed", "unknown", "succeeded"}) {
		t.Fatalf("the unconfirmed intent was not settled as failed before publishing again: %v", records)
	}
}

func TestReviewIntent5xxAfterCreateIsUnknownAndNotRepublished(t *testing.T) {
	provider := newOutboxProvider(t)
	provider.modes = []string{"createThen502"}
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	registry := outboxRegistry(t, provider, auditPath)
	body := reviewPayload("Please fix the retry.", "COMMENT", testPullRequestHead)
	if response := submitReviewForHead(t, registry, body); response.Code != http.StatusBadGateway {
		t.Fatalf("5xx publication = %d %s", response.Code, response.Body.String())
	}
	if record := lastAudit(t, auditPath); record["outcome"] != gitHubActionUnknown {
		t.Fatalf("a GitHub 5xx is not a definitive failure, audited as %v", record)
	}
	if response := submitReviewForHead(t, registry, body); response.Code != http.StatusOK {
		t.Fatalf("resubmission = %d %s", response.Code, response.Body.String())
	}
	if posts, listed := provider.counts(); posts != 1 || listed != 1 {
		t.Fatalf("GitHub received %d POSTs and lists %d reviews, want one of each", posts, listed)
	}
}

func TestReviewIntentUnreadableSuccessRecoversReviewID(t *testing.T) {
	provider := newOutboxProvider(t)
	provider.modes = []string{"createUnreadable"}
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath),
		reviewPayload("Please fix the retry.", "REQUEST_CHANGES", testPullRequestHead))
	if response.Code != http.StatusOK {
		t.Fatalf("publication = %d %s", response.Code, response.Body.String())
	}
	if record := lastAudit(t, auditPath); record["outcome"] != gitHubActionSucceeded || record["object_id"] != "9001" {
		t.Fatalf("receipt of an unreadable success = %v, want review 9001", record)
	}
}

func TestReviewIntentDuplicateTicksPublishOnce(t *testing.T) {
	t.Run("sequential", func(t *testing.T) {
		provider := newOutboxProvider(t)
		registry := outboxRegistry(t, provider, filepath.Join(t.TempDir(), gitHubActionAuditFile))
		body := reviewPayload("Please fix the retry.", "REQUEST_CHANGES", testPullRequestHead)
		first, second := submitReviewForHead(t, registry, body), submitReviewForHead(t, registry, body)
		if first.Code != http.StatusOK || second.Code != http.StatusOK ||
			!strings.Contains(second.Body.String(), `"status":"already_published"`) {
			t.Fatalf("duplicate ticks = %d %s, %d %s", first.Code, first.Body.String(), second.Code, second.Body.String())
		}
		if posts, _ := provider.counts(); posts != 1 {
			t.Fatalf("duplicate ticks posted %d reviews", posts)
		}
	})
	t.Run("concurrent", func(t *testing.T) {
		provider := newOutboxProvider(t)
		provider.modes = []string{"blockThenCreate"}
		registry := outboxRegistry(t, provider, filepath.Join(t.TempDir(), gitHubActionAuditFile))
		registry.github.client = &http.Client{Timeout: 10 * time.Second}
		body := reviewPayload("Please fix the retry.", "REQUEST_CHANGES", testPullRequestHead)
		responses := make([]*httptest.ResponseRecorder, 2)
		var group sync.WaitGroup
		group.Add(2)
		go func() { defer group.Done(); responses[0] = submitReviewForHead(t, registry, body) }()
		<-provider.posted
		go func() { defer group.Done(); responses[1] = submitReviewForHead(t, registry, body) }()
		// The second tick either waits for the first or fails the test; the pause only gives a broken implementation the
		// chance to answer early, it can never fail a correct one.
		time.Sleep(200 * time.Millisecond)
		close(provider.release)
		group.Wait()
		for index, response := range responses {
			if response.Code != http.StatusOK {
				t.Fatalf("tick %d = %d %s", index, response.Code, response.Body.String())
			}
		}
		if !strings.Contains(responses[1].Body.String(), `"status":"already_published"`) {
			t.Fatalf("second tick = %s", responses[1].Body.String())
		}
		if posts, _ := provider.counts(); posts != 1 {
			t.Fatalf("concurrent ticks posted %d reviews", posts)
		}
	})
}

// The same text as another event, or in another case, is another decision, never answered as already published.
func TestReviewIntentOtherEventOrCaseIsAnotherDecision(t *testing.T) {
	provider := newOutboxProvider(t)
	registry := outboxRegistry(t, provider, filepath.Join(t.TempDir(), gitHubActionAuditFile))
	for _, payload := range []string{reviewPayload("Fix X.", "COMMENT", testPullRequestHead),
		reviewPayload("Fix X.", "REQUEST_CHANGES", testPullRequestHead), reviewPayload("fix x.", "COMMENT", testPullRequestHead)} {
		if response := submitReviewForHead(t, registry, payload); response.Code != http.StatusOK ||
			!strings.Contains(response.Body.String(), `"status":"submitted"`) {
			t.Fatalf("review %s = %d %s", payload, response.Code, response.Body.String())
		}
	}
	if posts, _ := provider.counts(); posts != 3 {
		t.Fatalf("GitHub received %d POSTs, want 3", posts)
	}
}

func TestReviewIntentHeadChangeSettlesPendingIntent(t *testing.T) {
	provider := newOutboxProvider(t)
	provider.modes = []string{"stall"}
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	registry := outboxRegistry(t, provider, auditPath)
	if response := submitReviewForHead(t, registry, reviewPayload("Fix X.", "REQUEST_CHANGES", testPullRequestHead)); response.Code != http.StatusBadGateway {
		t.Fatalf("timed-out publication = %d %s", response.Code, response.Body.String())
	}
	next := strings.Repeat("b", 40)
	provider.mu.Lock()
	provider.head = next
	provider.mu.Unlock()
	ageGitHubActionAudit(t, auditPath)
	response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath), reviewPayload("Fix Y.", "REQUEST_CHANGES", next))
	if response.Code != http.StatusOK {
		t.Fatalf("review on the new head = %d %s", response.Code, response.Body.String())
	}
	if posts, listed := provider.counts(); posts != 2 || listed != 1 || provider.listed[0].CommitID != next {
		t.Fatalf("GitHub received %d POSTs and lists %#v, want one review on the new head", posts, provider.listed)
	}
	records := auditLines(t, auditPath)
	earlier := operationRecords(records, records[0])
	if outcomes := outcomesOf(earlier); !slices.Equal(outcomes, []any{"unknown", "unknown", "failed"}) ||
		!strings.Contains(earlier[2]["reason"].(string), "head has changed") {
		t.Fatalf("the earlier head's intent was not settled before the new head was published: %v", records)
	}
}

func TestReviewIntentUnreadableAuditPublishesNothing(t *testing.T) {
	provider := newOutboxProvider(t)
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	if err := os.WriteFile(auditPath, []byte("{\"outcome\":\n{\"outcome\":\"refused\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath),
		reviewPayload("Fix X.", "COMMENT", testPullRequestHead))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "nothing was published") {
		t.Fatalf("publication over a corrupt audit = %d %s", response.Code, response.Body.String())
	}
	if posts, _ := provider.counts(); posts != 0 {
		t.Fatalf("a corrupt audit still published %d reviews", posts)
	}
}

// A record a crash left unterminated was never acted on: it is cut before the next record, and publication goes on.
func TestReviewIntentCrashRemnantIsCutBeforeTheNextRecord(t *testing.T) {
	provider := newOutboxProvider(t)
	auditPath := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	if err := os.WriteFile(auditPath, []byte("{\"outcome\":\"refused\"}\n{\"outcome\":\"unkn"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := submitReviewForHead(t, outboxRegistry(t, provider, auditPath),
		reviewPayload("Fix X.", "COMMENT", testPullRequestHead))
	if response.Code != http.StatusOK {
		t.Fatalf("publication after a crash remnant = %d %s", response.Code, response.Body.String())
	}
	if records := auditLines(t, auditPath); len(records) != 3 || records[2]["outcome"] != gitHubActionSucceeded {
		t.Fatalf("audit after a crash remnant = %v", records)
	}
}

func TestReviewIntentRecordsActorInstallationAndOperation(t *testing.T) {
	registry := reviewIdentityRegistry(t, newEngineering(), newReviewApp())
	if response := publishReview(t, registry, "maya", "COMMENT"); response.Code != http.StatusOK {
		t.Fatalf("review = %d %s", response.Code, response.Body.String())
	}
	intent := auditLines(t, registry.actionAuditPath)[0]
	for key, want := range map[string]any{"outcome": gitHubActionUnknown, "actor_login": "zenchron-review[bot]",
		"installation_id": "9202", "candidate_sha": testPullRequestHead, "number": float64(23),
		"repository": "acme/platform", "actor": "maya"} {
		if intent[key] != want {
			t.Errorf("intent %s = %v, want %v", key, intent[key], want)
		}
	}
	if id, _ := intent["operation_id"].(string); len(id) != 32 {
		t.Errorf("intent operation_id = %v", intent["operation_id"])
	}
}

// operationRecords are the audit records of intent's operation, in order.
func operationRecords(records []map[string]any, intent map[string]any) []map[string]any {
	var matching []map[string]any
	for _, record := range records {
		if intent["operation_id"] != nil && record["operation_id"] == intent["operation_id"] {
			matching = append(matching, record)
		}
	}
	return matching
}

func outcomesOf(records []map[string]any) []any {
	outcomes := make([]any, 0, len(records))
	for _, record := range records {
		outcomes = append(outcomes, record["outcome"])
	}
	return outcomes
}

// A legacy publication whose GitHub account cannot be read is refused: after an unknown outcome its review could not be
// matched on GitHub, so it could be published twice (#1017).
func TestReviewIntentRequiresReadableActorForLegacyBinding(t *testing.T) {
	provider := newOutboxProvider(t)
	provider.actor = ""
	response := submitReviewForHead(t, outboxRegistry(t, provider, filepath.Join(t.TempDir(), gitHubActionAuditFile)),
		reviewPayload("Fix X.", "COMMENT", testPullRequestHead))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "nothing was published") {
		t.Fatalf("legacy publication with an unreadable actor = %d %s", response.Code, response.Body.String())
	}
	if posts, _ := provider.counts(); posts != 0 {
		t.Fatalf("an unidentifiable account posted %d reviews", posts)
	}
}

// ageGitHubActionAudit moves every audit record two settle windows into the past, as if the control plane came back
// that much later.
func ageGitHubActionAudit(t *testing.T, path string) {
	t.Helper()
	var aged []string
	for _, record := range auditLines(t, path) {
		at, err := time.Parse(time.RFC3339Nano, record["time"].(string))
		if err != nil {
			t.Fatal(err)
		}
		record["time"] = at.Add(-2 * time.Minute)
		line, _ := json.Marshal(record)
		aged = append(aged, string(line))
	}
	if err := os.WriteFile(path, []byte(strings.Join(aged, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
