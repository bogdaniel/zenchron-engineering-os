package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInlineCommentDeletionAtEqualTimestampIsTerminal(t *testing.T) {
	updatedAt := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	graph := &workGraph{ID: "12345678", Status: graphActive, Units: []workUnit{
		{planUnit: planUnit{Key: "api", Kind: unitProduce}},
		{planUnit: planUnit{Key: "integrate", Kind: unitIntegrate}, Candidate: commit(4)},
	}}
	graphs := &workGraphStore{graphs: map[string]*workGraph{graph.ID: graph}}
	run := agentRun{GraphID: graph.ID}
	review := runReview{ID: 901, Author: "maintainer", CommitSHA: commit(4)}
	if _, _, err := graphs.externalReviewCommentFinding(run, review, 910, "pkg/export.go", 23, "Original text.", updatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := graphs.externalReviewCommentRevision(run, review, 910, updatedAt, "", 0, "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := graphs.externalReviewCommentRevision(run, review, 910, updatedAt, "", 0, "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := graphs.externalReviewCommentRevision(run, review, 910, updatedAt.Add(time.Minute), "pkg/export.go", 23,
		"Delayed edit.", false); err != nil {
		t.Fatal(err)
	}
	finding := graph.Messages[0]
	if !finding.ReviewCommentWithdrawn || finding.ReviewCommentRevision != 2 || strings.Contains(finding.Body, "Delayed edit") {
		t.Fatalf("equal-time deletion or terminal tombstone was lost: %#v", finding)
	}
}

func TestPendingInlineDeletionRacingReviewAdmissionSurvivesRestart(t *testing.T) {
	t.Setenv("ZENCHRON_GITHUB_WEBHOOK_SECRET", webhookSecret)
	harness, run, _ := publishedCandidate(t, false)
	updatedAt := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	commentEvent := func(action, body, delivery string) *httptest.ResponseRecorder {
		payload := fmt.Sprintf(`{"action":%q,"repository":{"full_name":"acme/platform"},`+
			`"pull_request":{"number":23,"state":"open","head":{"ref":%q,"sha":%q}},`+
			`"comment":{"id":910,"pull_request_review_id":901,"commit_id":%q,"path":"pkg/export.go",`+
			`"line":23,"body":%q,"author_association":"MEMBER","updated_at":%q,"user":{"login":"maintainer"}}}`,
			action, run.Branch, run.CommitSHA, run.CommitSHA, body, updatedAt.Format(time.RFC3339))
		return deliver(harness.server, webhookSecret, "pull_request_review_comment", delivery, payload)
	}
	if response := commentEvent("created", "Remove me.", "pending-create"); response.Code != http.StatusOK {
		t.Fatalf("record pending inline comment: HTTP %d %s", response.Code, response.Body.String())
	}
	parent := reviewEvent{id: 901, body: "Please address the inline finding."}.json(run)
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	go func() {
		<-start
		responses <- deliver(harness.server, webhookSecret, "pull_request_review", "parent-admission", parent)
	}()
	go func() {
		<-start
		responses <- commentEvent("deleted", "", "pending-delete")
	}()
	close(start)
	for range 2 {
		if response := <-responses; response.Code != http.StatusOK {
			t.Fatalf("race review admission with deletion: HTTP %d %s", response.Code, response.Body.String())
		}
	}
	assertWithdrawn(t, harness)
	graphs := harness.store.graphs
	reopened, err := openAgentRunStore(harness.path, harness.store.registry, harness.store.agents)
	if err != nil {
		t.Fatal(err)
	}
	reopened.graphs = graphs
	graphs.runs = reopened
	harness.store = reopened
	harness.server = newMuxWithStores(graphs.objectives, graphs.workflows, reopened.agents,
		graphs.objectives.products, reopened.registry, reopened)
	if pending, _ := reopened.get(run.ID); len(pending.PendingReviewComments) != 0 {
		t.Fatalf("restart restored a withdrawn pending comment: %#v", pending.PendingReviewComments)
	}
	if response := commentEvent("created", "Remove me.", "delayed-create-after-restart"); response.Code != http.StatusOK {
		t.Fatalf("replay delayed create after restart: HTTP %d %s", response.Code, response.Body.String())
	}
	assertWithdrawn(t, harness)
}

func TestPendingInlineEditAfterReviewObservationReconcilesLatestRevision(t *testing.T) {
	t.Setenv("ZENCHRON_GITHUB_WEBHOOK_SECRET", webhookSecret)
	harness, run, _ := publishedCandidate(t, false)
	createdAt := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	updatedAt := createdAt.Add(time.Minute)
	commentEvent := func(action, body, delivery string, timestamp time.Time) *httptest.ResponseRecorder {
		payload := fmt.Sprintf(`{"action":%q,"repository":{"full_name":"acme/platform"},`+
			`"pull_request":{"number":23,"state":"open","head":{"ref":%q,"sha":%q}},`+
			`"comment":{"id":910,"pull_request_review_id":901,"commit_id":%q,"path":"pkg/export.go",`+
			`"line":23,"body":%q,"author_association":"MEMBER","updated_at":%q,"user":{"login":"maintainer"}}}`,
			action, run.Branch, run.CommitSHA, run.CommitSHA, body, timestamp.Format(time.RFC3339))
		return deliver(harness.server, webhookSecret, "pull_request_review_comment", delivery, payload)
	}
	if response := commentEvent("created", "Original text.", "pending-create", createdAt); response.Code != http.StatusOK {
		t.Fatalf("record pending inline comment: HTTP %d %s", response.Code, response.Body.String())
	}
	review := runReview{ID: 901, State: "changes_requested", Author: "maintainer", CommitSHA: run.CommitSHA}
	if _, status, message := harness.store.update(run.ID, func(item *agentRun) (int, string) {
		appendRunReview(item, review)
		return 0, ""
	}); status != 0 {
		t.Fatalf("persist parent review observation: %d %s", status, message)
	}
	if response := commentEvent("edited", "Latest edited text.", "pending-edit", updatedAt); response.Code != http.StatusOK {
		t.Fatalf("edit pending inline comment: HTTP %d %s", response.Code, response.Body.String())
	}
	if messages := messagesOf(harness.graph(), messageFinding); len(messages) != 0 {
		t.Fatalf("edit before reconciliation created a finding early: %#v", messages)
	}
	if pending, _ := harness.store.get(run.ID); len(pending.PendingReviewComments) != 1 ||
		pending.PendingReviewComments[0].Body != "Latest edited text." {
		t.Fatalf("edit did not retain the latest pending revision: %#v", pending.PendingReviewComments)
	}

	graphs := harness.store.graphs
	reopened, err := openAgentRunStore(harness.path, harness.store.registry, harness.store.agents)
	if err != nil {
		t.Fatal(err)
	}
	reopened.graphs = graphs
	graphs.runs = reopened
	harness.store = reopened
	harness.server = newMuxWithStores(graphs.objectives, graphs.workflows, reopened.agents,
		graphs.objectives.products, reopened.registry, reopened)
	if _, status := reopened.reconcilePendingReviewComments(requestAccess{}, run.ID, review); status != 0 {
		t.Fatalf("reconcile pending edited comment: HTTP %d", status)
	}
	if response := commentEvent("edited", "Latest edited text.", "pending-edit-replay", updatedAt); response.Code != http.StatusOK {
		t.Fatalf("replay edited comment after restart: HTTP %d %s", response.Code, response.Body.String())
	}
	messages := messagesOf(harness.graph(), messageFinding)
	if len(messages) != 1 || !strings.Contains(messages[0].Body, "Latest edited text.") ||
		strings.Contains(messages[0].Body, "Original text.") {
		t.Fatalf("restart or replay lost the latest single finding: %#v", messages)
	}
	if pending, _ := reopened.get(run.ID); len(pending.PendingReviewComments) != 0 {
		t.Fatalf("reconciled comment remains pending: %#v", pending.PendingReviewComments)
	}
}

func TestDelayedInlineCreateUsesRetainedEditedRevision(t *testing.T) {
	t.Setenv("ZENCHRON_GITHUB_WEBHOOK_SECRET", webhookSecret)
	harness, run, _ := publishedCandidate(t, false)
	createdAt := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	updatedAt := createdAt.Add(time.Minute)
	commentEvent := func(action, body, delivery string, timestamp time.Time) *httptest.ResponseRecorder {
		payload := fmt.Sprintf(`{"action":%q,"repository":{"full_name":"acme/platform"},`+
			`"pull_request":{"number":23,"state":"open","head":{"ref":%q,"sha":%q}},`+
			`"comment":{"id":910,"pull_request_review_id":901,"commit_id":%q,"path":"pkg/export.go",`+
			`"line":23,"body":%q,"author_association":"MEMBER","updated_at":%q,"user":{"login":"maintainer"}}}`,
			action, run.Branch, run.CommitSHA, run.CommitSHA, body, timestamp.Format(time.RFC3339))
		return deliver(harness.server, webhookSecret, "pull_request_review_comment", delivery, payload)
	}
	parent := reviewEvent{id: 901, body: "Please address the inline finding."}.json(run)
	if response := deliver(harness.server, webhookSecret, "pull_request_review", "parent-admission", parent); response.Code != http.StatusOK {
		t.Fatalf("admit parent review: HTTP %d %s", response.Code, response.Body.String())
	}
	if response := commentEvent("edited", "Latest edited text.", "edit-before-create", updatedAt); response.Code != http.StatusOK {
		t.Fatalf("receive edit before create: HTTP %d %s", response.Code, response.Body.String())
	}
	if messages := inlineReviewFindings(harness.graph()); len(messages) != 0 {
		t.Fatalf("edit before create routed an inline finding: %#v", messages)
	}
	if response := commentEvent("created", "Original text.", "delayed-create", createdAt); response.Code != http.StatusOK {
		t.Fatalf("receive delayed create: HTTP %d %s", response.Code, response.Body.String())
	}
	if response := commentEvent("created", "Original text.", "delayed-create-replay", createdAt); response.Code != http.StatusOK {
		t.Fatalf("replay delayed create: HTTP %d %s", response.Code, response.Body.String())
	}
	messages := inlineReviewFindings(harness.graph())
	if len(messages) != 1 || !strings.Contains(messages[0].Body, "Latest edited text.") ||
		strings.Contains(messages[0].Body, "Original text.") {
		t.Fatalf("delayed create did not route exactly one finding with the latest text: %#v", messages)
	}
	if pending, _ := harness.store.get(run.ID); len(pending.PendingReviewComments) != 0 {
		t.Fatalf("applied comment remains pending: %#v", pending.PendingReviewComments)
	}
}

func inlineReviewFindings(graph workGraph) []graphMessage {
	var findings []graphMessage
	for _, message := range graph.Messages {
		if message.Type == messageFinding && strings.Contains(message.Title, "inline comment #") {
			findings = append(findings, message)
		}
	}
	return findings
}

func assertWithdrawn(t *testing.T, harness *graphHarness) {
	t.Helper()
	for _, message := range harness.graph().Messages {
		if strings.Contains(message.Title, "inline comment #910") && !message.ReviewCommentWithdrawn {
			t.Fatalf("deletion race left an actionable finding: %#v", message)
		}
	}
}
