package main

import (
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Bounds of the engineering knowledge projection (#279).
const (
	maxKnowledgeFindings    = 50
	maxKnowledgeDecisions   = 50
	maxKnowledgeObligations = 100
)

// engineeringKnowledgeIncomplete is the reason given when archived work of the product could not be read.
const engineeringKnowledgeIncomplete = "some archived work graphs of this product could not be read"

// engineeringKnowledge is the read projection of what a product learned from its work (#279): review findings of
// finished work graphs, resolved decisions and regression obligations. It stores nothing of its own.
type engineeringKnowledge struct {
	ProductID             string                `json:"product_id"`
	GeneratedAt           time.Time             `json:"generated_at"`
	KnowledgeRevision     int                   `json:"knowledge_revision"`
	Complete              bool                  `json:"complete"`
	IncompleteReason      string                `json:"incomplete_reason,omitempty"`
	Findings              []knowledgeFinding    `json:"findings"`
	Decisions             []knowledgeDecision   `json:"decisions"`
	RegressionObligations []knowledgeObligation `json:"regression_obligations"`
	Limits                knowledgeCounts[int]  `json:"limits"`
	Truncated             knowledgeCounts[bool] `json:"truncated"`
}

type knowledgeCounts[T int | bool] struct {
	Findings              T `json:"findings"`
	Decisions             T `json:"decisions"`
	RegressionObligations T `json:"regression_obligations"`
}

type knowledgeFinding struct {
	GraphID      string    `json:"graph_id"`
	MessageID    string    `json:"message_id"`
	ObjectiveID  string    `json:"objective_id"`
	Repository   string    `json:"repository"`
	Unit         string    `json:"unit"`
	Title        string    `json:"title"`
	File         string    `json:"file,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	Addressed    bool      `json:"addressed"`
	SourceCommit string    `json:"source_commit,omitempty"`
}

type knowledgeDecision struct {
	GraphID     string    `json:"graph_id"`
	MessageID   string    `json:"message_id"`
	ObjectiveID string    `json:"objective_id"`
	Unit        string    `json:"unit"`
	Question    string    `json:"question"`
	Resolution  string    `json:"resolution"`
	ResolvedBy  string    `json:"resolved_by"`
	ResolvedAt  time.Time `json:"resolved_at"`
	GraphStatus string    `json:"graph_status"`
}

type knowledgeObligation struct {
	ID                string    `json:"id"`
	Repository        string    `json:"repository"`
	Criterion         string    `json:"criterion"`
	Method            string    `json:"method"`
	Status            string    `json:"status"`
	ObjectiveID       string    `json:"objective_id"`
	ObjectiveRevision int       `json:"objective_revision"`
	OriginGraph       string    `json:"origin_graph"`
	OriginRun         string    `json:"origin_run"`
	OriginCandidate   string    `json:"origin_candidate"`
	OriginEvidence    string    `json:"origin_evidence"`
	Files             []string  `json:"files"`
	Since             time.Time `json:"since"`
}

// engineeringKnowledge answers GET /api/v1/products/{id}/engineering-knowledge. Live and archived work graphs of the
// product's visible objectives are read; an archived one that cannot be read makes the answer incomplete, never empty.
func (store *workGraphStore) engineeringKnowledge(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	item, exists := store.objectives.products.get(strings.ToLower(r.PathValue("id")))
	if !exists || !item.visible(access) {
		http.NotFound(w, r)
		return
	}
	knowledge := engineeringKnowledge{ProductID: item.ID, GeneratedAt: time.Now().UTC(), KnowledgeRevision: item.KnowledgeRevision,
		Complete: true, Findings: []knowledgeFinding{}, Decisions: []knowledgeDecision{}, RegressionObligations: []knowledgeObligation{},
		Limits: knowledgeCounts[int]{maxKnowledgeFindings, maxKnowledgeDecisions, maxKnowledgeObligations}}
	ofProduct := map[string]bool{}
	for _, objective := range store.objectives.ofProduct(item.ID) {
		ofProduct[objective.ID] = store.objectives.visible(access, objective)
	}
	store.mu.Lock()
	// ponytail: reads every archived record of the product on each GET, as the environment does; serve findings from
	// the archive index and index decisions too if retention grows.
	graphs, err := store.graphsLocked(func(entry archivedGraph) bool { return ofProduct[entry.ObjectiveID] })
	if err != nil {
		log.Printf("engineering knowledge incomplete: %v", err)
		knowledge.Complete, knowledge.IncompleteReason = false, engineeringKnowledgeIncomplete
	}
	for _, graph := range graphs {
		if store.mayRead(access, graph) {
			knowledge.addGraph(graph)
		}
	}
	store.mu.Unlock()
	knowledge.RegressionObligations = store.knowledgeObligations(access, item.ID)
	slices.SortStableFunc(knowledge.Findings, func(a, b knowledgeFinding) int { return b.CreatedAt.Compare(a.CreatedAt) })
	slices.SortStableFunc(knowledge.Decisions, func(a, b knowledgeDecision) int { return b.ResolvedAt.Compare(a.ResolvedAt) })
	knowledge.Truncated = knowledgeCounts[bool]{len(knowledge.Findings) > maxKnowledgeFindings,
		len(knowledge.Decisions) > maxKnowledgeDecisions, len(knowledge.RegressionObligations) > maxKnowledgeObligations}
	knowledge.Findings = knowledge.Findings[:min(len(knowledge.Findings), maxKnowledgeFindings)]
	knowledge.Decisions = knowledge.Decisions[:min(len(knowledge.Decisions), maxKnowledgeDecisions)]
	knowledge.RegressionObligations = knowledge.RegressionObligations[:min(len(knowledge.RegressionObligations), maxKnowledgeObligations)]
	writeJSON(w, http.StatusOK, knowledge)
}

// addGraph adds the findings of a finished graph and the resolved decisions of any graph.
func (knowledge *engineeringKnowledge) addGraph(graph *workGraph) {
	for index, message := range graph.Messages {
		switch {
		case message.Type == messageFinding && finishedGraph(graph.Status):
			knowledge.Findings = append(knowledge.Findings, knowledgeFinding{GraphID: graph.ID, MessageID: message.ID,
				ObjectiveID: graph.ObjectiveID, Repository: graph.Repository, Unit: message.From, Title: message.Title,
				File: message.File, CreatedAt: message.CreatedAt, Addressed: graph.answered(index, message),
				SourceCommit: graph.BaseCommit})
		case message.Type == messageDecisionResolution:
			request := slices.IndexFunc(graph.Messages, func(candidate graphMessage) bool {
				return candidate.ID == message.Resolves && candidate.Type == messageDecisionRequest
			})
			if request < 0 {
				continue
			}
			knowledge.Decisions = append(knowledge.Decisions, knowledgeDecision{GraphID: graph.ID, MessageID: message.Resolves,
				ObjectiveID: graph.ObjectiveID, Unit: graph.Messages[request].From, Question: graph.Messages[request].Body,
				Resolution: message.Body, ResolvedBy: message.By, ResolvedAt: message.CreatedAt, GraphStatus: graph.Status})
		}
	}
}

// knowledgeObligations lists the product's obligations on repositories the caller may access: active first, then
// retired, newest first within each.
func (store *workGraphStore) knowledgeObligations(access requestAccess, productID string) []knowledgeObligation {
	obligations := []knowledgeObligation{}
	if store.objectives.obligations == nil {
		return obligations
	}
	store.objectives.obligations.mu.Lock()
	for _, item := range store.objectives.obligations.items {
		if item.ProductID != productID || !access.allows(item.Repository) {
			continue
		}
		obligations = append(obligations, knowledgeObligation{ID: item.ID, Repository: item.Repository, Criterion: item.Criterion,
			Method: item.Method, Status: item.Status, ObjectiveID: item.ObjectiveID, ObjectiveRevision: item.ObjectiveRevision,
			OriginGraph: item.OriginGraph, OriginRun: item.OriginRun, OriginCandidate: item.OriginCandidate,
			OriginEvidence: item.OriginEvidence, Files: slices.Clone(item.Files), Since: item.History[0].At})
	}
	store.objectives.obligations.mu.Unlock()
	slices.SortFunc(obligations, func(a, b knowledgeObligation) int {
		if a.Status != b.Status {
			return map[bool]int{true: -1, false: 1}[a.Status == obligationActive]
		}
		if order := b.Since.Compare(a.Since); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return obligations
}
