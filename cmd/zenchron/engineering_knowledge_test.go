package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const knowledgeRepository = "github.com/acme/platform"

func engineeringKnowledgeHarness(t *testing.T) (*workGraphStore, string, string, requestAccess) {
	t.Helper()
	productID := strings.Repeat("d", 32)
	objectiveID := strings.Repeat("a", 32)
	products := &productStore{items: map[string]product{productID: {ID: productID, Name: "Platform",
		KnowledgeRevision: 4, AccessRepositories: map[string]string{testProjectID: knowledgeRepository}}}}
	objectives := newObjectiveStore(products)
	objectives.items[objectiveID] = objective{ID: objectiveID, ProductID: productID, Revision: 2}
	store := &workGraphStore{graphs: map[string]*workGraph{}, archived: map[string]archivedGraph{}, archive: map[string]any{},
		runs: &agentRunStore{items: map[string]agentRun{}, archived: map[string]archivedRun{}}, objectives: objectives}
	return store, productID, objectiveID, requestAccess{enforced: true, user: "alice", repositories: []string{knowledgeRepository},
		policy: &accessFile{}}
}

func addKnowledgeObligation(store *workGraphStore, id, productID, objectiveID, repository, criterion string) {
	store.objectives.obligations.mu.Lock()
	store.objectives.obligations.items[id] = regressionObligation{ID: id, ProductID: productID,
		ObjectiveID: objectiveID, ObjectiveRevision: 2, Repository: repository, Criterion: criterion,
		Method: "go test ./...", Status: obligationActive, OriginGraph: "graph-origin", OriginRun: "run-origin",
		OriginCandidate: commit(4), OriginEvidence: "private evidence", Files: []string{"private.go"},
		History: []obligationEvent{{At: time.Unix(100, 0).UTC(), Action: "created"}}}
	store.objectives.obligations.mu.Unlock()
}

func getEngineeringKnowledge(t *testing.T, store *workGraphStore, productID string, access requestAccess) (int, engineeringKnowledge, string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/products/{id}/engineering-knowledge", store.engineeringKnowledge)
	request := withRequestAccess(httptest.NewRequest(http.MethodGet,
		"/api/v1/products/"+productID+"/engineering-knowledge", nil), access)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	var result engineeringKnowledge
	if response.Code == http.StatusOK {
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
			t.Fatalf("decode engineering knowledge: %v", err)
		}
	} else if response.Body.Len() == 0 {
		t.Fatal("engineering knowledge error response was empty")
	}
	return response.Code, result, response.Body.String()
}

func TestEngineeringKnowledgeAuthorizedObjectivesAndProvenance(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	graph := &workGraph{ID: strings.Repeat("b", 32), ObjectiveID: objectiveID, Repository: knowledgeRepository,
		Status: graphCompleted, BaseCommit: commit(6), Units: []workUnit{{Key: "api", HandoffAt: 3}}, Messages: []graphMessage{
			{ID: "finding", Type: messageFinding, From: "review", To: []string{"api"}, Title: "Check boundary", File: "api.go",
				Commit: commit(2), CreatedAt: time.Unix(200, 0).UTC()},
			{ID: "question", Type: messageDecisionRequest, From: "api", Body: "Keep the format?"},
			{ID: "resolution", Type: messageDecisionResolution, Resolves: "question", Body: "Keep JSON.", By: "alice",
				CreatedAt: time.Unix(300, 0).UTC()},
		}}
	store.graphs[graph.ID] = graph
	addKnowledgeObligation(store, "obligation-visible", productID, objectiveID, knowledgeRepository, "Preserve JSON output")

	status, result, _ := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || result.KnowledgeRevision != 4 || len(result.Findings) != 1 ||
		result.Findings[0].MessageID != "finding" || result.Findings[0].SourceCommit != commit(2) ||
		!result.Findings[0].Addressed || len(result.Decisions) != 1 || result.Decisions[0].Resolution != "Keep JSON." ||
		result.Decisions[0].ResolvedBy != "alice" || len(result.RegressionObligations) != 1 ||
		result.RegressionObligations[0].Criterion != "Preserve JSON output" {
		t.Fatalf("authorized engineering knowledge = HTTP %d, %#v", status, result)
	}
}

func TestEngineeringKnowledgeDoesNotLeakInaccessibleObjective(t *testing.T) {
	store, productID, _, access := engineeringKnowledgeHarness(t)
	hiddenProductID := strings.Repeat("e", 32)
	hiddenObjectiveID := strings.Repeat("f", 32)
	products := store.objectives.products
	products.mu.Lock()
	products.items[hiddenProductID] = product{ID: hiddenProductID,
		AccessRepositories: map[string]string{strings.Repeat("8", 32): "github.com/acme/private"}}
	products.mu.Unlock()
	store.objectives.mu.Lock()
	store.objectives.items[hiddenObjectiveID] = objective{ID: hiddenObjectiveID, ProductID: hiddenProductID, Revision: 9}
	store.objectives.mu.Unlock()
	addKnowledgeObligation(store, "obligation-hidden", productID, hiddenObjectiveID, knowledgeRepository, "SECRET-CRITERION")

	status, result, body := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.RegressionObligations) != 0 || result.Truncated.RegressionObligations ||
		strings.Contains(body, "SECRET-CRITERION") || strings.Contains(body, "private evidence") || strings.Contains(body, "private.go") {
		t.Fatalf("inaccessible Objective leaked through engineering knowledge: HTTP %d %s", status, body)
	}
}

func TestEngineeringKnowledgeExcludesCrossProductObligations(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	otherProductID := strings.Repeat("e", 32)
	products := store.objectives.products
	products.mu.Lock()
	products.items[otherProductID] = product{ID: otherProductID,
		AccessRepositories: map[string]string{testProjectID: knowledgeRepository}}
	products.mu.Unlock()
	addKnowledgeObligation(store, "obligation-foreign", otherProductID, objectiveID,
		knowledgeRepository, "FOREIGN-CRITERION")

	status, result, body := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.RegressionObligations) != 0 || strings.Contains(body, "FOREIGN-CRITERION") {
		t.Fatalf("cross-product obligation appeared: HTTP %d %s", status, body)
	}
}

func TestEngineeringKnowledgeCountsOnlyAuthorizedObligations(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	hiddenObjectiveID := strings.Repeat("f", 32)
	store.objectives.mu.Lock()
	store.objectives.items[hiddenObjectiveID] = objective{ID: hiddenObjectiveID,
		ProductID: strings.Repeat("e", 32), Revision: 9}
	store.objectives.mu.Unlock()
	addKnowledgeObligation(store, "obligation-visible", productID, objectiveID, knowledgeRepository, "Visible criterion")
	addKnowledgeObligation(store, "obligation-hidden", productID, hiddenObjectiveID, knowledgeRepository, "SECRET-CRITERION")
	addKnowledgeObligation(store, "obligation-repository", productID, objectiveID,
		"github.com/acme/secret", "UNAUTHORIZED-REPOSITORY")

	status, result, body := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.RegressionObligations) != 1 || result.Truncated.RegressionObligations ||
		result.RegressionObligations[0].Criterion != "Visible criterion" || strings.Contains(body, "SECRET-CRITERION") ||
		strings.Contains(body, "UNAUTHORIZED-REPOSITORY") {
		t.Fatalf("filtered obligation count or payload = HTTP %d %s", status, body)
	}
}

func archivedKnowledgeGraph(objectiveID string, index int) *workGraph {
	id := fmt.Sprintf("%032x", index+1)
	return &workGraph{ID: id, ObjectiveID: objectiveID, Repository: knowledgeRepository, Status: graphCompleted,
		BaseCommit: commit(5), CreatedAt: time.Unix(int64(1000+index), 0).UTC(),
		Units: []workUnit{{Key: "api", RunIDs: []string{"archived-run-" + id}}}, Messages: []graphMessage{
			{ID: "finding-" + id, Type: messageFinding, From: "review", Title: "Concern " + id, File: "api.go",
				Commit: commit(3), CreatedAt: time.Unix(int64(1000+index), 0).UTC()},
			{ID: "question-" + id, Type: messageDecisionRequest, From: "api", Body: "Question " + id},
			{ID: "resolution-" + id, Type: messageDecisionResolution, Resolves: "question-" + id, Body: "Answer",
				By: "alice", CreatedAt: time.Unix(int64(1000+index), 0).UTC()},
		}}
}

func TestEngineeringKnowledgeCompleteArchivedHistoryStaysComplete(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	graph := archivedKnowledgeGraph(objectiveID, 0)
	store.archived[graph.ID] = graph.archiveEntry()
	store.archive[graph.ID+".json"] = graph
	store.runs.archived["archived-run-"+graph.ID] = archivedRun{GraphID: graph.ID}

	status, result, _ := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || !result.Complete || result.IncompleteReason != "" || result.History.ArchivedRead != 1 ||
		len(result.Findings) != 1 || result.Findings[0].SourceCommit != commit(3) || len(result.Decisions) != 1 {
		t.Fatalf("complete archived engineering knowledge = HTTP %d, %#v", status, result)
	}
}

func TestEngineeringKnowledgeReportsMissingAndUnreadableArchive(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	store.archiveDir = t.TempDir()
	readable, unreadable, missing := archivedKnowledgeGraph(objectiveID, 0), archivedKnowledgeGraph(objectiveID, 1),
		archivedKnowledgeGraph(objectiveID, 2)
	if err := writeStateFileWithLimit(filepath.Join(store.archiveDir, readable.ID+".json"), readable,
		maxGraphStateFileSize); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.archiveDir, unreadable.ID+".json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, graph := range []*workGraph{readable, unreadable, missing} {
		store.archived[graph.ID] = graph.archiveEntry()
	}

	status, result, _ := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || result.Complete || result.History.ArchivedRead != 1 || result.History.Unreadable != 1 ||
		result.History.Missing != 1 || !strings.Contains(result.IncompleteReason, "could not be read") ||
		!strings.Contains(result.IncompleteReason, "have no record") || len(result.Findings) != 1 {
		t.Fatalf("missing/unreadable archive = HTTP %d, %#v", status, result)
	}
}

func TestEngineeringKnowledgeBoundsArchivedRecordReads(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	store.archiveDir = t.TempDir()
	for index := range maxKnowledgeArchiveReads + 2 {
		graph := archivedKnowledgeGraph(objectiveID, index)
		store.archived[graph.ID] = graph.archiveEntry()
		record := []byte("{unreadable: the two oldest records must never be read")
		if index >= 2 {
			var err error
			if record, err = json.Marshal(graph); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(store.archiveDir, graph.ID+".json"), record, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	status, result, _ := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || result.History.ArchivedRead != maxKnowledgeArchiveReads || result.History.Unreadable != 0 ||
		result.History.NotRead != 2 || result.Complete || !strings.Contains(result.IncompleteReason, "were not read") ||
		len(result.Decisions) != maxKnowledgeDecisions || result.Truncated.Decisions || !result.Truncated.Findings {
		t.Fatalf("bounded archive reads = HTTP %d, history %#v, reason %q, decisions %d", status, result.History,
			result.IncompleteReason, len(result.Decisions))
	}
}

func TestEngineeringKnowledgeExcludesUnfinishedAndUnresolvedAndOrdersNewestFirst(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	running := archivedKnowledgeGraph(objectiveID, 0)
	running.Status = graphActive
	store.graphs[running.ID] = running
	older, newer := archivedKnowledgeGraph(objectiveID, 1), archivedKnowledgeGraph(objectiveID, 2)
	newer.Messages = append(newer.Messages, graphMessage{ID: "open-question", Type: messageDecisionRequest,
		From: "api", Body: "UNRESOLVED-QUESTION"})
	store.graphs[older.ID], store.graphs[newer.ID] = older, newer

	status, result, body := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.Findings) != 2 || len(result.Decisions) != 2 ||
		result.Findings[0].GraphID != newer.ID || result.Decisions[0].GraphID != newer.ID ||
		strings.Contains(body, running.ID) || strings.Contains(body, "UNRESOLVED-QUESTION") {
		t.Fatalf("finished, resolved, newest-first knowledge = HTTP %d %s", status, body)
	}
}

func TestEngineeringKnowledgeConcurrentReadsWithGraphMutation(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	graph := archivedKnowledgeGraph(objectiveID, 0)
	store.graphs[graph.ID] = graph
	archived := archivedKnowledgeGraph(objectiveID, 1)
	store.archived[archived.ID] = archived.archiveEntry()
	store.archive[archived.ID+".json"] = archived

	var wait sync.WaitGroup
	wait.Go(func() {
		for index := range 200 {
			store.mu.Lock()
			graph.Messages = append(graph.Messages, graphMessage{ID: "late-" + strconv.Itoa(index), Type: messageFinding,
				From: "review", CreatedAt: time.Unix(int64(index), 0).UTC()})
			store.mu.Unlock()
		}
	})
	for range 4 {
		wait.Go(func() {
			for range 25 {
				if status, _, _ := getEngineeringKnowledge(t, store, productID, access); status != http.StatusOK {
					t.Errorf("concurrent engineering knowledge = HTTP %d", status)
				}
			}
		})
	}
	wait.Wait()
}

func TestEngineeringKnowledgeCapsCollectionsAndHidesInvisibleProduct(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	graph := &workGraph{ID: strings.Repeat("b", 32), ObjectiveID: objectiveID, Repository: knowledgeRepository,
		Status: graphCompleted}
	for index := range maxKnowledgeFindings + 1 {
		graph.Messages = append(graph.Messages, graphMessage{ID: "finding-" + strconv.Itoa(index), Type: messageFinding,
			From: "review", CreatedAt: time.Unix(int64(index), 0).UTC()})
		graph.Messages = append(graph.Messages, graphMessage{ID: "question-" + strconv.Itoa(index), Type: messageDecisionRequest,
			From: "api", Body: "Question", CreatedAt: time.Unix(int64(index), 0).UTC()}, graphMessage{
			ID: "resolution-" + strconv.Itoa(index), Type: messageDecisionResolution, Resolves: "question-" + strconv.Itoa(index),
			Body: "Resolution", By: "alice", CreatedAt: time.Unix(int64(index), 0).UTC()})
	}
	store.graphs[graph.ID] = graph
	for index := range maxKnowledgeRegressionObligations + 1 {
		addKnowledgeObligation(store, "obligation-"+strconv.Itoa(index), productID, objectiveID,
			knowledgeRepository, "Criterion")
	}

	status, result, _ := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.Findings) != maxKnowledgeFindings || !result.Truncated.Findings ||
		len(result.Decisions) != maxKnowledgeDecisions || !result.Truncated.Decisions ||
		len(result.RegressionObligations) != maxKnowledgeRegressionObligations || !result.Truncated.RegressionObligations {
		t.Fatalf("bounded engineering knowledge = HTTP %d, findings %d, decisions %d, obligations %d, truncation %#v",
			status, len(result.Findings), len(result.Decisions), len(result.RegressionObligations), result.Truncated)
	}
	if status, _, _ := getEngineeringKnowledge(t, store, productID,
		requestAccess{enforced: true, repositories: []string{"github.com/acme/private"}, policy: &accessFile{}}); status != http.StatusNotFound {
		t.Fatalf("invisible product engineering knowledge = HTTP %d, want 404", status)
	}
}

func TestEngineeringKnowledgeOmitsUnrecordedObligationSince(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	addKnowledgeObligation(store, "obligation-no-history", productID, objectiveID, knowledgeRepository, "Criterion")
	store.objectives.obligations.mu.Lock()
	item := store.objectives.obligations.items["obligation-no-history"]
	item.History = nil
	store.objectives.obligations.items["obligation-no-history"] = item
	store.objectives.obligations.mu.Unlock()

	status, result, body := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.RegressionObligations) != 1 || result.RegressionObligations[0].Since != nil ||
		strings.Contains(body, "since") {
		t.Fatalf("obligation without history = HTTP %d %s", status, body)
	}
}

func TestEngineeringKnowledgeUnindexedArchivedGraphPastReadLimit(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	for index := range maxKnowledgeArchiveReads {
		graph := archivedKnowledgeGraph(objectiveID, index)
		graph.Messages = graph.Messages[1:]
		store.archived[graph.ID] = graph.archiveEntry()
		store.archive[graph.ID+".json"] = graph
	}
	legacy := archivedKnowledgeGraph(objectiveID, -1)
	store.archived[legacy.ID] = legacy.summary()
	store.archive[legacy.ID+".json"] = legacy

	status, result, body := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.Findings) != 0 || result.Complete || result.History.NotRead != 1 ||
		strings.Contains(body, legacy.ID) {
		t.Fatalf("unindexed archived graph past the read limit = HTTP %d %s, history %#v", status, body, result.History)
	}
}

func TestEngineeringKnowledgeLeavesMissingFindingCommitUnknown(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	graph := archivedKnowledgeGraph(objectiveID, 0)
	graph.Messages[0].Commit = ""
	store.graphs[graph.ID] = graph

	status, result, _ := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.Findings) != 1 || result.Findings[0].SourceCommit != "" {
		t.Fatalf("finding without a commit = HTTP %d, %#v", status, result.Findings)
	}
}
