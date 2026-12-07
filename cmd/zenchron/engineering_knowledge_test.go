package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func decodeKnowledge(t *testing.T, harness *obligationHarness, access requestAccess) engineeringKnowledge {
	t.Helper()
	response := harness.callAs(access, http.MethodGet, "/api/v1/products/"+harness.productID+"/engineering-knowledge", "")
	var body engineeringKnowledge
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil || response.Code != http.StatusOK {
		t.Fatalf("engineering knowledge HTTP %d: %v", response.Code, err)
	}
	return body
}

// #279 B1-B4: findings of finished graphs only, newest first with the addressed flag; resolved decisions with their
// resolution, actor and time; obligations on accessible repositories with provenance, active first; archived graphs
// are read, and one that cannot be read makes the answer incomplete instead of empty.
func TestEngineeringKnowledgeProjectsFindingsDecisionsAndObligations(t *testing.T) {
	harness := newObligationHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	harness.produce("Polish styles", "style.css", "styles look right")
	finished, running, archived := strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("3", 32)
	harness.finishedGraph(finished, objectiveID, "pay.go", "Double charge")
	harness.finishedGraph(running, objectiveID, "pay.go", "Still in progress")
	harness.finishedGraph(archived, objectiveID, "old.go", "Archived finding")
	graphs := harness.store.graphs
	resolvedAt := time.Now().Add(2 * time.Hour).UTC()
	graphs.mu.Lock()
	graphs.graphs[running].Status = graphActive
	graph := graphs.graphs[finished]
	graph.BaseCommit = commit(9)
	graph.Messages = append(graph.Messages,
		graphMessage{ID: "q1", Type: messageDecisionRequest, From: "api", Body: "Which provider?"},
		graphMessage{ID: "q2", Type: messageDecisionRequest, From: "api", Body: "Unanswered?"},
		graphMessage{ID: "r1", Type: messageDecisionResolution, Resolves: "q1", By: "owner", Body: "Use Stripe.", CreatedAt: resolvedAt})
	graphs.mu.Unlock()
	obligations := harness.store.graphs.objectives.obligations
	since := time.Now().UTC()
	for index, entry := range []struct{ id, repository, status string }{{"a1", "github.com/acme/platform", obligationRetired},
		{"a2", "github.com/acme/platform", obligationActive}, {"a3", "github.com/acme/secret", obligationActive}} {
		obligations.items[entry.id] = regressionObligation{ID: entry.id, ProductID: harness.productID, Repository: entry.repository,
			ObjectiveID: objectiveID, Criterion: "Checkout works", Method: evidenceBrowser, Status: entry.status, OriginGraph: finished,
			OriginRun: "run", OriginCandidate: commit(1), OriginEvidence: "playwright", Files: []string{"pay.go"},
			History: []obligationEvent{{At: since.Add(time.Duration(index) * time.Minute), By: "zenchron", Action: "created"}}}
	}
	shop := graphs.objectives.products.items[harness.productID]
	shop.AccessRepositories = map[string]string{testProjectID: "github.com/acme/platform"}
	graphs.objectives.products.items[harness.productID] = shop
	limited := requestAccess{enforced: true, user: "dev", repositories: []string{"github.com/acme/platform"}}

	// Archive one finished graph: its findings stay in the projection.
	graphs.archiveDir = t.TempDir()
	graphs.mu.Lock()
	graphs.graphs[archived].UpdatedAt = time.Now().Add(-2 * archiveIdle)
	if _, err := graphs.archiveFinishedLocked(); err != nil {
		graphs.mu.Unlock()
		t.Fatal(err)
	}
	graphs.mu.Unlock()

	body := decodeKnowledge(t, harness, limited)
	if !body.Complete || body.IncompleteReason != "" {
		t.Fatalf("complete = %v (%q)", body.Complete, body.IncompleteReason)
	}
	titles := []string{}
	for _, finding := range body.Findings {
		titles = append(titles, fmt.Sprintf("%s/%v", finding.Title, finding.Addressed))
	}
	want := "Unanswered " + finished + "/false"
	if len(body.Findings) != 4 || !strings.Contains(strings.Join(titles, ","), "Archived finding/true") ||
		strings.Contains(strings.Join(titles, ","), "Still in progress") || !strings.HasPrefix(titles[0], "Unanswered ") ||
		!strings.Contains(strings.Join(titles, ","), want) {
		t.Fatalf("findings = %v", titles)
	}
	for _, finding := range body.Findings {
		if finding.GraphID == finished && (finding.SourceCommit != commit(9) || finding.ObjectiveID != objectiveID || finding.Repository == "") {
			t.Fatalf("finding lacks its source = %#v", finding)
		}
	}
	if len(body.Decisions) != 1 || body.Decisions[0].Question != "Which provider?" || body.Decisions[0].Resolution != "Use Stripe." ||
		body.Decisions[0].ResolvedBy != "owner" || !body.Decisions[0].ResolvedAt.Equal(resolvedAt) || body.Decisions[0].MessageID != "q1" {
		t.Fatalf("decisions = %#v", body.Decisions)
	}
	if len(body.RegressionObligations) != 2 || body.RegressionObligations[0].ID != "a2" || body.RegressionObligations[1].ID != "a1" ||
		body.RegressionObligations[0].OriginGraph != finished || body.RegressionObligations[0].OriginCandidate != commit(1) {
		t.Fatalf("obligations = %#v", body.RegressionObligations)
	}

	// An archived record that cannot be read leaves the answer incomplete, with what could be read.
	if err := os.WriteFile(filepath.Join(graphs.archiveDir, archived+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	body = decodeKnowledge(t, harness, limited)
	if body.Complete || body.IncompleteReason == "" || len(body.Findings) != 2 {
		t.Fatalf("unreadable archive: complete %v reason %q findings %d", body.Complete, body.IncompleteReason, len(body.Findings))
	}

	outsider := requestAccess{enforced: true, user: "outsider", repositories: []string{"github.com/other/repo"}}
	if code := harness.callAs(outsider, http.MethodGet, "/api/v1/products/"+harness.productID+"/engineering-knowledge", "").Code; code != http.StatusNotFound {
		t.Fatalf("invisible product = %d, want 404", code)
	}
}

// #279 B1: findings are bounded, newest first, and the bound is reported.
func TestEngineeringKnowledgeBoundsFindings(t *testing.T) {
	harness := newObligationHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	harness.produce("Polish styles", "style.css", "styles look right")
	titles := make([]string, 60)
	for index := range titles {
		titles[index] = fmt.Sprintf("Finding %02d", index)
	}
	harness.finishedGraph(strings.Repeat("1", 32), objectiveID, "pay.go", titles...)
	body := decodeKnowledge(t, harness, requestAccess{})
	if len(body.Findings) != maxKnowledgeFindings || !body.Truncated.Findings || body.Truncated.Decisions ||
		body.Findings[1].Title != "Finding 59" || body.Limits.Findings != maxKnowledgeFindings {
		t.Fatalf("bounded findings: %d, truncated %#v, second %q", len(body.Findings), body.Truncated, body.Findings[1].Title)
	}
}
