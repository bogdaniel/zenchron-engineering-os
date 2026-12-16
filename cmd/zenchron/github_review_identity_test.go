package main

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// identityProvider is one GitHub identity's fake API: an App (appID set) or a personal token's owner (login set). It
// serves pull request 23 of acme/platform and records every request and review it receives.
type identityProvider struct {
	mu        sync.Mutex
	appID     string
	slug      string
	login     string
	appStatus int
	author    string
	head      string
	requests  []string
	reviews   []map[string]string
	// approvals is the pull request's reviews as GitHub lists them; merges counts merge requests received.
	approvals string
	merges    int
}

func (provider *identityProvider) client(t *testing.T) gitHubClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider.mu.Lock()
		defer provider.mu.Unlock()
		provider.requests = append(provider.requests, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/app" && provider.appStatus != 0:
			http.Error(w, "Bad credentials", provider.appStatus)
		case r.URL.Path == "/app":
			_, _ = w.Write([]byte(`{"id":` + provider.appID + `,"slug":"` + provider.slug + `"}`))
		case r.URL.Path == "/app/installations/9"+provider.appID+"/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_secret` + provider.appID + `","expires_at":"` +
				time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
		case r.URL.Path == "/installation/repositories":
			_, _ = w.Write([]byte(`{"total_count":1,"repositories":[{"full_name":"acme/platform"}]}`))
		case r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"login":"` + provider.login + `"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/platform/pulls/23":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 23, "state": "open", "draft": false, "mergeable": true,
				"mergeable_state": "clean", "user": map[string]string{"login": provider.author},
				"head": map[string]string{"sha": provider.head}, "base": map[string]string{"ref": "main"}})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/platform/pulls/23/reviews":
			_, _ = w.Write([]byte(cmp.Or(provider.approvals, "[]")))
		case r.URL.Path == "/repos/acme/platform/commits/"+provider.head+"/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":` + successCheck + `}`))
		case r.URL.Path == "/repos/acme/platform/commits/"+provider.head+"/status":
			_, _ = w.Write([]byte(`{"state":"success"}`))
		case r.URL.Path == "/repos/acme/platform":
			_, _ = w.Write([]byte(`{"allow_squash_merge":true}`))
		case strings.HasPrefix(r.URL.Path, "/repos/acme/platform/collaborators/"):
			_, _ = w.Write([]byte(`{"permission":"write"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/repos/acme/platform/pulls/23/merge":
			provider.merges++
			_, _ = w.Write([]byte(`{"sha":"` + mergeCommit + `","merged":true,"message":"response-body-marker"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/platform/pulls/23/reviews":
			var review map[string]string
			if err := json.NewDecoder(r.Body).Decode(&review); err != nil {
				t.Errorf("review payload: %v", err)
			}
			provider.reviews = append(provider.reviews, review)
			_, _ = w.Write([]byte(`{"id":7001,"body":"response-body-marker"}`))
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := gitHubClient{apiURL: server.URL, client: server.Client()}
	if provider.appID == "" {
		client.token = "ghp_secret_engineering"
		return client
	}
	client.appAuth = &gitHubAppAuth{appID: provider.appID, installationID: "9" + provider.appID, privateKeyPath: writeRoleTestKey(t)}
	return client
}

func (provider *identityProvider) writes() []string {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	var writes []string
	for _, request := range provider.requests {
		if strings.HasPrefix(request, "POST /repos/") || strings.HasPrefix(request, "PUT /repos/") {
			writes = append(writes, request)
		}
	}
	return writes
}

// reviewIdentityRegistry binds engineering to a personal token and, when review is not nil, review to an App.
func reviewIdentityRegistry(t *testing.T, engineering, review *identityProvider) *workerRegistry {
	t.Helper()
	clearGitHubRoleEnvironment(t)
	registry := newWorkerRegistry()
	registry.github = engineering.client(t)
	if review != nil {
		registry.githubReview = review.client(t)
	}
	registry.projects["worker:project"] = projectRecord{ID: testProjectID, GitRemote: "github.com/acme/platform"}
	registry.actionAuditPath = filepath.Join(t.TempDir(), gitHubActionAuditFile)
	return registry
}

func publishReview(t *testing.T, registry *workerRegistry, operator, event string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"body":"Looks right.","event":"` + event + `","head_sha":"` + testPullRequestHead + `"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/reviews",
		strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:12345"
	if operator != "" {
		request = withRequestAccess(request, requestAccess{user: operator})
	}
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", testProjectID)
	request.SetPathValue("number", "23")
	response := httptest.NewRecorder()
	registry.reviewGitHubPullRequest(response, request)
	return response
}

func readGitHubActionAudit(t *testing.T, registry *workerRegistry) ([]gitHubActionAudit, string) {
	t.Helper()
	contents, err := os.ReadFile(registry.actionAuditPath)
	if err != nil {
		t.Fatal(err)
	}
	var records []gitHubActionAudit
	for _, line := range strings.Split(strings.TrimSpace(string(contents)), "\n") {
		var record gitHubActionAudit
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("audit line %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records, string(contents)
}

func newEngineering() *identityProvider {
	return &identityProvider{login: "maya-operator", author: "zenchron-engineering[bot]", head: testPullRequestHead}
}

func newReviewApp() *identityProvider {
	return &identityProvider{appID: "202", slug: "zenchron-review", author: "zenchron-engineering[bot]", head: testPullRequestHead}
}

// With a review identity configured, every review, approvals included, is published as that App; when the App cannot be
// confirmed the review is refused with 503 and nothing reaches GitHub through the engineering identity.
func TestReviewPublicationUsesReviewIdentityWithoutFallback(t *testing.T) {
	engineering, review := newEngineering(), newReviewApp()
	registry := reviewIdentityRegistry(t, engineering, review)
	for _, event := range []string{"COMMENT", "REQUEST_CHANGES", "APPROVE"} {
		response := publishReview(t, registry, "maya", event)
		var result struct {
			PublishedAs string `json:"published_as"`
			PublishedBy struct {
				Role       string `json:"role"`
				ActorLogin string `json:"actor_login"`
			} `json:"published_by"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
			result.PublishedAs != event || result.PublishedBy.Role != "review" ||
			result.PublishedBy.ActorLogin != "zenchron-review[bot]" {
			t.Fatalf("%s = %d %s", event, response.Code, response.Body.String())
		}
	}
	if len(review.reviews) != 3 || review.reviews[2]["event"] != "APPROVE" || review.reviews[2]["commit_id"] != testPullRequestHead {
		t.Fatalf("review App reviews = %#v", review.reviews)
	}
	if writes := engineering.writes(); len(writes) != 0 {
		t.Fatalf("engineering identity published %v", writes)
	}

	broken := newReviewApp()
	broken.appStatus = http.StatusUnauthorized
	registry = reviewIdentityRegistry(t, engineering, broken)
	response := publishReview(t, registry, "maya", "REQUEST_CHANGES")
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "nothing was published") {
		t.Fatalf("unavailable review identity = %d %s", response.Code, response.Body.String())
	}
	if writes := append(engineering.writes(), broken.writes()...); len(writes) != 0 {
		t.Fatalf("an unavailable review identity still published: %v", writes)
	}
}

// Without a review identity, comments and change requests keep the visible, audited legacy engineering binding, and an
// APPROVE is published truthfully as a COMMENT with the approval still required named, because only a configured
// review identity approves (#1017).
func TestLegacyEngineeringReviewBindingNeverApproves(t *testing.T) {
	engineering := newEngineering()
	engineering.author = "maya"
	registry := reviewIdentityRegistry(t, engineering, nil)
	response := publishReview(t, registry, "maya", "COMMENT")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"role":"engineering (legacy)"`) ||
		!strings.Contains(response.Body.String(), `"actor_login":"maya-operator"`) {
		t.Fatalf("legacy comment = %d %s", response.Code, response.Body.String())
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/reviews",
		strings.NewReader(`{"body":"Ship it.","event":"APPROVE","head_sha":"`+testPullRequestHead+`"}`))
	request.RemoteAddr = "127.0.0.1:12345"
	request = withRequestAccess(request, requestAccess{user: "maya"})
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", testProjectID)
	request.SetPathValue("number", "23")
	response = httptest.NewRecorder()
	registry.reviewGitHubPullRequest(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"published_as":"COMMENT"`) ||
		!strings.Contains(response.Body.String(), `"approval_requirement":"approval by the configured review GitHub App is still required"`) {
		t.Fatalf("legacy approval = %d %s", response.Code, response.Body.String())
	}
	if len(engineering.reviews) != 2 || engineering.reviews[0]["event"] != "COMMENT" || engineering.reviews[1]["event"] != "COMMENT" {
		t.Fatalf("engineering reviews = %#v", engineering.reviews)
	}
	records, _ := readGitHubActionAudit(t, registry)
	if len(records) != 4 || records[1].Role != legacyEngineeringBinding || records[1].Outcome != gitHubActionSucceeded ||
		records[3].Operation != "pull_request_review:COMMENT" || records[3].Outcome != gitHubActionSucceeded ||
		!strings.Contains(records[3].Reason, "approval by the configured review GitHub App is still required") {
		t.Fatalf("legacy audit = %#v", records)
	}
}

// Without an operator session a comment is still published through the bound identity and audited with no actor, but
// an approval is refused before reaching GitHub, because the producer/reviewer conflict check needs the approver.
func TestReviewPublicationRequiresSignedInOperatorOnlyToApprove(t *testing.T) {
	engineering, review := newEngineering(), newReviewApp()
	registry := reviewIdentityRegistry(t, engineering, review)
	response := publishReview(t, registry, "", "COMMENT")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"role":"review"`) {
		t.Fatalf("sessionless comment = %d %s", response.Code, response.Body.String())
	}
	response = publishReview(t, registry, "", "APPROVE")
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "sign in") {
		t.Fatalf("sessionless approval = %d %s", response.Code, response.Body.String())
	}
	if len(review.reviews) != 1 || review.reviews[0]["event"] != "COMMENT" || len(engineering.writes()) != 0 {
		t.Fatalf("published reviews = %#v, engineering writes = %v", review.reviews, engineering.writes())
	}
	records, _ := readGitHubActionAudit(t, registry)
	if len(records) != 3 || records[1].Actor != "" || records[1].Outcome != gitHubActionSucceeded ||
		records[2].Operation != "pull_request_review:APPROVE" || records[2].Outcome != gitHubActionRefused {
		t.Fatalf("sessionless audit = %#v", records)
	}
}

// The review identity never reviews a pull request it authored or one produced by the same account as engineering, and
// an operator never approves a candidate they started or authorized for publication.
func TestReviewPublicationRefusesSelfAuthoredPullRequest(t *testing.T) {
	selfAuthored := newReviewApp()
	selfAuthored.author = "Zenchron-Review[bot]"
	sameAccount := newEngineering()
	sameAccount.login = "zenchron-review[bot]"
	for name, test := range map[string]struct {
		engineering, review *identityProvider
		event, operator     string
		want                string
	}{
		"review App authored the pull request": {newEngineering(), selfAuthored, "REQUEST_CHANGES", "maya", "authored this pull request"},
		"review is the engineering account":    {sameAccount, newReviewApp(), "COMMENT", "maya", "same account"},
		"operator started the candidate":       {newEngineering(), newReviewApp(), "APPROVE", "ada", "another person must approve"},
		"operator authorized its publication":  {newEngineering(), newReviewApp(), "APPROVE", "grace", "another person must approve"},
	} {
		t.Run(name, func(t *testing.T) {
			registry := reviewIdentityRegistry(t, test.engineering, test.review)
			registry.runs = &agentRunStore{items: map[string]agentRun{"run": {ID: "run", Repository: "github.com/acme/platform",
				PullRequestNumber: 23, CreatedBy: "ada", PublicationAuthorizations: []publicationAuthorization{
					{CommitSHA: testPullRequestHead, By: "grace", At: time.Now(), Attempt: 1}}}}}
			response := publishReview(t, registry, test.operator, test.event)
			if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), test.want) {
				t.Fatalf("review = %d %s", response.Code, response.Body.String())
			}
			if writes := append(test.engineering.writes(), test.review.writes()...); len(writes) != 0 {
				t.Fatalf("a conflicting review was published: %v", writes)
			}
		})
	}
}

func TestReviewPublicationRefusesOperatorAuthoredPullRequestWithoutRun(t *testing.T) {
	registry := &workerRegistry{}
	review := &reviewPublication{event: "APPROVE", operator: "ADA"}
	var pull gitHubPullRequest
	pull.User.Login = "ada"
	status, reason := registry.reviewConflict(context.Background(), review, "review-bot", pull, nil)
	if status != http.StatusConflict || !strings.Contains(reason, "authored this candidate") {
		t.Fatalf("conflict = %d %q", status, reason)
	}
}

func TestReviewPublicationRefusesUnlinkedAuthorApproval(t *testing.T) {
	engineering, review := newEngineering(), newReviewApp()
	review.author = "maya"
	registry := reviewIdentityRegistry(t, engineering, review)

	response := publishReview(t, registry, "maya", "APPROVE")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "authored this candidate") {
		t.Fatalf("author approval = %d %s", response.Code, response.Body.String())
	}
	if len(review.reviews) != 0 {
		t.Fatalf("author approval was published: %#v", review.reviews)
	}
}

func TestReviewPublicationRefusesWorkGraphProducerApprovalWithoutDirectRun(t *testing.T) {
	for name, producer := range map[string]agentRun{
		"producer started by operator": {ID: "producer", GraphID: "graph", CreatedBy: "maya"},
		"producer publication authorized by operator": {ID: "producer", GraphID: "graph", CreatedBy: "owner",
			PublicationAuthorizations: []publicationAuthorization{{CommitSHA: testPullRequestHead, By: "maya"}}},
	} {
		t.Run(name, func(t *testing.T) {
			engineering, review := newEngineering(), newReviewApp()
			registry := reviewIdentityRegistry(t, engineering, review)
			integration := agentRun{ID: "integrate", GraphID: "graph", CreatedBy: "owner"}
			runs := &agentRunStore{items: map[string]agentRun{"producer": producer, "integrate": integration}}
			graphs := newWorkGraphStore(runs, nil, nil, nil)
			graphs.graphs["graph"] = &workGraph{ID: "graph", Repository: "github.com/acme/platform", CreatedBy: "owner",
				Units: []workUnit{
					{planUnit: planUnit{Key: "source", Kind: unitProduce}, RunIDs: []string{"producer"}},
					{planUnit: planUnit{Key: "integrate", Kind: unitIntegrate}, Candidate: testPullRequestHead,
						RunIDs:         []string{"integrate"},
						PullRequestURL: "https://github.com/acme/platform/pull/23"},
				}}
			runs.graphs, registry.runs = graphs, runs

			response := publishReview(t, registry, "maya", "APPROVE")
			if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "another person must approve") {
				t.Fatalf("WorkGraph producer approval = %d %s", response.Code, response.Body.String())
			}
			if len(review.reviews) != 0 {
				t.Fatalf("WorkGraph producer approval was published: %#v", review.reviews)
			}
		})
	}
}

func TestWorkGraphProducedByUsesProducerAndExactPublicationLineage(t *testing.T) {
	for name, test := range map[string]struct {
		operator  string
		producer  agentRun
		candidate string
		want      bool
	}{
		"producer run creator": {operator: "maya", producer: agentRun{CreatedBy: "maya"}, candidate: testPullRequestHead, want: true},
		"exact candidate authorization": {operator: "grace", producer: agentRun{PublicationAuthorizations: []publicationAuthorization{
			{CommitSHA: testPullRequestHead, By: "grace"},
		}}, candidate: testPullRequestHead, want: true},
		"different candidate authorization": {operator: "grace", producer: agentRun{PublicationAuthorizations: []publicationAuthorization{
			{CommitSHA: strings.Repeat("1", 40), By: "grace"},
		}}, candidate: testPullRequestHead, want: false},
		"different WorkGraph candidate": {operator: "maya", producer: agentRun{CreatedBy: "maya"},
			candidate: strings.Repeat("1", 40), want: false},
	} {
		t.Run(name, func(t *testing.T) {
			test.producer.ID, test.producer.GraphID = "producer", "graph"
			integration := agentRun{ID: "integrate", GraphID: "graph", CreatedBy: "owner"}
			runs := &agentRunStore{items: map[string]agentRun{"producer": test.producer, "integrate": integration}}
			graphs := newWorkGraphStore(runs, nil, nil, nil)
			graphs.graphs["graph"] = &workGraph{ID: "graph", Repository: "github.com/acme/platform", CreatedBy: "owner",
				Units: []workUnit{
					{planUnit: planUnit{Key: "source", Kind: unitProduce}, RunIDs: []string{"producer"}},
					{planUnit: planUnit{Key: "integrate", Kind: unitIntegrate}, Candidate: test.candidate,
						RunIDs:         []string{"integrate"},
						PullRequestURL: "https://github.com/acme/platform/pull/23"},
				}}
			runs.graphs = graphs
			produced, err := (&workerRegistry{runs: runs}).workGraphProducedBy("acme", "platform", 23,
				testPullRequestHead, test.operator)
			if err != nil || produced != test.want {
				t.Fatalf("workGraphProducedBy() = %t, %v; want %t", produced, err, test.want)
			}
		})
	}
}

// Review of #1132/#1144/#1154: a produce unit that admits an earlier candidate (FromRun) continues that run's work, so the
// operator who started or authorized the admitted run produced the candidate too and may not approve it, however many
// admissions ago. Run r1 belongs to graph g1 (created by carol), which itself admitted r0 (started by bob).
func TestWorkGraphProducedByFollowsAnAdmittedCandidateBack(t *testing.T) {
	for name, test := range map[string]struct {
		operator string
		want     bool
	}{
		"the operator started the admitted run":                  {"ada", true},
		"the operator started the run the admitted run admitted": {"bob", true},
		"the operator created the admitted run's WorkGraph":      {"carol", true},
		"an unrelated operator":                                  {"dana", false},
	} {
		t.Run(name, func(t *testing.T) {
			runs := &agentRunStore{items: map[string]agentRun{
				"r0":        {ID: "r0", GraphID: "g0", CreatedBy: "bob"},
				"r1":        {ID: "r1", GraphID: "g1", CreatedBy: "ada"},
				"producer":  {ID: "producer", GraphID: "g2", CreatedBy: "erin"},
				"integrate": {ID: "integrate", GraphID: "g2", CreatedBy: "owner"},
			}}
			graphs := newWorkGraphStore(runs, nil, nil, nil)
			graphs.graphs["g0"] = &workGraph{ID: "g0", Repository: "github.com/acme/platform", CreatedBy: "frank",
				Units: []workUnit{{planUnit: planUnit{Key: "source", Kind: unitProduce}, RunIDs: []string{"r0"}}}}
			graphs.graphs["g1"] = &workGraph{ID: "g1", Repository: "github.com/acme/platform", CreatedBy: "carol",
				Units: []workUnit{{planUnit: planUnit{Key: "source", Kind: unitProduce, FromRun: "r0"}, RunIDs: []string{"r1"}}}}
			graphs.graphs["g2"] = &workGraph{ID: "g2", Repository: "github.com/acme/platform", CreatedBy: "owner",
				Units: []workUnit{
					{planUnit: planUnit{Key: "source", Kind: unitProduce, FromRun: "r1"}, RunIDs: []string{"producer"}},
					{planUnit: planUnit{Key: "integrate", Kind: unitIntegrate}, Candidate: testPullRequestHead,
						RunIDs: []string{"integrate"}, PullRequestURL: "https://github.com/acme/platform/pull/23"},
				}}
			runs.graphs = graphs
			produced, err := (&workerRegistry{runs: runs}).workGraphProducedBy("acme", "platform", 23, testPullRequestHead, test.operator)
			if err != nil || produced != test.want {
				t.Fatalf("workGraphProducedBy() = %t, %v; want %t", produced, err, test.want)
			}
		})
	}
}

func TestGitHubActionAuditSerializesConcurrentAppends(t *testing.T) {
	registry := &workerRegistry{actionAuditPath: filepath.Join(t.TempDir(), gitHubActionAuditFile)}
	const count = 32
	var writers sync.WaitGroup
	for index := 0; index < count; index++ {
		writers.Add(1)
		go func(index int) {
			defer writers.Done()
			if err := registry.appendGitHubActionAudit(gitHubActionAudit{Operation: "test", Number: index,
				Outcome: gitHubActionSucceeded}); err != nil {
				t.Errorf("append audit %d: %v", index, err)
			}
		}(index)
	}
	writers.Wait()
	contents, err := os.ReadFile(registry.actionAuditPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(contents)), "\n")
	if len(lines) != count {
		t.Fatalf("audit lines = %d, want %d", len(lines), count)
	}
	for _, line := range lines {
		var record gitHubActionAudit
		if err := json.Unmarshal([]byte(line), &record); err != nil || record.Operation != "test" {
			t.Fatalf("invalid audit line %q: %v", line, err)
		}
	}
}

func TestWorkGraphProducerCannotApproveItsCandidate(t *testing.T) {
	graphs := &workGraphStore{graphs: map[string]*workGraph{"graph": {
		ID: "graph", Repository: "github.com/acme/platform", CreatedBy: "planner", Units: []workUnit{
			{planUnit: planUnit{Key: "api", Kind: "produce"}, RunIDs: []string{"producer"}},
			{planUnit: planUnit{Key: "integrate", Kind: unitIntegrate}, Candidate: "candidate",
				RunIDs: []string{"integrate"}, PullRequestURL: "https://github.com/acme/platform/pull/23"}},
	}}}
	runs := &agentRunStore{graphs: graphs, items: map[string]agentRun{
		"producer":  {ID: "producer", GraphID: "graph", UnitKey: "api", CreatedBy: "ada"},
		"integrate": {ID: "integrate", GraphID: "graph", UnitKey: "integrate", CreatedBy: "planner"},
	}}
	registry := &workerRegistry{runs: runs}
	for _, operator := range []string{"ADA", "planner"} {
		if found, err := registry.workGraphProducedBy("acme", "platform", 23, "candidate", operator); err != nil || !found {
			t.Fatalf("WorkGraph producer or creator %s could approve their candidate", operator)
		}
	}
}

func TestReviewedRunFindsArchivedProducerAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.json")
	runID := "a0000000000000000000000000000001"
	item := maximalAgentRun(runID)
	item.Repository, item.PullRequestNumber, item.GraphID, item.UnitKey, item.CreatedBy =
		"github.com/acme/platform", 23, "graph", "api", "ada"
	store := &agentRunStore{archiveDir: path + ".archive", archived: map[string]archivedRun{
		runID: {GraphID: "graph", CreatedAt: item.CreatedAt},
	}}
	if err := os.MkdirAll(store.archiveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStateFileWithLimit(filepath.Join(store.archiveDir, runID+".json"), item, maxStoredRunBytes); err != nil {
		t.Fatal(err)
	}
	graphs := &workGraphStore{graphs: map[string]*workGraph{"graph": {
		ID: "graph", Repository: "github.com/acme/platform", CreatedBy: "planner", Units: []workUnit{
			{planUnit: planUnit{Key: "api", Kind: "produce"}, RunIDs: []string{runID}},
			{planUnit: planUnit{Key: "integrate", Kind: unitIntegrate}, Candidate: "candidate",
				RunIDs: []string{"integrate"}, PullRequestURL: "https://github.com/acme/platform/pull/23"}},
	}}}
	store.graphs = graphs
	store.items = map[string]agentRun{"integrate": {ID: "integrate", GraphID: "graph", UnitKey: "integrate", CreatedBy: "planner"}}
	registry := &workerRegistry{runs: store}
	reviewed, err := registry.reviewedRun("acme", "platform", 23)
	if err != nil || reviewed == nil {
		t.Fatalf("archived reviewed run = %#v, %v", reviewed, err)
	}
	if found, err := registry.workGraphProducedBy("acme", "platform", 23, "candidate", "ADA"); err != nil || !found {
		t.Fatal("archived WorkGraph producer could approve their candidate")
	}
}

func TestReviewPublicationRefusesUnreadableArchivedAttribution(t *testing.T) {
	missingID := "a0000000000000000000000000000001"
	archived := &agentRunStore{archiveDir: filepath.Join(t.TempDir(), "archive"), archived: map[string]archivedRun{
		missingID: {GraphID: "graph", CreatedAt: time.Now()},
	}}
	if err := os.MkdirAll(archived.archiveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	client := updateTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"login":"review-bot"}`))
		case "/repos/acme/platform/pulls/23":
			_, _ = w.Write([]byte(`{"number":23,"user":{"login":"author"},"head":{"sha":"` + testPullRequestHead + `"}}`))
		default:
			t.Errorf("unexpected GitHub request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	archived.items = map[string]agentRun{}
	registry := &workerRegistry{runs: archived, actionAuditPath: filepath.Join(t.TempDir(), gitHubActionAuditFile),
		reviewPublication: make(chan struct{}, 1)}
	review := &reviewPublication{owner: "acme", repository: "platform", number: 23, head: testPullRequestHead,
		event: "APPROVE", operator: "ada", binding: gitHubBinding{role: "review", client: client}}
	response := httptest.NewRecorder()
	registry.publishReview(response, httptest.NewRequest(http.MethodPost, "/", nil), review)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "attribution is unavailable") {
		t.Fatalf("publication = %d %s", response.Code, response.Body.String())
	}
}

// Every published or refused review is audited with the identity, installation, candidate, authority and outcome, and
// never with a token, JWT, key path or GitHub response body.
func TestReviewPublicationAuditRecordsIdentityCandidateAndOutcome(t *testing.T) {
	registry := reviewIdentityRegistry(t, newEngineering(), newReviewApp())
	if response := publishReview(t, registry, "maya", "APPROVE"); response.Code != http.StatusOK {
		t.Fatalf("approval = %d %s", response.Code, response.Body.String())
	}
	records, contents := readGitHubActionAudit(t, registry)
	if len(records) != 2 || records[0].Outcome != gitHubActionUnknown {
		t.Fatalf("audit = %s", contents)
	}
	got := records[1]
	if got.Actor != "maya" || got.Role != "review" || got.AppID != "202" || got.ActorLogin != "zenchron-review[bot]" ||
		got.InstallationID != "9202" || got.Operation != "pull_request_review:APPROVE" || got.Repository != "acme/platform" ||
		got.Number != 23 || got.CandidateSHA != testPullRequestHead || got.Authorization == "" ||
		got.Outcome != gitHubActionSucceeded || got.ObjectID != "7001" || got.Time.IsZero() {
		t.Fatalf("audit record = %#v", got)
	}
	for _, secret := range []string{"ghs_", "ghp_", "eyJ", "BEGIN", ".pem", "Bearer", "response-body-marker", "Looks right"} {
		if strings.Contains(contents, secret) {
			t.Fatalf("the audit exposes %q: %s", secret, contents)
		}
	}
	if info, err := os.Stat(registry.actionAuditPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("audit file mode = %v %v", info, err)
	}
}
