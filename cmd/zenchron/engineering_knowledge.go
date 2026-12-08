package main

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	maxKnowledgeFindings              = 50
	maxKnowledgeDecisions             = 50
	maxKnowledgeRegressionObligations = 100
)

type engineeringKnowledge struct {
	ProductID             string                           `json:"product_id"`
	GeneratedAt           time.Time                        `json:"generated_at"`
	KnowledgeRevision     int                              `json:"knowledge_revision"`
	Complete              bool                             `json:"complete"`
	IncompleteReason      string                           `json:"incomplete_reason,omitempty"`
	Findings              []engineeringKnowledgeFinding    `json:"findings"`
	Decisions             []engineeringKnowledgeDecision   `json:"decisions"`
	RegressionObligations []engineeringKnowledgeObligation `json:"regression_obligations"`
	Limits                engineeringKnowledgeLimits       `json:"limits"`
	Truncated             engineeringKnowledgeTruncation   `json:"truncated"`
}

type engineeringKnowledgeFinding struct {
	GraphID      string    `json:"graph_id"`
	MessageID    string    `json:"message_id"`
	ObjectiveID  string    `json:"objective_id"`
	Repository   string    `json:"repository"`
	Unit         string    `json:"unit"`
	Title        string    `json:"title"`
	File         string    `json:"file"`
	CreatedAt    time.Time `json:"created_at"`
	Addressed    bool      `json:"addressed"`
	SourceCommit string    `json:"source_commit"`
}

type engineeringKnowledgeDecision struct {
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

type engineeringKnowledgeObligation struct {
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

type engineeringKnowledgeLimits struct {
	Findings              int `json:"findings"`
	Decisions             int `json:"decisions"`
	RegressionObligations int `json:"regression_obligations"`
}

type engineeringKnowledgeTruncation struct {
	Findings              bool `json:"findings"`
	Decisions             bool `json:"decisions"`
	RegressionObligations bool `json:"regression_obligations"`
}

func (store *workGraphStore) engineeringKnowledge(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	productID := strings.ToLower(r.PathValue("id"))
	product, exists := store.objectives.products.get(productID)
	if !exists || !product.visible(access) {
		http.NotFound(w, r)
		return
	}

	visibleObjectives := make(map[string]objective)
	for _, item := range store.objectives.ofProduct(productID) {
		if store.objectives.visible(access, item) {
			visibleObjectives[item.ID] = item
		}
	}
	response := engineeringKnowledge{ProductID: productID, GeneratedAt: time.Now().UTC(),
		KnowledgeRevision: product.KnowledgeRevision, Complete: true,
		Findings: []engineeringKnowledgeFinding{}, Decisions: []engineeringKnowledgeDecision{},
		RegressionObligations: []engineeringKnowledgeObligation{},
		Limits: engineeringKnowledgeLimits{Findings: maxKnowledgeFindings, Decisions: maxKnowledgeDecisions,
			RegressionObligations: maxKnowledgeRegressionObligations}}

	store.mu.Lock()
	graphs, graphErr := store.graphsLocked(func(entry archivedGraph) bool {
		_, visible := visibleObjectives[entry.ObjectiveID]
		return visible && access.allows(entry.Repository)
	})
	if graphErr != nil {
		response.Complete = false
		response.IncompleteReason = "some archived work graphs could not be read"
	}
	store.runs.mu.Lock()
	for _, graph := range graphs {
		if _, visible := visibleObjectives[graph.ObjectiveID]; !visible || !access.allows(graph.Repository) {
			continue
		}
		if _, archived := store.archived[graph.ID]; archived {
			response.Complete = false
		}
		for _, unit := range graph.Units {
			for _, runID := range unit.RunIDs {
				if _, archived := store.runs.archived[runID]; archived {
					response.Complete = false
				}
			}
		}
		if !finishedGraph(graph.Status) {
			continue
		}
		resolutions := make(map[string]graphMessage)
		for _, message := range graph.Messages {
			if message.Type == messageDecisionResolution {
				if _, answered := resolutions[message.Resolves]; !answered {
					resolutions[message.Resolves] = message
				}
			}
		}
		for index, message := range graph.Messages {
			switch message.Type {
			case messageFinding:
				response.Findings = append(response.Findings, engineeringKnowledgeFinding{GraphID: graph.ID,
					MessageID: message.ID, ObjectiveID: graph.ObjectiveID, Repository: graph.Repository, Unit: message.From,
					Title: message.Title, File: message.File, CreatedAt: message.CreatedAt,
					Addressed: graph.answered(index, message), SourceCommit: message.Commit})
			case messageDecisionRequest:
				resolution, resolved := resolutions[message.ID]
				if resolved {
					response.Decisions = append(response.Decisions, engineeringKnowledgeDecision{GraphID: graph.ID,
						MessageID: message.ID, ObjectiveID: graph.ObjectiveID, Unit: message.From, Question: message.Body,
						Resolution: resolution.Body, ResolvedBy: resolution.By, ResolvedAt: resolution.CreatedAt,
						GraphStatus: graph.Status})
				}
			}
		}
	}
	store.runs.mu.Unlock()
	store.mu.Unlock()

	slices.SortFunc(response.Findings, func(a, b engineeringKnowledgeFinding) int {
		if order := b.CreatedAt.Compare(a.CreatedAt); order != 0 {
			return order
		}
		if order := strings.Compare(a.GraphID, b.GraphID); order != 0 {
			return order
		}
		return strings.Compare(a.MessageID, b.MessageID)
	})
	slices.SortFunc(response.Decisions, func(a, b engineeringKnowledgeDecision) int {
		if order := b.ResolvedAt.Compare(a.ResolvedAt); order != 0 {
			return order
		}
		if order := strings.Compare(a.GraphID, b.GraphID); order != 0 {
			return order
		}
		return strings.Compare(a.MessageID, b.MessageID)
	})
	response.Truncated.Findings = len(response.Findings) > maxKnowledgeFindings
	response.Truncated.Decisions = len(response.Decisions) > maxKnowledgeDecisions
	response.Findings = response.Findings[:min(len(response.Findings), maxKnowledgeFindings)]
	response.Decisions = response.Decisions[:min(len(response.Decisions), maxKnowledgeDecisions)]

	store.objectives.obligations.mu.Lock()
	for _, item := range store.objectives.obligations.items {
		_, visible := visibleObjectives[item.ObjectiveID]
		if item.ProductID != productID || !visible || !access.allows(item.Repository) {
			continue
		}
		var since time.Time
		if len(item.History) > 0 {
			since = item.History[0].At
		}
		response.RegressionObligations = append(response.RegressionObligations, engineeringKnowledgeObligation{
			ID: item.ID, Repository: item.Repository, Criterion: item.Criterion, Method: item.Method, Status: item.Status,
			ObjectiveID: item.ObjectiveID, ObjectiveRevision: item.ObjectiveRevision, OriginGraph: item.OriginGraph,
			OriginRun: item.OriginRun, OriginCandidate: item.OriginCandidate, OriginEvidence: item.OriginEvidence,
			Files: slices.Clone(item.Files), Since: since})
	}
	store.objectives.obligations.mu.Unlock()
	slices.SortFunc(response.RegressionObligations, func(a, b engineeringKnowledgeObligation) int {
		if a.Status != b.Status {
			if a.Status == obligationActive {
				return -1
			}
			if b.Status == obligationActive {
				return 1
			}
		}
		if order := a.Since.Compare(b.Since); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	response.Truncated.RegressionObligations = len(response.RegressionObligations) > maxKnowledgeRegressionObligations
	response.RegressionObligations = response.RegressionObligations[:min(len(response.RegressionObligations), maxKnowledgeRegressionObligations)]
	if !response.Complete && response.IncompleteReason == "" {
		response.IncompleteReason = "archived work graphs or runs are not fully indexed"
	}
	writeJSON(w, http.StatusOK, response)
}
