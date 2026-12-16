package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// uncertainGitHub serves the published candidate's pull request 23 as before until a merge request arrives and as
// after from then on (an empty state answers 500), answers the merge request with answer, and serves everything else
// as prerequisiteGitHub does. It counts merge requests and pull request reads.
type uncertainGitHub struct {
	prerequisiteGitHub
	mu            sync.Mutex
	before, after string
	answer        func(http.ResponseWriter, *http.Request)
	sent          bool
	merges, reads int
	unpinned      bool
}

func (provider *uncertainGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/repos/acme/platform/pulls/23":
		provider.mu.Lock()
		provider.reads++
		state := provider.before
		if provider.sent {
			state = provider.after
		}
		provider.mu.Unlock()
		if state == "" {
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(state))
	case "/repos/acme/platform/pulls/23/merge":
		var input struct {
			SHA string `json:"sha"`
		}
		decodeErr := json.NewDecoder(r.Body).Decode(&input)
		provider.mu.Lock()
		provider.merges++
		provider.sent = true
		provider.unpinned = provider.unpinned || decodeErr != nil || input.SHA != commit(4)
		provider.mu.Unlock()
		provider.answer(w, r)
	default:
		provider.prerequisiteGitHub.ServeHTTP(w, r)
	}
}

func (provider *uncertainGitHub) counts() (merges, reads int) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	return provider.merges, provider.reads
}

func openPullRequest(head string) string {
	return `{"number":23,"state":"open","draft":false,"mergeable":true,"mergeable_state":"clean","head":{"sha":"` + head +
		`"},"base":{"ref":"main"}}`
}

func mergedPullRequest(head string) string {
	return `{"number":23,"state":"closed","merged_at":"2026-12-15T10:00:00Z","merge_commit_sha":"` + commit(6) +
		`","merged_by":{"login":"zenchron-bot"},"head":{"sha":"` + head + `"},"base":{"ref":"main"}}`
}

func answerStatus(status int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "GitHub failure", status) }
}

// mergeUncertain merges pull request 23 through the endpoint against provider, with a client that gives up after
// timeout.
func mergeUncertain(t *testing.T, harness *graphHarness, provider http.Handler, asDelegate bool, timeout time.Duration) *httptest.ResponseRecorder {
	t.Helper()
	return mergeUncertainAt(t, harness, provider, asDelegate, timeout, commit(4))
}

// mergeUncertainAt is mergeUncertain with the request's expected head.
func mergeUncertainAt(t *testing.T, harness *graphHarness, provider http.Handler, asDelegate bool, timeout time.Duration,
	head string) *httptest.ResponseRecorder {
	t.Helper()
	server := httptest.NewServer(provider)
	defer server.Close()
	client := server.Client()
	client.Timeout = timeout
	registry := harness.store.registry
	registry.github.apiURL, registry.github.client, registry.github.token = server.URL, client, "token"
	body := `{"head_sha":"` + head + `"}`
	if asDelegate {
		body = `{"head_sha":"` + head + `","as_delegate":"` + delegate + `"}`
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+testProjectID+"/pull-requests/23/merge", strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", testProjectID)
	request.SetPathValue("number", "23")
	request = withRequestAccess(request, requestAccess{user: localOperator})
	response := httptest.NewRecorder()
	registry.mergeGitHubPullRequest(response, request)
	return response
}

// #1026: a merge request GitHub answers without a definite outcome is settled by one read of the pull request, never
// by a second merge request; a definite refusal is reported as it is, with no read.
func TestGitHubMergeReconcilesAnUncertainOutcome(t *testing.T) {
	reset := func(w http.ResponseWriter, _ *http.Request) {
		connection, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = connection.(*net.TCPConn).SetLinger(0)
			_ = connection.Close()
		}
	}
	stall := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	unconfirmed := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"merged":false}`)) }
	tests := []struct {
		name        string
		before      string
		answer      func(http.ResponseWriter, *http.Request)
		after       string
		wantStatus  int
		wantMessage string
		wantMerges  int
		wantReads   int
	}{
		{"502, then merged", openPullRequest(commit(4)), answerStatus(http.StatusBadGateway), mergedPullRequest(commit(4)),
			http.StatusOK, "confirmed by re-reading", 1, 2},
		{"connection reset, then merged", openPullRequest(commit(4)), reset, mergedPullRequest(commit(4)),
			http.StatusOK, "confirmed by re-reading", 1, 2},
		{"client timeout, then merged", openPullRequest(commit(4)), stall, mergedPullRequest(commit(4)),
			http.StatusOK, "confirmed by re-reading", 1, 2},
		{"merged false, then merged", openPullRequest(commit(4)), unconfirmed, mergedPullRequest(commit(4)),
			http.StatusOK, "confirmed by re-reading", 1, 2},
		{"503, still open at the same head", openPullRequest(commit(4)), answerStatus(http.StatusServiceUnavailable),
			openPullRequest(commit(4)), http.StatusBadGateway, "check it on GitHub", 1, 2},
		{"502, head moved", openPullRequest(commit(4)), answerStatus(http.StatusBadGateway), openPullRequest(commit(5)),
			http.StatusConflict, "head changed", 1, 2},
		{"502, merged at another head", openPullRequest(commit(4)), answerStatus(http.StatusBadGateway),
			mergedPullRequest(commit(5)), http.StatusConflict, "not the reviewed head", 1, 2},
		{"502, merged at the reviewed head into another branch", openPullRequest(commit(4)), answerStatus(http.StatusBadGateway),
			strings.Replace(mergedPullRequest(commit(4)), `"base":{"ref":"main"}`, `"base":{"ref":"side-branch"}`, 1),
			http.StatusConflict, "not the reviewed base", 1, 2},
		{"502, closed without a merge", openPullRequest(commit(4)), answerStatus(http.StatusBadGateway),
			strings.Replace(openPullRequest(commit(4)), `"open"`, `"closed"`, 1), http.StatusConflict, "closed", 1, 2},
		{"502, re-read fails", openPullRequest(commit(4)), answerStatus(http.StatusBadGateway), "",
			http.StatusBadGateway, "could not confirm", 1, 2},
		{"409 refusal, no re-read", openPullRequest(commit(4)), answerStatus(http.StatusConflict), mergedPullRequest(commit(4)),
			http.StatusConflict, "head or branch protection", 1, 1},
		{"422 refusal, no re-read", openPullRequest(commit(4)), answerStatus(http.StatusUnprocessableEntity),
			mergedPullRequest(commit(4)), http.StatusConflict, "head or branch protection", 1, 1},
		{"already merged before the request", mergedPullRequest(commit(4)), answerStatus(http.StatusOK), mergedPullRequest(commit(4)),
			http.StatusConflict, "no longer open", 0, 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			harness, run, _ := publishedCandidate(t, false)
			provider := &uncertainGitHub{prerequisiteGitHub: prerequisiteGitHub{base: "main"}, before: test.before,
				after: test.after, answer: test.answer}
			response := mergeUncertain(t, harness, provider, false, 500*time.Millisecond)
			merges, reads := provider.counts()
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), test.wantMessage) ||
				merges != test.wantMerges || reads != test.wantReads || provider.unpinned {
				t.Fatalf("merge = %d %q; merges %d, reads %d, unpinned %v", response.Code, response.Body.String(), merges,
					reads, provider.unpinned)
			}
			audited, _ := harness.store.get(run.ID)
			if test.wantStatus != http.StatusOK {
				if audited.MergeAudit != nil {
					t.Fatalf("an unconfirmed merge was recorded: %#v", audited.MergeAudit)
				}
				return
			}
			if !strings.Contains(response.Body.String(), commit(6)) || audited.MergeAudit == nil ||
				audited.MergeAudit.MergeCommit != commit(6) || audited.MergeAudit.HeadSHA != commit(4) {
				t.Fatalf("reconciled merge = %s, audit %#v", response.Body.String(), audited.MergeAudit)
			}
		})
	}
}

// #1026: a merge GitHub completes after it answered 5xx and after the reconciliation read still showed the pull
// request open is recorded by the next merge request, on the authority of the request that sent it, without a second
// merge request; a further request is refused and leaves the audit alone.
func TestRetriedMergeRecordsAnOutcomeGitHubSettledLater(t *testing.T) {
	for _, asDelegate := range []bool{false, true} {
		harness, run, _ := publishedCandidate(t, false)
		provider := &uncertainGitHub{prerequisiteGitHub: prerequisiteGitHub{base: "main"}, before: openPullRequest(commit(4)),
			after: openPullRequest(commit(4)), answer: answerStatus(http.StatusServiceUnavailable)}
		if response := mergeUncertain(t, harness, provider, asDelegate, time.Second); response.Code != http.StatusBadGateway {
			t.Fatalf("uncertain merge (delegate %v) = %d %s", asDelegate, response.Code, response.Body.String())
		}
		provider.mu.Lock()
		provider.after = mergedPullRequest(commit(4))
		provider.mu.Unlock()
		response := mergeUncertain(t, harness, provider, asDelegate, time.Second)
		audited, _ := harness.store.get(run.ID)
		wantBy := map[bool]string{false: localOperator, true: "delegate:" + delegate}[asDelegate]
		if merges, _ := provider.counts(); response.Code != http.StatusOK || merges != 1 || audited.MergeAudit == nil ||
			audited.MergeAudit.MergeCommit != commit(6) || audited.MergeAudit.By != wantBy {
			t.Fatalf("retry (delegate %v) = %d %s; merges %d, audit %#v", asDelegate, response.Code, response.Body.String(),
				merges, audited.MergeAudit)
		}
		// #1027: a reconciled merge also waits for the required checks on its exact merge commit before it delivers.
		if early, _ := harness.store.graphs.objectives.get(harness.graph().ObjectiveID); early.Delivery != nil {
			t.Fatalf("a reconciled merge delivered before post-merge verification (delegate %v): %#v", asDelegate, early.Delivery)
		}
		passPostMerge(t, harness, commit(6))
		delivered, _ := harness.store.graphs.objectives.get(harness.graph().ObjectiveID)
		if delivered.Delivery == nil || delivered.Delivery.MergeCommit != commit(6) {
			t.Fatalf("a reconciled merge did not deliver (delegate %v): %#v", asDelegate, delivered.Delivery)
		}
		again := mergeUncertain(t, harness, provider, asDelegate, time.Second)
		after, _ := harness.store.get(run.ID)
		if merges, _ := provider.counts(); again.Code != http.StatusConflict || merges != 1 || !after.MergeAudit.At.Equal(audited.MergeAudit.At) {
			t.Fatalf("second retry (delegate %v) = %d %s; merges %d", asDelegate, again.Code, again.Body.String(), merges)
		}
	}
}

// #1026: a merge the next request makes itself settles the earlier unknown outcome, so a later request neither records
// the merge again nor rewrites its attribution with the earlier request's authority.
func TestMergeMadeByALaterRequestSettlesTheUnknownOutcome(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	merged := func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"merged":true,"sha":"` + commit(6) + `","message":"merged"}`))
	}
	provider := &uncertainGitHub{prerequisiteGitHub: prerequisiteGitHub{base: "main"}, before: openPullRequest(commit(4)),
		after: openPullRequest(commit(4)), answer: answerStatus(http.StatusServiceUnavailable)}
	if response := mergeUncertain(t, harness, provider, true, time.Second); response.Code != http.StatusBadGateway {
		t.Fatalf("uncertain delegated merge = %d %s", response.Code, response.Body.String())
	}
	provider.mu.Lock()
	provider.answer = merged
	provider.mu.Unlock()
	if response := mergeUncertain(t, harness, provider, false, time.Second); response.Code != http.StatusOK {
		t.Fatalf("operator merge = %d %s", response.Code, response.Body.String())
	}
	recorded, _ := harness.store.get(run.ID)
	provider.mu.Lock()
	provider.after = mergedPullRequest(commit(4))
	provider.mu.Unlock()
	again := mergeUncertain(t, harness, provider, true, time.Second)
	audited, _ := harness.store.get(run.ID)
	if merges, _ := provider.counts(); again.Code != http.StatusConflict || merges != 2 || audited.MergeAudit == nil ||
		audited.MergeAudit.By != localOperator || !audited.MergeAudit.At.Equal(recorded.MergeAudit.At) {
		t.Fatalf("third request = %d %s; merges %d, audit %#v", again.Code, again.Body.String(), merges, audited.MergeAudit)
	}
}

// #1026: an earlier unknown outcome settles only a request for the same head; a request for another head is gated as
// a new one and leaves the earlier outcome for a request that asks for its head.
func TestUnknownOutcomeSettlesOnlyARequestForItsHead(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	provider := &uncertainGitHub{prerequisiteGitHub: prerequisiteGitHub{base: "main"}, before: openPullRequest(commit(4)),
		after: openPullRequest(commit(4)), answer: answerStatus(http.StatusServiceUnavailable)}
	if response := mergeUncertain(t, harness, provider, false, time.Second); response.Code != http.StatusBadGateway {
		t.Fatalf("uncertain merge = %d %s", response.Code, response.Body.String())
	}
	provider.mu.Lock()
	provider.after = mergedPullRequest(commit(4))
	provider.mu.Unlock()
	other := mergeUncertainAt(t, harness, provider, false, time.Second, commit(5))
	audited, _ := harness.store.get(run.ID)
	if other.Code != http.StatusConflict || audited.MergeAudit != nil {
		t.Fatalf("request for another head = %d %s; audit %#v", other.Code, other.Body.String(), audited.MergeAudit)
	}
	same := mergeUncertain(t, harness, provider, false, time.Second)
	audited, _ = harness.store.get(run.ID)
	if merges, _ := provider.counts(); same.Code != http.StatusOK || merges != 1 || audited.MergeAudit == nil ||
		audited.MergeAudit.MergeCommit != commit(6) {
		t.Fatalf("request for the remembered head = %d %s; merges %d, audit %#v", same.Code, same.Body.String(), merges,
			audited.MergeAudit)
	}
}

// #1026: a GitHub App token that cannot be minted means no merge request was sent; it is not an unknown outcome and
// nothing is re-read.
func TestMergeWithoutACredentialSendsNothingAndReadsNothing(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer server.Close()
	client := gitHubClient{apiURL: server.URL, client: server.Client(),
		appAuth: &gitHubAppAuth{appID: "1", installationID: "2", privateKeyPath: t.TempDir() + "/missing.pem"}}
	_, err := client.mergePullRequest(context.Background(), "acme", "platform", 23, "main", commit(4), "squash")
	if err == nil || errors.Is(err, errMergeOutcomeUnknown) || !strings.Contains(err.Error(), "no merge request was sent") ||
		requests != 0 {
		t.Fatalf("merge without a credential = %v after %d requests", err, requests)
	}
}

// #1026 amendment: the operator and the delegate merge through one handler, and every gate that is not about the
// merge authority refuses both the same way.
func TestSharedMergeGatesRefuseOperatorAndDelegateAlike(t *testing.T) {
	changes := `[{"id":1,"state":"APPROVED","commit_id":"` + commit(4) + `","author_association":"OWNER","submitted_at":"2026-12-06T10:00:00Z","user":{"login":"owner"}},` +
		`{"id":2,"state":"CHANGES_REQUESTED","commit_id":"` + commit(4) + `","author_association":"MEMBER","submitted_at":"2026-12-06T10:01:00Z","user":{"login":"reviewer"}}]`
	for _, test := range []struct {
		name, path, body string
		wantStatus       int
		wantMessage      string
	}{
		{"draft", "/repos/acme/platform/pulls/23", strings.Replace(openPullRequest(commit(4)), `"draft":false`, `"draft":true`, 1),
			http.StatusConflict, "draft pull requests cannot be merged"},
		{"head moved", "/repos/acme/platform/pulls/23", openPullRequest(commit(5)), http.StatusConflict, "head changed"},
		{"conflicts", "/repos/acme/platform/pulls/23", strings.Replace(openPullRequest(commit(4)), `"clean"`, `"dirty"`, 1),
			http.StatusConflict, "conflicting changes"},
		{"change request", "/repos/acme/platform/pulls/23/reviews", changes, http.StatusConflict, "still requests changes"},
		{"read permission", "/repos/acme/platform/collaborators/" + localOperator + "/permission", `{"permission":"read"}`,
			http.StatusForbidden, "lacks write permission"},
	} {
		for _, asDelegate := range []bool{false, true} {
			harness, run, _ := publishedCandidate(t, false)
			provider := &prerequisiteGitHub{base: "main"}
			override := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The login is escaped once by the client (r.URL.Path is decoded) or, on older clients, twice.
				if r.URL.Path == test.path || r.URL.Path == strings.ReplaceAll(test.path, " ", "%20") {
					_, _ = w.Write([]byte(test.body))
					return
				}
				provider.ServeHTTP(w, r)
			})
			response := mergeUncertain(t, harness, override, asDelegate, time.Second)
			audited, _ := harness.store.get(run.ID)
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), test.wantMessage) ||
				provider.merges != 0 || audited.MergeAudit != nil {
				t.Errorf("%s (delegate %v) = %d %s", test.name, asDelegate, response.Code, response.Body.String())
			}
		}
	}
}
