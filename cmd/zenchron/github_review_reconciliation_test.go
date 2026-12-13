package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func reviewReconciliationStores() (*agentRunStore, agentRun, *workGraph) {
	graphID := strings.Repeat("b", 32)
	run := agentRun{ID: "run", GraphID: graphID, WorkerID: strings.Repeat("a", 32), CreatedBy: "alice",
		Repository: "github.com/acme/platform", Branch: "feature", PullRequestNumber: 23, CommitSHA: commit(4)}
	graph := &workGraph{ID: graphID, Status: graphActive, Units: []workUnit{
		{planUnit: planUnit{Key: "api", Kind: unitProduce}, HandoffAt: 1},
		{planUnit: planUnit{Key: "integrate", Kind: unitIntegrate, DependsOn: []string{"api"}}, Candidate: commit(4)},
	}}
	graphs := &workGraphStore{graphs: map[string]*workGraph{graph.ID: graph}}
	store := &agentRunStore{items: map[string]agentRun{run.ID: run}, graphs: graphs,
		events: make(map[string][]agentRunEvent)}
	graphs.runs = store
	return store, run, graph
}

func reviewCreatorAccess(run agentRun) requestAccess {
	return requestAccess{enforced: true, policy: &accessFile{
		Users:   map[string][]string{"alice": {run.Repository}},
		Workers: []workerGrant{{ID: run.WorkerID, Owner: "alice"}},
	}}
}

func TestInlineCommentsReconcileAcrossReviewArrivalAndProducerClaim(t *testing.T) {
	store, run, graph := reviewReconciliationStores()
	comment := gitHubReviewComment{ID: 9, ReviewID: 8, Author: "maintainer", AuthorAssociation: "MEMBER",
		CommitSHA: run.CommitSHA, Path: "api/parser.go", Line: 12, Body: "Preserve empty rows."}
	if _, status, message := store.update(run.ID, func(item *agentRun) (int, string) {
		item.GitHubReviewComments = append(item.GitHubReviewComments, comment)
		return 0, ""
	}); status != 0 {
		t.Fatalf("persist early comment: %d %s", status, message)
	}
	allowed := reviewCreatorAccess(run)
	if outcome, status, message := store.reconcileInlineReviewComments(allowed, run.ID, 8); status != 0 || outcome != "ignored: the review is not a trusted change request" {
		t.Fatalf("comment before review = %q, %d %s", outcome, status, message)
	}
	if _, status, message := store.update(run.ID, func(item *agentRun) (int, string) {
		appendRunReview(item, runReview{ID: 8, State: "changes_requested", Author: "maintainer", CommitSHA: run.CommitSHA})
		return 0, ""
	}); status != 0 {
		t.Fatalf("persist review: %d %s", status, message)
	}
	var external gitHubReview
	external.ID = 8
	external.User.Login = "maintainer"
	if _, err := store.graphs.externalReviewFinding(run, external, run.CommitSHA, nil); err != nil {
		t.Fatalf("route submitted review snapshot: %v", err)
	}
	graph.Status = graphCompleted
	graph.Units[1].PullRequestURL = "https://github.com/acme/platform/pull/23"
	graph.Units[1].RunIDs = []string{run.ID}
	_, _, _ = store.update(run.ID, func(item *agentRun) (int, string) {
		item.UpdatedAt = time.Now().UTC()
		return 0, ""
	})
	graph.Units[0].HandoffAt = 1 // The producer has already consumed the original review finding.
	if outcome, status, message := store.reconcileInlineReviewComments(allowed, run.ID, 8); status != 0 || !strings.Contains(outcome, "inline comments added") {
		t.Fatalf("reconcile submitted review = %q, %d %s", outcome, status, message)
	}
	finding := graph.Messages[0]
	if graph.Status != graphActive || !slices.Equal(finding.GitHubReviewCommentIDs, []int64{9}) || graph.Units[0].HandoffAt != 0 ||
		!strings.Contains(finding.Body, "api/parser.go:12") {
		t.Fatalf("late comment was not durably delivered after producer claim: %#v; handoff=%d", finding, graph.Units[0].HandoffAt)
	}
	if outcome, status, message := store.reconcileInlineReviewComments(allowed, run.ID, 8); status != 0 || !strings.Contains(outcome, "already routed") ||
		len(graph.Messages) != 1 {
		t.Fatalf("review replay created another finding: %q, %d %s, messages=%d", outcome, status, message, len(graph.Messages))
	}
}

func TestInlineCommentsRecheckCreatorPermissionWhenReviewWasAlreadyRecorded(t *testing.T) {
	store, run, graph := reviewReconciliationStores()
	_, status, message := store.update(run.ID, func(item *agentRun) (int, string) {
		appendRunReview(item, runReview{ID: 8, State: "changes_requested", Author: "maintainer", CommitSHA: run.CommitSHA})
		return 0, ""
	})
	if status != 0 {
		t.Fatalf("persist review: %d %s", status, message)
	}
	comment := gitHubReviewComment{ID: 9, ReviewID: 8, Author: "maintainer", AuthorAssociation: "MEMBER",
		CommitSHA: run.CommitSHA, Path: "api/parser.go", Line: 12, Body: "Preserve empty rows."}
	if _, status, message := store.update(run.ID, func(item *agentRun) (int, string) {
		item.GitHubReviewComments = append(item.GitHubReviewComments, comment)
		return 0, ""
	}); status != 0 {
		t.Fatalf("persist comment: %d %s", status, message)
	}
	revoked := requestAccess{enforced: true, policy: &accessFile{Users: map[string][]string{"alice": {}},
		Workers: []workerGrant{{ID: run.WorkerID, Owner: "alice"}}}}
	if outcome, status, message := store.reconcileInlineReviewComments(revoked, run.ID, 8); status != 0 || !strings.Contains(outcome, "may no longer queue work") ||
		len(graph.Messages) != 0 {
		t.Fatalf("revoked creator routed review comment: %q, %d %s, messages=%#v", outcome, status, message, graph.Messages)
	}
}

func TestDeniedReviewObservationCannotRouteALaterComment(t *testing.T) {
	store, run, graph := reviewReconciliationStores()
	var event gitHubWebhookEvent
	if err := json.Unmarshal([]byte((reviewEvent{id: 8}).json(run)), &event); err != nil {
		t.Fatal(err)
	}
	denied := requestAccess{enforced: true, policy: &accessFile{Users: map[string][]string{"alice": {}},
		Workers: []workerGrant{{ID: run.WorkerID, Owner: "alice"}}}}
	if outcome, status := store.applyReviewEvent(denied, event); status != 0 || !strings.Contains(outcome, "may no longer queue work") {
		t.Fatalf("denied review event = %q, %d", outcome, status)
	}
	comment := gitHubReviewComment{ID: 9, ReviewID: 8, Author: "maintainer", AuthorAssociation: "MEMBER",
		CommitSHA: run.CommitSHA, Path: "api/parser.go", Line: 12, Body: "Preserve empty rows."}
	if _, status, message := store.update(run.ID, func(item *agentRun) (int, string) {
		item.GitHubReviewComments = append(item.GitHubReviewComments, comment)
		return 0, ""
	}); status != 0 {
		t.Fatalf("persist late comment: %d %s", status, message)
	}
	if outcome, status, message := store.reconcileInlineReviewComments(denied, run.ID, 8); status != 0 ||
		!strings.Contains(outcome, "may no longer queue work") || len(graph.Messages) != 0 {
		t.Fatalf("late comment bypassed denied review admission: %q, %d %s, messages=%#v", outcome, status, message, graph.Messages)
	}
}

func TestReviewCommentIdentityIsExactAndAggregateOmissionsAreRecorded(t *testing.T) {
	comments := []gitHubReviewComment{
		{ID: 9, Path: "api/one.go", Line: 1, Body: "first"},
		{ID: 91, Path: "api/two.go", Line: 2, Body: "second"},
	}
	body, included, omitted := appendReviewComments("review text mentions Inline comment #9", comments, nil, nil)
	if !slices.Equal(included, []int64{9, 91}) || len(omitted) != 0 || !strings.Contains(body, "api/two.go:2") {
		t.Fatalf("comment marker text caused an identity collision: %v %v %q", included, omitted, body)
	}
	large := []gitHubReviewComment{
		{ID: 92, Path: "api/large.go", Line: 3, Body: strings.Repeat("x", maxInlineCommentBody)},
		{ID: 93, Path: "api/large.go", Line: 4, Body: strings.Repeat("y", maxInlineCommentBody)},
	}
	body, included, omitted = appendReviewComments("", large, nil, nil)
	if !slices.Equal(included, []int64{92}) || !slices.Equal(omitted, []int64{93}) || !strings.Contains(body, "omitted due to the aggregate size limit") {
		t.Fatalf("aggregate omission was not accounted for: %v %v %q", included, omitted, body)
	}
	_, included, omitted = appendReviewComments("", comments[:1], []int64{9}, []int64{91})
	if !slices.Equal(included, []int64{9}) || !slices.Equal(omitted, []int64{91}) {
		t.Fatalf("replay changed exact identities: %v %v", included, omitted)
	}
}

func TestAgentRunUpdateOwnsInlineReviewCommentSlice(t *testing.T) {
	store, run, _ := reviewReconciliationStores()
	run.GitHubReviewComments = []gitHubReviewComment{
		{ID: 9, ReviewID: 8}, {ID: 10, ReviewID: 9},
	}
	store.items[run.ID] = run
	previous := store.items[run.ID].GitHubReviewComments
	if _, status, message := store.update(run.ID, func(item *agentRun) (int, string) {
		item.GitHubReviewComments = slices.DeleteFunc(item.GitHubReviewComments,
			func(comment gitHubReviewComment) bool { return comment.ReviewID == 8 })
		return 0, ""
	}); status != 0 {
		t.Fatalf("filter comments: %d %s", status, message)
	}
	if previous[0].ID != 9 || previous[1].ID != 10 {
		t.Fatalf("update mutated previously stored comment slice: %#v", previous)
	}
	updated, _ := store.get(run.ID)
	if len(updated.GitHubReviewComments) != 1 || updated.GitHubReviewComments[0].ID != 10 {
		t.Fatalf("filtered comments = %#v", updated.GitHubReviewComments)
	}
}

func TestAgentRunUpdatePreservesInlineCommentsWhenPersistenceFails(t *testing.T) {
	store, run, _ := reviewReconciliationStores()
	run.GitHubReviewComments = []gitHubReviewComment{
		{ID: 9, ReviewID: 8}, {ID: 10, ReviewID: 9},
	}
	store.items[run.ID] = run
	previous := store.items[run.ID].GitHubReviewComments
	store.path = t.TempDir() + "/missing/agent-runs.json"
	if _, status, _ := store.update(run.ID, func(item *agentRun) (int, string) {
		item.GitHubReviewComments = slices.DeleteFunc(item.GitHubReviewComments,
			func(comment gitHubReviewComment) bool { return comment.ReviewID == 8 })
		return 0, ""
	}); status != http.StatusInternalServerError {
		t.Fatalf("update with failed persistence returned %d", status)
	}
	stored, _ := store.get(run.ID)
	if len(previous) != 2 || previous[0].ID != 9 || previous[1].ID != 10 ||
		!slices.Equal(stored.GitHubReviewComments, previous) {
		t.Fatalf("failed update changed previous or stored comments: previous=%#v stored=%#v", previous,
			stored.GitHubReviewComments)
	}
}

func TestAgentRunUpdateDoesNotRaceWithInlineCommentReaders(t *testing.T) {
	store, run, _ := reviewReconciliationStores()
	run.GitHubReviewComments = []gitHubReviewComment{{ID: 1, ReviewID: 8}}
	store.items[run.ID] = run
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		for range 100 {
			item, exists := store.get(run.ID)
			if exists {
				for _, comment := range item.GitHubReviewComments {
					_ = comment.ID
				}
			}
		}
	}()
	go func() {
		defer workers.Done()
		for id := range 100 {
			_, _, _ = store.update(run.ID, func(item *agentRun) (int, string) {
				item.GitHubReviewComments = append(item.GitHubReviewComments,
					gitHubReviewComment{ID: int64(id + 2), ReviewID: 8})
				item.GitHubReviewComments = slices.DeleteFunc(item.GitHubReviewComments,
					func(comment gitHubReviewComment) bool { return comment.ID == int64(id+2) })
				return 0, ""
			})
		}
	}()
	workers.Wait()
}
