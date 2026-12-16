package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// prerequisiteGitHub serves pull request 23 of acme/platform, the published candidate, eligible for an operator and a
// delegated merge, plus every prerequisite pull request in pulls ("merged", "open" or "error") by path, and counts
// merges. A "merged" pull request was merged into main, a "merged-side" one into scratch/side.
type prerequisiteGitHub struct {
	base   string
	pulls  map[string]string
	merges int
}

func (provider *prerequisiteGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	repository := "/repos/acme/platform"
	if state, listed := provider.pulls[r.URL.Path]; listed {
		switch state {
		case "error":
			http.Error(w, "unavailable", http.StatusInternalServerError)
		case "merged", "merged-side":
			base := map[string]string{"merged": "main", "merged-side": "scratch/side"}[state]
			_, _ = fmt.Fprintf(w, `{"number":31,"state":"closed","merged_at":"2026-12-14T10:00:00Z","head":{"sha":"%s"},"base":{"ref":"%s"}}`,
				commit(8), base)
		default:
			_, _ = fmt.Fprintf(w, `{"number":31,"state":"open","head":{"sha":"%s"}}`, commit(8))
		}
		return
	}
	switch r.URL.Path {
	case repository + "/pulls/23":
		_, _ = w.Write([]byte(`{"number":23,"state":"open","draft":false,"mergeable":true,"mergeable_state":"clean","head":{"sha":"` +
			commit(4) + `"},"base":{"ref":"` + provider.base + `"}}`))
	case repository + "/commits/" + commit(4) + "/check-runs":
		_, _ = w.Write([]byte(`{"check_runs":[{"name":"go","status":"completed","conclusion":"success"}]}`))
	case repository + "/commits/" + commit(4) + "/status":
		_, _ = w.Write([]byte(`{"state":"pending","statuses":[]}`))
	case repository + "/pulls/23/reviews":
		_, _ = w.Write([]byte(`[{"id":1,"state":"APPROVED","commit_id":"` + commit(4) +
			`","author_association":"OWNER","submitted_at":"2026-12-06T10:00:00Z","user":{"login":"owner"}}]`))
	case repository:
		_, _ = w.Write([]byte(`{"allow_squash_merge":true}`))
	case repository + "/collaborators/" + localOperator + "/permission", repository + "/collaborators/local%20operator/permission":
		_, _ = w.Write([]byte(`{"permission":"write"}`))
	case repository + "/pulls/23/merge":
		provider.merges++
		_, _ = w.Write([]byte(`{"sha":"` + commit(7) + `","merged":true,"message":"merged"}`))
	default:
		http.NotFound(w, r)
	}
}

// mergeThrough merges pull request 23 through the endpoint, as the operator or as the delegate.
func mergeThrough(t *testing.T, harness *graphHarness, provider *prerequisiteGitHub, asDelegate bool) *httptest.ResponseRecorder {
	t.Helper()
	server := httptest.NewServer(provider)
	defer server.Close()
	registry := harness.store.registry
	registry.github.apiURL, registry.github.client, registry.github.token = server.URL, server.Client(), "token"
	body := `{"head_sha":"` + commit(4) + `"}`
	if asDelegate {
		body = `{"head_sha":"` + commit(4) + `","as_delegate":"` + delegate + `"}`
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

// seedPrerequisite adds a work item the published candidate's item, or item dependent when given, depends on. A
// positive pull request number gives it a completed WorkGraph whose integration published that pull request in
// repository ("acme/name").
func seedPrerequisite(t *testing.T, harness *graphHarness, id, title, status, dependent, repository string, pull int) {
	t.Helper()
	objectives, graphs, runs := harness.store.graphs.objectives, harness.store.graphs, harness.store
	if dependent == "" {
		dependent = harness.graph().ObjectiveID
	}
	now := time.Now().UTC()
	objectives.mu.Lock()
	objectives.items[id] = objective{ID: id, Title: title, Kind: kindObjective, Status: status, Revision: 1, CreatedAt: now, UpdatedAt: now}
	item := objectives.items[dependent]
	item.DependsOn = append(item.DependsOn, id)
	objectives.items[dependent] = item
	objectives.mu.Unlock()
	if pull < 1 {
		return
	}
	graphID, runID := strings.Repeat(id[31:], 31)+"1", strings.Repeat(id[31:], 31)+"2"
	// A copy of the published candidate's run is a valid stored record; only what names its pull request differs.
	published, found := runs.runForPullRequest("github.com/acme/platform", 23)
	if !found {
		t.Fatal("the published candidate's run is missing")
	}
	// Copies of the candidate's plan and graph are valid stored records too.
	graphs.mu.Lock()
	source := graphs.graphs[published.GraphID]
	graph := *source
	graph.ID, graph.ObjectiveID, graph.Status, graph.Repository = graphID, id, graphCompleted, "github.com/"+repository
	graph.Units = []workUnit{*source.integrationUnit()}
	graph.Units[0].RunIDs, graph.Units[0].DependsOn = []string{runID}, nil
	plan := graphs.plans[source.ObjectiveID][source.PlanRevision-1]
	plan.ObjectiveID, plan.GraphID = id, graphID
	graphs.plans[id], graphs.graphs[graphID] = []objectivePlan{plan}, &graph
	err := graphs.persistLocked()
	graphs.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	runs.mu.Lock()
	published.ID, published.GraphID, published.Repository = runID, graphID, "github.com/"+repository
	published.PullRequestNumber, published.PullRequestURL = pull, fmt.Sprintf("https://github.com/%s/pull/%d", repository, pull)
	published.MergeAudit, published.CreatedAt = nil, now.Add(-time.Hour)
	runs.items[runID] = published
	err = runs.persistLocked()
	runs.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

// setStatus changes a work item's status, as a person editing it does.
func setStatus(harness *graphHarness, id, status string) {
	objectives := harness.store.graphs.objectives
	objectives.mu.Lock()
	defer objectives.mu.Unlock()
	item := objectives.items[id]
	item.Status = status
	objectives.items[id] = item
}

const prerequisiteID = "0000000000000000000000000000000a"

// #1043: no one merges a Zenchron pull request before the work its item depends on is completed and merged.
func TestMergeRefusesUntilEveryPrerequisiteIsMerged(t *testing.T) {
	other := "/repos/acme/storefront/pulls/31"
	for _, asDelegate := range []bool{false, true} {
		for name, test := range map[string]struct {
			status, pull string
			delivered    bool
			published    bool
			code         int
			reason       string
		}{
			"reopened after approval":       {status: "in_progress", code: http.StatusConflict, reason: `prerequisite "Schema" is not completed`},
			"delivered by a governed merge": {status: "completed", delivered: true, code: http.StatusOK},
			"completed by a person, no PR":  {status: "completed", code: http.StatusOK},
			"completed with its PR open":    {status: "completed", published: true, pull: "open", code: http.StatusConflict, reason: "pull request #31 is not merged"},
			"completed with its PR merged":  {status: "completed", published: true, pull: "merged", code: http.StatusOK},
			"its PR merged into a side branch": {status: "completed", published: true, pull: "merged-side", code: http.StatusConflict,
				reason: "pull request #31 was merged into scratch/side, not main"},
			"its PR state unavailable": {status: "completed", published: true, pull: "error", code: http.StatusBadGateway, reason: "nothing was merged"},
		} {
			harness, run, _ := publishedCandidate(t, false)
			repository := ""
			number := 0
			if test.published || test.delivered {
				repository, number = "acme/storefront", 31
			}
			seedPrerequisite(t, harness, prerequisiteID, "Schema", test.status, "", repository, number)
			if test.delivered {
				objectives := harness.store.graphs.objectives
				graphID, runID := strings.Repeat(prerequisiteID[31:], 31)+"1", strings.Repeat(prerequisiteID[31:], 31)+"2"
				objectives.mu.Lock()
				item := objectives.items[prerequisiteID]
				item.Delivery = &objectiveDelivery{RunID: runID, GraphID: graphID,
					PullRequestURL: "https://github.com/acme/storefront/pull/30", MergeCommit: commit(3)}
				objectives.items[prerequisiteID] = item
				objectives.mu.Unlock()
			}
			// The prerequisite's pull request is read from its own repository; acme/platform has no #31.
			provider := &prerequisiteGitHub{base: "main", pulls: map[string]string{other: test.pull}}
			response := mergeThrough(t, harness, provider, asDelegate)
			audited, _ := harness.store.get(run.ID)
			label := fmt.Sprintf("%s (delegate %v)", name, asDelegate)
			if response.Code != test.code || !strings.Contains(response.Body.String(), test.reason) {
				t.Fatalf("%s: merge = %d %q, want %d %q", label, response.Code, response.Body.String(), test.code, test.reason)
			}
			if test.code != http.StatusOK {
				if provider.merges != 0 || audited.MergeAudit != nil {
					t.Fatalf("%s: refused merge reached GitHub %d times, audit %#v", label, provider.merges, audited.MergeAudit)
				}
				continue
			}
			want := mergePrerequisite{ItemID: prerequisiteID}
			switch {
			case test.delivered:
				want.PullRequestURL, want.MergeCommit = "https://github.com/acme/storefront/pull/30", commit(3)
			case test.published:
				want.PullRequestURL = "https://github.com/acme/storefront/pull/31"
			}
			if provider.merges != 1 || audited.MergeAudit == nil || len(audited.MergeAudit.Prerequisites) != 1 ||
				audited.MergeAudit.Prerequisites[0] != want {
				t.Fatalf("%s: merges %d, audit %#v, want prerequisite %#v", label, provider.merges, audited.MergeAudit, want)
			}
		}
	}
}

// #1043: a missing prerequisite, or one whose descendant is still open, refuses.
func TestMergeRefusesAnUnreadableOrOpenPrerequisiteTree(t *testing.T) {
	harness, _, _ := publishedCandidate(t, false)
	seedPrerequisite(t, harness, prerequisiteID, "Checkout", "completed", "", "", 0)
	now := time.Now().UTC()
	objectives := harness.store.graphs.objectives
	child := "0000000000000000000000000000000b"
	objectives.mu.Lock()
	objectives.items[child] = objective{ID: child, Title: "Payments", Kind: kindTask, ParentID: prerequisiteID, Status: "completed",
		Revision: 1, CreatedAt: now, UpdatedAt: now}
	objectives.mu.Unlock()
	// The child was completed by hand while the pull request Zenchron published for it is open.
	seedPrerequisite(t, harness, child, "Payments", "completed", "", "acme/platform", 31)
	provider := &prerequisiteGitHub{base: "main", pulls: map[string]string{"/repos/acme/platform/pulls/31": "open"}}
	if response := mergeThrough(t, harness, provider, false); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), `prerequisite "Payments"`) || provider.merges != 0 {
		t.Fatalf("merge with an open descendant PR = %d %s", response.Code, response.Body.String())
	}
	objectives.mu.Lock()
	delete(objectives.items, prerequisiteID)
	objectives.mu.Unlock()
	if response := mergeThrough(t, harness, provider, false); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "unavailable") || provider.merges != 0 {
		t.Fatalf("merge with a missing prerequisite = %d %s", response.Code, response.Body.String())
	}
}

// #1043: the dependency of an ancestor holds the candidate's merge too.
func TestMergeWaitsForTheDependenciesOfAncestors(t *testing.T) {
	harness, _, _ := publishedCandidate(t, false)
	now := time.Now().UTC()
	objectives := harness.store.graphs.objectives
	parent, item := "0000000000000000000000000000000c", harness.graph().ObjectiveID
	objectives.mu.Lock()
	objectives.items[parent] = objective{ID: parent, Title: "Epic", Kind: kindObjective, Status: "in_progress", Revision: 1, CreatedAt: now, UpdatedAt: now}
	candidate := objectives.items[item]
	candidate.Kind, candidate.ParentID = kindTask, parent
	objectives.items[item] = candidate
	objectives.mu.Unlock()
	seedPrerequisite(t, harness, prerequisiteID, "Schema", "in_progress", parent, "", 0)
	provider := &prerequisiteGitHub{base: "main"}
	if response := mergeThrough(t, harness, provider, false); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), `prerequisite "Schema" is not completed`) || provider.merges != 0 {
		t.Fatalf("merge before the ancestor's dependency = %d %s", response.Code, response.Body.String())
	}
}

// #1043: a stack A <- B <- C merges in order, waiting for both A's and B's pull requests.
func TestStackedPullRequestsMergeInOrder(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	middle := "0000000000000000000000000000000e"
	seedPrerequisite(t, harness, middle, "Middle", "in_progress", "", "acme/platform", 31)
	seedPrerequisite(t, harness, prerequisiteID, "Bottom", "completed", middle, "acme/platform", 32)
	pulls := map[string]string{"/repos/acme/platform/pulls/31": "open", "/repos/acme/platform/pulls/32": "open"}
	provider := &prerequisiteGitHub{base: "main", pulls: pulls}
	for step, want := range []struct {
		middleStatus, middlePull, bottomPull string
		code                                 int
		reason                               string
	}{
		{"in_progress", "open", "open", http.StatusConflict, `prerequisite "Middle" is not completed`},
		{"completed", "open", "open", http.StatusConflict, "pull request #31 is not merged"},
		{"completed", "merged", "open", http.StatusConflict, "pull request #32 is not merged"},
		{"completed", "merged", "merged", http.StatusOK, ""},
	} {
		setStatus(harness, middle, want.middleStatus)
		pulls["/repos/acme/platform/pulls/31"] = want.middlePull
		pulls["/repos/acme/platform/pulls/32"] = want.bottomPull
		response := mergeThrough(t, harness, provider, false)
		if response.Code != want.code || !strings.Contains(response.Body.String(), want.reason) {
			t.Fatalf("step %d: merge = %d %s, want %d %q", step, response.Code, response.Body.String(), want.code, want.reason)
		}
	}
	if audited, _ := harness.store.get(run.ID); provider.merges != 1 || audited.MergeAudit == nil {
		t.Fatalf("stack top merged %d times, audit %#v", provider.merges, audited.MergeAudit)
	}
}

// #1043: a completed direct prerequisite does not hide an unmerged prerequisite of that prerequisite.
func TestMergeWaitsForTransitivePrerequisites(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	middle, bottom := "0000000000000000000000000000000e", "0000000000000000000000000000000f"
	seedPrerequisite(t, harness, middle, "Middle", "completed", "", "acme/platform", 31)
	seedPrerequisite(t, harness, bottom, "Bottom", "completed", middle, "acme/platform", 32)
	pulls := map[string]string{"/repos/acme/platform/pulls/31": "merged", "/repos/acme/platform/pulls/32": "open"}
	provider := &prerequisiteGitHub{base: "main", pulls: pulls}
	if response := mergeThrough(t, harness, provider, false); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "pull request #32 is not merged") || provider.merges != 0 {
		t.Fatalf("merge before the transitive prerequisite = %d %s", response.Code, response.Body.String())
	}
	pulls["/repos/acme/platform/pulls/32"] = "merged"
	if response := mergeThrough(t, harness, provider, false); response.Code != http.StatusOK {
		t.Fatalf("merge after both prerequisites = %d %s", response.Code, response.Body.String())
	}
	audited, _ := harness.store.get(run.ID)
	if provider.merges != 1 || audited.MergeAudit == nil || len(audited.MergeAudit.Prerequisites) != 2 ||
		audited.MergeAudit.Prerequisites[0].ItemID != middle || audited.MergeAudit.Prerequisites[1].ItemID != bottom {
		t.Fatalf("transitive prerequisites not audited: merges %d, audit %#v", provider.merges, audited.MergeAudit)
	}
}

// #1043: a governed delivery into another branch of the same repository does not satisfy this candidate's prerequisite.
func TestMergeRefusesDeliveryIntoAnotherTargetBranch(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	seedPrerequisite(t, harness, prerequisiteID, "Schema", "completed", "", "acme/platform", 31)
	graphID, runID := strings.Repeat(prerequisiteID[31:], 31)+"1", strings.Repeat(prerequisiteID[31:], 31)+"2"
	objectives := harness.store.graphs.objectives
	objectives.mu.Lock()
	item := objectives.items[prerequisiteID]
	item.Delivery = &objectiveDelivery{RunID: runID, GraphID: graphID, PullRequestURL: "https://github.com/acme/platform/pull/31",
		MergeCommit: commit(3)}
	objectives.items[prerequisiteID] = item
	objectives.mu.Unlock()
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.graphs[graphID].BaseBranch = "release"
	if err := graphs.persistLocked(); err != nil {
		graphs.mu.Unlock()
		t.Fatal(err)
	}
	graphs.mu.Unlock()
	provider := &prerequisiteGitHub{base: "main"}
	response := mergeThrough(t, harness, provider, false)
	audited, _ := harness.store.get(run.ID)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "was delivered to release, not candidate target main") ||
		provider.merges != 0 || audited.MergeAudit != nil {
		t.Fatalf("merge with delivery to another target = %d %s, merges %d, audit %#v", response.Code, response.Body.String(),
			provider.merges, audited.MergeAudit)
	}
}

// #1043: the prerequisite edges are read from persisted state, so a restarted control plane still refuses.
func TestPrerequisiteRefusalSurvivesRestart(t *testing.T) {
	harness, _, _ := publishedCandidate(t, false)
	seedPrerequisite(t, harness, prerequisiteID, "Schema", "completed", "", "acme/platform", 31)
	harness.restart()
	provider := &prerequisiteGitHub{base: "main", pulls: map[string]string{"/repos/acme/platform/pulls/31": "open"}}
	if response := mergeThrough(t, harness, provider, false); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "pull request #31 is not merged") || provider.merges != 0 {
		t.Fatalf("merge after restart = %d %s", response.Code, response.Body.String())
	}
}

// #1043: a Zenchron pull request retargeted onto another branch was never verified there; neither path merges it.
func TestMergeRefusesRetargetedZenchronPullRequest(t *testing.T) {
	for _, asDelegate := range []bool{false, true} {
		harness, run, _ := publishedCandidate(t, false)
		provider := &prerequisiteGitHub{base: "feature/a"}
		response := mergeThrough(t, harness, provider, asDelegate)
		audited, _ := harness.store.get(run.ID)
		prefix := map[bool]string{false: "merge refused: ", true: "delegated merge refused: "}[asDelegate]
		if response.Code != http.StatusConflict || !strings.HasPrefix(response.Body.String(), prefix) ||
			!strings.Contains(response.Body.String(), "targets feature/a, not its candidate's base main") ||
			provider.merges != 0 || audited.MergeAudit != nil {
			t.Fatalf("retargeted merge (delegate %v) = %d %s", asDelegate, response.Code, response.Body.String())
		}
	}
}
