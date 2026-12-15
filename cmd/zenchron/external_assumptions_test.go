package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// assumptionJSON is an external-assumption finding as a reviewer reports it (#1032).
const assumptionJSON = `{"title":"Provider retries are idempotent","detail":"The client relies on the provider deduplicating retries.",` +
	`"file":"api.go","line":3,"severity":"high","classification":"external-assumption",` +
	`"contract_source":"https://provider.example/docs/retries v2","consequence":"A retried charge is billed twice."}`

const defectJSON = `{"title":"Header row is missing","detail":"The CSV starts with data.","file":"api.go","line":12,"severity":"high"}`

func reviewJSON(verdict string, findings ...string) string {
	return `{"review":{"verdict":"` + verdict + `","findings":[` + strings.Join(findings, ",") + `]}}`
}

func TestExternalAssumptionResultContract(t *testing.T) {
	for name, test := range map[string]struct {
		raw      string
		admitted bool
	}{
		"accept with only an assumption":         {reviewJSON("accept", assumptionJSON), true},
		"block with a defect and an assumption":  {reviewJSON("block", defectJSON, assumptionJSON), true},
		"accept with an unclassified finding":    {reviewJSON("accept", defectJSON), false},
		"block with only assumptions":            {reviewJSON("block", assumptionJSON), false},
		"unable with an assumption":              {`{"review":{"verdict":"unable","reason":"no access","findings":[` + assumptionJSON + `]}}`, false},
		"assumption without a contract source":   {reviewJSON("accept", strings.Replace(assumptionJSON, "https://provider.example/docs/retries v2", " ", 1)), false},
		"assumption without a consequence":       {reviewJSON("accept", strings.Replace(assumptionJSON, "A retried charge is billed twice.", "", 1)), false},
		"assumption without a severity":          {reviewJSON("accept", strings.Replace(assumptionJSON, `"severity":"high"`, `"severity":""`, 1)), false},
		"multi-line contract source":             {reviewJSON("accept", strings.Replace(assumptionJSON, "docs/retries v2", `docs\nretries`, 1)), false},
		"contract source over 300 bytes":         {reviewJSON("accept", strings.Replace(assumptionJSON, "v2", strings.Repeat("v", 300), 1)), false},
		"consequence over 500 bytes":             {reviewJSON("accept", strings.Replace(assumptionJSON, "twice.", strings.Repeat("x", 500), 1)), false},
		"contract source on an unclassified one": {reviewJSON("block", strings.Replace(defectJSON, `"severity":"high"`, `"severity":"high","contract_source":"x"`, 1)), false},
		"an evidence claim without a receipt":    {reviewJSON("block", strings.Replace(defectJSON, `"severity":"high"`, `"severity":"high","classification":"confirmed"`, 1)), false},
	} {
		_, err := parseUnitResult(test.raw)
		if (err == nil) != test.admitted {
			t.Errorf("%s: admitted %t, want %t (%v)", name, err == nil, test.admitted, err)
		}
	}
}

// #1032: an external assumption is kept with its subject and contract, sent to nobody, and never reads as addressed,
// while the defect beside it goes to its producer as before.
func TestExternalAssumptionIsRecordedNeverRoutedNeverResolved(t *testing.T) {
	harness, _, review := reviewerRecoveryHarness(t)
	harness.verdict(review, commit(1), reviewJSON("block", defectJSON, assumptionJSON))
	harness.handOff(harness.claimUnit("api"), commit(2), "api")
	harness.restart()
	graph := harness.graph()
	var defect, assumption int = -1, -1
	for index, message := range graph.Messages {
		switch {
		case message.Type == messageFinding && message.Classification == classificationExternalAssumption:
			assumption = index
		case message.Type == messageFinding:
			defect = index
		}
	}
	if assumption < 0 || defect < 0 {
		t.Fatalf("findings = %#v", messagesOf(graph, messageFinding))
	}
	recorded := graph.Messages[assumption]
	if recorded.ContractSource != "https://provider.example/docs/retries v2" || recorded.Consequence != "A retried charge is billed twice." ||
		recorded.Commit != commit(1) || recorded.RunID != review.ID || recorded.From != "review-api" || len(recorded.To) != 0 ||
		recorded.Severity != "high" {
		t.Fatalf("assumption record = %#v", recorded)
	}
	if !graph.answered(defect, graph.Messages[defect]) || graph.answered(assumption, recorded) {
		t.Fatalf("defect answered %t, assumption answered %t", graph.answered(defect, graph.Messages[defect]),
			graph.answered(assumption, recorded))
	}
}

// #1032: an accept that records an assumption completes the review; no remediation pass starts and the delivery report
// does not count the assumption as a defect finding.
func TestAcceptWithExternalAssumptionCompletesWithoutRemediation(t *testing.T) {
	harness, _, review := reviewerRecoveryHarness(t)
	harness.verdict(review, commit(1), reviewJSON("accept", assumptionJSON))
	if unit := harness.unit("review-api"); unit.Verdict != "accept" || unit.State != unitCompleted || unit.Failure != "" {
		t.Fatalf("review unit = %#v", unit)
	}
	if api := harness.unit("api"); len(api.RunIDs) != 1 {
		t.Fatalf("an assumption started a remediation pass: %#v", api)
	}
	graph := harness.graph()
	if assumptions := messagesOf(graph, messageFinding); len(assumptions) != 1 || assumptions[0].Classification == "" {
		t.Fatalf("findings = %#v", assumptions)
	}
	if report, _ := harness.deliveryReport(graph.ID); report.Measurements.Findings != 0 {
		t.Fatalf("delivery report counts %d findings, want 0 defects", report.Measurements.Findings)
	}
}

// #1032, #900: an accepted review that recorded an unrevalidated assumption is not reused for the integrated tree.
func TestReviewWithExternalAssumptionIsNotReused(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		sameReviewJSON("review-api", harness.reviewer.ID, "api"), plainIntegrateJSON("review-api"),
		sameReviewJSON("review-integrate", harness.reviewer.ID, "integrate")))
	diff := "diff --git a/api.go b/api.go\n+++ b/api.go\n+change\n"
	harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{CommitSHA: commit(1), CommitTreeSHA: commit(7),
		BaseCommit: commit(9), Diff: &diff, Output: "Done.", Verification: workerapi.VerificationPassed,
		Result: `{"handoff":{"summary":"api","notes":["note"]}}`})
	harness.verdict(harness.claimUnit("review-api"), commit(1), reviewJSON("accept", assumptionJSON))
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(4), CommitTreeSHA: commit(7),
		BaseCommit: commit(9), Output: "Merged.", Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	if unit := harness.unit("review-integrate"); unit.ReusedReview != "" || unit.Verdict != "" {
		t.Fatalf("a review with an unrevalidated assumption was reused: %#v", unit)
	}
	harness.claimUnit("review-integrate")
}

// #1032: the knowledge view labels an assumption and never shows it as addressed, from a live graph and from the archive
// index of a graph past the record read limit.
func TestEngineeringKnowledgeShowsExternalAssumptionsUnrevalidated(t *testing.T) {
	store, productID, objectiveID, access := engineeringKnowledgeHarness(t)
	for index := range maxKnowledgeArchiveReads {
		graph := archivedKnowledgeGraph(objectiveID, index)
		graph.Messages = graph.Messages[1:]
		store.archived[graph.ID] = graph.archiveEntry()
		store.archive[graph.ID+".json"] = graph
	}
	indexed := archivedKnowledgeGraph(objectiveID, -1)
	indexed.Messages[0].Classification = classificationExternalAssumption
	store.archived[indexed.ID] = indexed.archiveEntry()
	live := archivedKnowledgeGraph(objectiveID, maxKnowledgeArchiveReads)
	live.Messages[0].Classification, live.Messages[0].ContractSource = classificationExternalAssumption, "RFC 9110 §9.2.2"
	store.graphs[live.ID] = live

	status, result, body := getEngineeringKnowledge(t, store, productID, access)
	if status != http.StatusOK || len(result.Findings) != 2 {
		t.Fatalf("engineering knowledge = HTTP %d %s", status, body)
	}
	for _, finding := range result.Findings {
		if finding.Classification != classificationExternalAssumption || finding.Addressed {
			t.Fatalf("assumption shown as %#v", finding)
		}
	}
	if result.Findings[0].GraphID != live.ID || result.Findings[0].ContractSource != "RFC 9110 §9.2.2" {
		t.Fatalf("live assumption lost its contract source: %#v", result.Findings[0])
	}
}

func TestEarlierFindingsLabelExternalAssumptions(t *testing.T) {
	harness := newObligationHarness(t)
	objectiveID := harness.objectiveOf(harness.productID)
	harness.produce("Polish styles", "style.css", "styles look right")
	id := strings.Repeat("1", 32)
	harness.finishedGraph(id, objectiveID, "style.css", "Browser keeps the font cached")
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.graphs[id].Messages[0].Classification = classificationExternalAssumption
	graphs.mu.Unlock()
	context := graphs.runContextText(t, agentRun{GraphID: harness.graph().ID, UnitKey: "api"})
	if !strings.Contains(context, "- Browser keeps the font cached (style.css; work graph 111111111111; external assumption, not revalidated)") {
		t.Fatalf("context does not label the assumption:\n%s", context)
	}
}

// #1032: an unrevalidated assumption is not curated into product knowledge, whose frozen context would carry it unlabelled
// as settled fact; a defect finding of the same review still is.
func TestExternalAssumptionIsNotCuratedAsProductKnowledge(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("a", 32)
	products := harness.store.graphs.objectives.products
	products.items[productID] = product{ID: productID, Name: "Alpha", RepositoryIDs: []string{testProjectID},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := products.persistLocked(); err != nil {
		t.Fatal(err)
	}
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Alpha","product_id":"`+productID+`"}`)
	var created objective
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create objective: HTTP %d, %v", response.Code, err)
	}
	harness.objectiveID = created.ID
	harness.start(harness.reviewedPlan())
	harness.handOff(harness.claimUnit("api"), commit(1), "The API is ready.")
	harness.handOff(harness.claimUnit("ui"), commit(2), "The UI is ready.")
	harness.verdict(harness.claimUnit("review-api"), commit(1), reviewJSON("block", defectJSON, assumptionJSON))
	graph := harness.graph()
	for _, finding := range messagesOf(graph, messageFinding) {
		body := fmt.Sprintf(`{"content":%q,"graph_id":%q,"message_id":%q}`, "Curated "+finding.Title, graph.ID, finding.ID)
		want := http.StatusCreated
		if finding.Classification != "" {
			want = http.StatusConflict
		}
		if response := harness.call(http.MethodPost, "/api/v1/products/"+productID+"/knowledge", body); response.Code != want {
			t.Fatalf("curating %q returned HTTP %d, want %d: %s", finding.Title, response.Code, want, response.Body.String())
		}
	}
}
