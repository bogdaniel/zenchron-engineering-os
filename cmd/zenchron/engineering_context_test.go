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

// finishedGraph records a completed WorkGraph of objectiveID whose review reported findings on file, addressed to "api".
func (harness *obligationHarness) finishedGraph(id, objectiveID, file string, titles ...string) {
	repository := harness.graph().Repository
	graphs := harness.store.graphs
	graphs.mu.Lock()
	defer graphs.mu.Unlock()
	graph := &workGraph{ID: id, ObjectiveID: objectiveID, Status: graphCompleted, Repository: repository,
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
		"- Clamp was lost (style.css; work graph 111111111111; the producer handed off a fix)",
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
		titles = append(titles, fmt.Sprintf("Finding %02d %s", index, strings.Repeat("x", 400)))
	}
	harness.finishedGraph(strings.Repeat("1", 32), objectiveID, "style.css", titles...)
	graphID := harness.graph().ID
	graphs := harness.store.graphs
	graphs.mu.Lock()
	context := graphs.engineeringContext(graphs.graphs[graphID], harness.productID, "Polish", []string{"style.css"})
	graphs.mu.Unlock()
	if !strings.HasSuffix(context, "[engineering context truncated at 4 KiB]\n") ||
		len(context) > maxEngineeringContextSize+len("\n[engineering context truncated at 4 KiB]\n") {
		t.Fatalf("context of %d bytes is not capped:\n%s", len(context), context)
	}
	if strings.Count(context, "\n- ") > maxEarlierFindings || strings.Contains(context, "Finding 00") {
		t.Fatalf("context does not keep only the latest findings:\n%s", context)
	}
}
