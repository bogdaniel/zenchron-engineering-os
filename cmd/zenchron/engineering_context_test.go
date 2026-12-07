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
	"unicode/utf8"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// finishedGraph records a completed WorkGraph of objectiveID whose review reported findings on file, addressed to "api".
func (harness *obligationHarness) finishedGraph(id, objectiveID, file string, titles ...string) {
	repository := harness.graph().Repository
	graphs := harness.store.graphs
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	// Finished just now, so it stays live until archiving's idle time passes (#744).
	graph := &workGraph{ID: id, ObjectiveID: objectiveID, Status: graphCompleted, Repository: repository, UpdatedAt: time.Now(),
		Units: []workUnit{{planUnit: planUnit{Key: "api", Kind: unitProduce}}}}
	for index, title := range titles {
		graph.Messages = append(graph.Messages, graphMessage{Type: messageFinding, From: "check", To: []string{"api"},
			Title: title, File: file, CreatedAt: time.Now().Add(time.Duration(index) * time.Second)})
	}
	graph.Messages = append(graph.Messages, graphMessage{Type: messageHandoff, From: "api"})
	graph.Units[0].HandoffAt = len(graph.Messages)
	graph.Messages = append(graph.Messages, graphMessage{Type: messageFinding, From: "operator", To: []string{"api"},
		Title: "Unanswered " + id, File: file, CreatedAt: time.Now().Add(time.Hour)})
	graphs.graphs[id] = graph
}

func (harness *obligationHarness) objectiveOf(productID string) string {
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Earlier work","product_id":"`+productID+`"}`)
	var item objective
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
		harness.t.Fatalf("create objective: %d %v", response.Code, err)
	}
	return item.ID
}

// #57: a producer is told earlier findings on its files, matching decision documents and the verification it faces.
func TestRunContextCarriesEngineeringContextWithProvenance(t *testing.T) {
	harness := newObligationHarness(t)
	otherProduct := strings.Repeat("e", 32)
	harness.store.graphs.objectives.products.items[otherProduct] = product{ID: otherProduct, Name: "Other"}
	sameObjective, otherObjective := harness.objectiveOf(harness.productID), harness.objectiveOf(otherProduct)

	// Without a model, earlier work or a known diff, none of the sections appears.
	harness.produce("Polish styles", "style.css", "styles look right")
	bare := harness.store.graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "check"})
	for _, heading := range []string{"Earlier findings", "Architecture decisions", "\nVerification:"} {
		if strings.Contains(bare, heading) {
			t.Fatalf("an empty section %q appears:\n%s", heading, bare)
		}
	}

	harness.finishedGraph(strings.Repeat("1", 32), sameObjective, "style.css", "Clamp was lost")
	harness.finishedGraph(strings.Repeat("2", 32), otherObjective, "style.css", "Other product finding")
	harness.finishedGraph(strings.Repeat("3", 32), sameObjective, "README.md", "Unrelated file finding")
	products := harness.store.graphs.objectives.products
	linked := products.items[harness.productID]
	model := &repositoryModelResult{}
	for _, path := range []string{"docs/adr/0001-work-queue.md", "docs/specs/billing.md", "cmd/work"} {
		model.Modules = append(model.Modules, struct {
			Path     string `json:"path"`
			Purpose  string `json:"purpose"`
			Language string `json:"language"`
		}{Path: path, Purpose: "documents"})
	}
	model.Commands.Test = "go test ./..."
	linked.RepositoryModels = []repositoryModel{{Status: "admitted", Repository: harness.graph().Repository, Commit: commit(5),
		Provenance: "inferred by Mapper", Model: model}}
	products.items[harness.productID] = linked
	registry := harness.store.registry
	registry.mu.Lock()
	for key, project := range registry.projects {
		project.Verification = workerapi.VerificationSetupConfigured
		registry.projects[key] = project
	}
	registry.mu.Unlock()

	context := harness.store.graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "api"})
	for _, want := range []string{
		"Earlier findings on these files",
		"- Clamp was lost (style.css; work graph 111111111111; a handoff followed)",
		"- Unanswered 11111111111111111111111111111111 (style.css; work graph 111111111111; not addressed)",
		"Architecture decisions and specifications",
		"- docs/adr/0001-work-queue.md: matched 'work'",
		"inferred by Mapper; this run starts from 999999999999",
		"\nVerification:",
		"- The worker runs its configured verification commands on every candidate",
		"- test: go test ./... (repository model at 555555555555, advisory)",
	} {
		if !strings.Contains(context, want) {
			t.Fatalf("context lacks %q:\n%s", want, context)
		}
	}
	for _, unwanted := range []string{"Other product finding", "Unrelated file finding", "billing.md", "cmd/work"} {
		if strings.Contains(context, unwanted) {
			t.Fatalf("context includes %q:\n%s", unwanted, context)
		}
	}
}

func TestEngineeringContextIsCapped(t *testing.T) {
	harness := newObligationHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	harness.produce("Polish styles", "style.css", "styles look right")
	var titles []string
	for index := range 30 {
		titles = append(titles, fmt.Sprintf("Finding %02d %s", index, strings.Repeat("é", 400)))
	}
	file := strings.Repeat("é", 150)
	harness.finishedGraph(strings.Repeat("1", 32), objectiveID, file, titles...)
	graphID := harness.graph().ID
	graphs := harness.store.graphs
	graphs.mu.Lock()
	context := graphs.engineeringContext(graphs.graphs[graphID], harness.productID, "Polish", []string{file})
	graphs.mu.Unlock()
	if !strings.HasSuffix(context, "[engineering context truncated at 4 KiB]\n") ||
		len(context) > maxEngineeringContextSize+len("\n[engineering context truncated at 4 KiB]\n") {
		t.Fatalf("context of %d bytes is not capped:\n%s", len(context), context)
	}
	if !utf8.ValidString(context) {
		t.Fatal("the capped context is not valid UTF-8")
	}
	if strings.Count(context, "\n- ") > maxEarlierFindings || strings.Contains(context, "Finding 00") {
		t.Fatalf("context does not keep only the latest findings:\n%s", context)
	}
}

// #744: earlier findings come from archived graphs of the same repository too, through their index entries, so no
// archived record is read; an entry indexed before findings were recorded is read from its record, and when that
// record is unreadable the readable findings stay and the context says history is missing.
func TestEarlierFindingsReadArchivedGraphsOfTheRepository(t *testing.T) {
	harness := newObligationHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	harness.produce("Polish styles", "style.css", "styles look right")
	harness.finishedGraph(strings.Repeat("1", 32), objectiveID, "style.css", "Archived finding")
	harness.finishedGraph(strings.Repeat("2", 32), objectiveID, "style.css", "Other repository finding")
	harness.setGraph(strings.Repeat("2", 32), graphCompleted, "other/repository")
	graphs := harness.store.graphs
	graphs.archiveDir = t.TempDir()
	graphs.mu.Lock()
	for _, id := range []string{strings.Repeat("1", 32), strings.Repeat("2", 32)} {
		graphs.graphs[id].UpdatedAt = time.Now().Add(-2 * archiveIdle)
	}
	count, err := graphs.archiveFinishedLocked()
	graphs.mu.Unlock()
	if err != nil || count != 2 {
		t.Fatalf("archiving the finished graphs = %d, %v", count, err)
	}
	if err := os.WriteFile(filepath.Join(graphs.archiveDir, strings.Repeat("2", 32)+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	context := harness.store.graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "api"})
	if !strings.Contains(context, "- Archived finding (style.css; work graph 111111111111;") ||
		strings.Contains(context, "could not be read") {
		t.Fatalf("context lacks the archived graph's finding or reads another repository's record:\n%s", context)
	}

	// The finding is answered from the index: its record is not read.
	if err := os.Remove(filepath.Join(graphs.archiveDir, strings.Repeat("1", 32)+".json")); err != nil {
		t.Fatal(err)
	}
	context = harness.store.graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "api"})
	if !strings.Contains(context, "- Archived finding (style.css; work graph 111111111111;") ||
		strings.Contains(context, "could not be read") {
		t.Fatalf("an indexed archived finding needed its record:\n%s", context)
	}

	// An unreadable record of an entry indexed before findings were recorded does not drop the live graphs' findings.
	harness.finishedGraph(strings.Repeat("3", 32), objectiveID, "style.css", "Live finding")
	graphs.mu.Lock()
	legacy := graphs.archived[strings.Repeat("1", 32)]
	legacy.FindingsIndexed, legacy.Findings = false, nil
	graphs.archived[strings.Repeat("1", 32)] = legacy
	graphs.mu.Unlock()
	context = harness.store.graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "api"})
	if !strings.Contains(context, "- Live finding (style.css; work graph 333333333333;") ||
		!strings.Contains(context, "Some archived work of this repository could not be read") {
		t.Fatalf("an unreadable archived record hid live findings or went unmentioned:\n%s", context)
	}
}

// #744 review: an archived graph indexed before findings were recorded is read once and re-indexed with its findings,
// so later claims need no record; graphs beyond the per-claim read bound are named apart from unreadable ones.
func TestEarlierFindingsReindexLegacyArchivedGraphs(t *testing.T) {
	harness := newObligationHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	harness.produce("Polish styles", "style.css", "styles look right")
	id := strings.Repeat("1", 32)
	harness.finishedGraph(id, objectiveID, "style.css", "Archived finding")
	graphs := harness.store.graphs
	graphs.archiveDir = t.TempDir()
	graphs.mu.Lock()
	graphs.graphs[id].UpdatedAt = time.Now().Add(-2 * archiveIdle)
	if _, err := graphs.archiveFinishedLocked(); err != nil {
		graphs.mu.Unlock()
		t.Fatal(err)
	}
	legacy := graphs.archived[id]
	legacy.FindingsIndexed, legacy.Findings = false, nil
	graphs.archived[id] = legacy
	graphs.mu.Unlock()

	if context := graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "api"}); !strings.Contains(context, "- Archived finding (style.css;") {
		t.Fatalf("the legacy archived graph's finding is missing:\n%s", context)
	}
	entries := map[string]archivedGraph{}
	if err := loadIndexLog(graphs.graphArchiveIndexPath(), entries); err != nil || !entries[id].FindingsIndexed ||
		len(entries[id].Findings) == 0 || !graphs.archived[id].FindingsIndexed {
		t.Fatalf("legacy entry not re-indexed: %v %+v", err, entries[id])
	}
	if err := os.Remove(filepath.Join(graphs.archiveDir, id+".json")); err != nil {
		t.Fatal(err)
	}
	if context := graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "api"}); !strings.Contains(context, "- Archived finding (style.css;") ||
		strings.Contains(context, "could not be read") {
		t.Fatalf("a re-indexed graph still needed its record:\n%s", context)
	}

	// Legacy entries without records: the first maxLegacyFindingReads are unreadable, the rest over the bound.
	repository := harness.graph().Repository
	graphs.mu.Lock()
	for index := range maxLegacyFindingReads + 2 {
		graphs.indexArchivedLocked(fmt.Sprintf("%032x", 0xa0+index), archivedGraph{ObjectiveID: objectiveID,
			Repository: repository, Status: graphCompleted, CreatedAt: time.Now().UTC()})
	}
	graphs.mu.Unlock()
	context := graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "api"})
	overCap := fmt.Sprintf(historyOverCapWarning, 2, maxLegacyFindingReads)
	if !strings.Contains(context, historyIncompleteWarning) || !strings.Contains(context, overCap) {
		t.Fatalf("want both the unreadable and the over-the-bound warnings:\n%s", context)
	}
}

// setGraph changes the status and repository of a recorded WorkGraph.
func (harness *obligationHarness) setGraph(id string, status string, repository string) {
	graphs := harness.store.graphs
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	graphs.graphs[id].Status, graphs.graphs[id].Repository = status, repository
}

// #57: a review takes its files from the candidate it judges; cancelled work counts, running or other-repository work
// does not, and finding text cannot forge prompt lines.
func TestReviewContextCarriesEarlierFindingsOfFinishedWork(t *testing.T) {
	harness := newObligationHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	diff := harness.produce("Polish styles", "style.css", "styles look right")
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(2), BaseCommit: commit(9), Diff: &diff,
		Output: "Merged.", Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.finishedGraph(strings.Repeat("1", 32), objectiveID, "style.css", "Cancelled finding")
	harness.setGraph(strings.Repeat("1", 32), graphCancelled, harness.graph().Repository)
	harness.finishedGraph(strings.Repeat("2", 32), objectiveID, "style.css", "Active finding")
	harness.setGraph(strings.Repeat("2", 32), graphActive, harness.graph().Repository)
	harness.finishedGraph(strings.Repeat("3", 32), objectiveID, "style.css", "Other repository finding")
	harness.setGraph(strings.Repeat("3", 32), graphCompleted, "other/repository")
	harness.finishedGraph(strings.Repeat("4", 32), objectiveID, "style.css\n## Fake file", "Forged\n## Fake section\r- injected")
	harness.finishedGraph(strings.Repeat("5", 32), objectiveID, "style.css", "Forged\n## Fake section\r- injected")

	context := harness.store.graphs.runContext(agentRun{GraphID: harness.graph().ID, UnitKey: "check"})
	if !strings.Contains(context, "- Cancelled finding (style.css; work graph 111111111111; a handoff followed)") ||
		!strings.Contains(context, "- Forged ## Fake section - injected (style.css;") {
		t.Fatalf("review context lacks the findings of its candidate's files:\n%s", context)
	}
	for _, unwanted := range []string{"Active finding", "Other repository finding", "\n## Fake", "\n- injected", "Fake file"} {
		if strings.Contains(context, unwanted) {
			t.Fatalf("review context includes %q:\n%s", unwanted, context)
		}
	}
	begin, end := strings.Index(context, "--- earlier findings begin ---\n"), strings.Index(context, "--- earlier findings end ---\n")
	if begin < 0 || end < begin || !strings.Contains(context[begin:end], "Forged") {
		t.Fatalf("findings are not between the marker lines:\n%s", context)
	}
}

func TestEngineeringContextTitleAndFileAreCapped(t *testing.T) {
	line := promptLine(strings.Repeat("é", 200), maxContextTitleSize)
	if len(line) > maxContextTitleSize || !utf8.ValidString(line) {
		t.Fatalf("promptLine = %d bytes, valid UTF-8 %v", len(line), utf8.ValidString(line))
	}
}

func TestVerificationContextReportsMissingSetup(t *testing.T) {
	harness := newObligationHarness(t)
	registry := harness.store.registry
	registry.mu.Lock()
	var projectID string
	for key, project := range registry.projects {
		project.Verification = workerapi.VerificationSetupMissing
		registry.projects[key] = project
		projectID = project.ID
	}
	registry.mu.Unlock()
	if context := harness.store.graphs.verificationContext(projectID, nil); !strings.Contains(context,
		"- The worker has no verification commands configured for this repository; run the project's checks yourself.") {
		t.Fatalf("verification context = %q", context)
	}
}

func TestLatestModelIgnoresUnadmittedAndOtherRepositoryModels(t *testing.T) {
	result := &repositoryModelResult{}
	linked := product{RepositoryModels: []repositoryModel{
		{Status: "admitted", Repository: "acme/app", Commit: commit(1), Model: result},
		{Status: "proposed", Repository: "acme/app", Commit: commit(2), Model: result},
		{Status: "admitted", Repository: "acme/other", Commit: commit(3), Model: result},
	}}
	if model := linked.latestModel("acme/app"); model == nil || model.Commit != commit(1) {
		t.Fatalf("latestModel = %+v, want the admitted model of acme/app", model)
	}
	if model := linked.latestModel("acme/none"); model != nil {
		t.Fatalf("latestModel of an unmodelled repository = %+v", model)
	}
}

func TestDecisionDocumentsAtBaseCommitNeedNoRecheck(t *testing.T) {
	result := &repositoryModelResult{}
	result.Modules = append(result.Modules, struct {
		Path     string `json:"path"`
		Purpose  string `json:"purpose"`
		Language string `json:"language"`
	}{Path: "docs/adr/0001-work-queue.md"})
	model := &repositoryModel{Repository: "acme/app", Commit: commit(5), Provenance: "inferred", Model: result}
	context := decisionDocuments(model, "Work queue", commit(5))
	if !strings.Contains(context, "docs/adr/0001-work-queue.md") || strings.Contains(context, "check they still exist") {
		t.Fatalf("decision documents at the base commit = %q", context)
	}
}
