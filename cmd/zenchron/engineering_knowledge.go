package main

import (
	"cmp"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	maxKnowledgeFindings              = 50
	maxKnowledgeDecisions             = 50
	maxKnowledgeRegressionObligations = 100
	// maxKnowledgeArchiveReads bounds how many archived graph records one request reads: decisions are not in the
	// archive index, so only the newest archived graphs contribute them.
	// ponytail: older archived graphs give findings from the index only and their decisions are reported as not read;
	// index resolved decisions with the graph (as findings are, #744) if older decisions must stay visible.
	maxKnowledgeArchiveReads = 50
)

type engineeringKnowledge struct {
	ProductID             string                           `json:"product_id"`
	GeneratedAt           time.Time                        `json:"generated_at"`
	KnowledgeRevision     int                              `json:"knowledge_revision"`
	Complete              bool                             `json:"complete"`
	IncompleteReason      string                           `json:"incomplete_reason,omitempty"`
	History               engineeringKnowledgeHistory      `json:"history"`
	Findings              []engineeringKnowledgeFinding    `json:"findings"`
	Decisions             []engineeringKnowledgeDecision   `json:"decisions"`
	RegressionObligations []engineeringKnowledgeObligation `json:"regression_obligations"`
	Limits                engineeringKnowledgeLimits       `json:"limits"`
	Truncated             engineeringKnowledgeTruncation   `json:"truncated"`
}

// engineeringKnowledgeHistory counts the visible archived graphs by how they contributed. Only missing, unreadable
// and unread graphs make the projection incomplete; run archival never does.
type engineeringKnowledgeHistory struct {
	ArchivedRead int `json:"archived_read"`
	Missing      int `json:"missing"`
	Unreadable   int `json:"unreadable"`
	// NotRead are archived graphs beyond the read limit: their indexed findings are included, their decisions are not.
	NotRead int `json:"not_read"`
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
	// Classification and ContractSource label an external assumption (#1032); an archived one keeps only its label.
	Classification string `json:"classification,omitempty"`
	ContractSource string `json:"contract_source,omitempty"`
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
	ID                string   `json:"id"`
	Repository        string   `json:"repository"`
	Criterion         string   `json:"criterion"`
	Method            string   `json:"method"`
	Status            string   `json:"status"`
	ObjectiveID       string   `json:"objective_id"`
	ObjectiveRevision int      `json:"objective_revision"`
	OriginGraph       string   `json:"origin_graph"`
	OriginRun         string   `json:"origin_run"`
	OriginCandidate   string   `json:"origin_candidate"`
	OriginEvidence    string   `json:"origin_evidence"`
	Files             []string `json:"files"`
	// Since is when the obligation was first recorded, omitted when it has no history.
	Since *time.Time `json:"since,omitempty"`
}

type engineeringKnowledgeLimits struct {
	Findings              int `json:"findings"`
	Decisions             int `json:"decisions"`
	RegressionObligations int `json:"regression_obligations"`
	ArchivedGraphReads    int `json:"archived_graph_reads"`
}

type engineeringKnowledgeTruncation struct {
	Findings              bool `json:"findings"`
	Decisions             bool `json:"decisions"`
	RegressionObligations bool `json:"regression_obligations"`
}

// knowledgeArchiveEntry is an archived graph snapshotted under store.mu; record is set only for an in-memory archive.
type knowledgeArchiveEntry struct {
	id     string
	entry  archivedGraph
	record *workGraph
}

func (store *workGraphStore) engineeringKnowledge(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	productID := strings.ToLower(r.PathValue("id"))
	product, exists := store.objectives.products.get(productID)
	if !exists || !product.visible(access) {
		http.NotFound(w, r)
		return
	}
	visibleObjectives := make(map[string]bool)
	for _, item := range store.objectives.ofProduct(productID) {
		visibleObjectives[item.ID] = store.objectives.visible(access, item)
	}
	visible := func(objectiveID, repository string) bool {
		return visibleObjectives[objectiveID] && access.allows(repository)
	}
	response := engineeringKnowledge{ProductID: productID, GeneratedAt: time.Now().UTC(),
		KnowledgeRevision: product.KnowledgeRevision,
		Findings:          []engineeringKnowledgeFinding{}, Decisions: []engineeringKnowledgeDecision{},
		RegressionObligations: []engineeringKnowledgeObligation{},
		Limits: engineeringKnowledgeLimits{Findings: maxKnowledgeFindings, Decisions: maxKnowledgeDecisions,
			RegressionObligations: maxKnowledgeRegressionObligations, ArchivedGraphReads: maxKnowledgeArchiveReads}}

	store.mu.Lock()
	// ponytail: scans every live graph's messages under store.mu; live graphs are bounded by admission room. Index
	// live graphs by product if that scan shows up in lock contention.
	for _, graph := range store.graphs {
		if visible(graph.ObjectiveID, graph.Repository) && finishedGraph(graph.Status) {
			response.addGraph(graph)
		}
	}
	archived, archiveDir := store.knowledgeArchiveLocked(visible), store.archiveDir
	store.mu.Unlock()

	response.addArchive(archived, archiveDir)
	response.boundGraphKnowledge()
	response.addObligations(store.objectives.obligations, productID, visible)
	response.Complete, response.IncompleteReason = response.History.completeness()
	writeJSON(w, http.StatusOK, response)
}

// knowledgeArchiveLocked snapshots the visible finished archived graphs, newest first, so their records are read
// after store.mu is released. The caller holds store.mu.
func (store *workGraphStore) knowledgeArchiveLocked(visible func(objectiveID, repository string) bool) []knowledgeArchiveEntry {
	var entries []knowledgeArchiveEntry
	for id, entry := range store.archived {
		if _, live := store.graphs[id]; live || !finishedGraph(entry.Status) || !visible(entry.ObjectiveID, entry.Repository) {
			continue
		}
		item := knowledgeArchiveEntry{id: id, entry: entry}
		if store.archiveDir == "" {
			item.record, _ = store.archive[id+".json"].(*workGraph)
		}
		entries = append(entries, item)
	}
	slices.SortFunc(entries, func(a, b knowledgeArchiveEntry) int {
		return cmp.Or(b.entry.CreatedAt.Compare(a.entry.CreatedAt), strings.Compare(a.id, b.id))
	})
	return entries
}

// addArchive reads the newest archived records, at most maxKnowledgeArchiveReads, holding no store lock: archived
// records no longer change. Older graphs contribute the findings their index entry keeps.
func (response *engineeringKnowledge) addArchive(entries []knowledgeArchiveEntry, archiveDir string) {
	for index, item := range entries {
		if index >= maxKnowledgeArchiveReads {
			response.History.NotRead++
			response.addIndexedFindings(item)
			continue
		}
		graph, exists, err := item.record, item.record != nil, error(nil)
		if archiveDir != "" {
			graph, exists, err = readArchivedGraphRecord(archiveDir, item.id)
		}
		if err != nil {
			log.Printf("engineering knowledge: read archived work graph %s: %v", item.id, err)
			response.History.Unreadable++
			continue
		}
		if !exists {
			response.History.Missing++
			continue
		}
		response.History.ArchivedRead++
		response.addGraph(graph)
	}
}

func (response *engineeringKnowledge) addIndexedFindings(item knowledgeArchiveEntry) {
	for _, finding := range item.entry.Findings {
		response.Findings = append(response.Findings, engineeringKnowledgeFinding{GraphID: item.id,
			ObjectiveID: item.entry.ObjectiveID, Repository: item.entry.Repository, Title: finding.Title,
			File: finding.File, CreatedAt: finding.CreatedAt, Addressed: finding.Addressed, Classification: finding.Classification})
	}
}

// addGraph adds a finished graph's findings and its resolved decisions; unresolved decisions are left out.
func (response *engineeringKnowledge) addGraph(graph *workGraph) {
	resolutions := make(map[string]graphMessage)
	for _, message := range graph.Messages {
		if _, answered := resolutions[message.Resolves]; message.Type == messageDecisionResolution && !answered {
			resolutions[message.Resolves] = message
		}
	}
	for index, message := range graph.Messages {
		if message.Type == messageFinding {
			response.Findings = append(response.Findings, engineeringKnowledgeFinding{GraphID: graph.ID,
				MessageID: message.ID, ObjectiveID: graph.ObjectiveID, Repository: graph.Repository, Unit: message.From,
				Title: message.Title, File: message.File, CreatedAt: message.CreatedAt,
				Addressed: graph.answered(index, message), SourceCommit: message.Commit,
				Classification: message.Classification, ContractSource: message.ContractSource})
			continue
		}
		resolution, resolved := resolutions[message.ID]
		if message.Type != messageDecisionRequest || !resolved {
			continue
		}
		response.Decisions = append(response.Decisions, engineeringKnowledgeDecision{GraphID: graph.ID,
			MessageID: message.ID, ObjectiveID: graph.ObjectiveID, Unit: message.From, Question: message.Body,
			Resolution: resolution.Body, ResolvedBy: resolution.By, ResolvedAt: resolution.CreatedAt,
			GraphStatus: graph.Status})
	}
}

// boundGraphKnowledge orders findings and decisions newest first and caps them at their limits.
func (response *engineeringKnowledge) boundGraphKnowledge() {
	slices.SortFunc(response.Findings, func(a, b engineeringKnowledgeFinding) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.GraphID, b.GraphID),
			strings.Compare(a.MessageID, b.MessageID))
	})
	slices.SortFunc(response.Decisions, func(a, b engineeringKnowledgeDecision) int {
		return cmp.Or(b.ResolvedAt.Compare(a.ResolvedAt), strings.Compare(a.GraphID, b.GraphID),
			strings.Compare(a.MessageID, b.MessageID))
	})
	response.Truncated.Findings = len(response.Findings) > maxKnowledgeFindings
	response.Truncated.Decisions = len(response.Decisions) > maxKnowledgeDecisions
	response.Findings = response.Findings[:min(len(response.Findings), maxKnowledgeFindings)]
	response.Decisions = response.Decisions[:min(len(response.Decisions), maxKnowledgeDecisions)]
}

// addObligations adds the product's visible regression obligations, active first, then oldest first.
func (response *engineeringKnowledge) addObligations(obligations *regressionStore, productID string,
	visible func(objectiveID, repository string) bool) {
	obligations.mu.Lock()
	for _, item := range obligations.items {
		if item.ProductID != productID || !visible(item.ObjectiveID, item.Repository) {
			continue
		}
		var since *time.Time
		if len(item.History) > 0 {
			since = &item.History[0].At
		}
		response.RegressionObligations = append(response.RegressionObligations, engineeringKnowledgeObligation{
			ID: item.ID, Repository: item.Repository, Criterion: item.Criterion, Method: item.Method, Status: item.Status,
			ObjectiveID: item.ObjectiveID, ObjectiveRevision: item.ObjectiveRevision, OriginGraph: item.OriginGraph,
			OriginRun: item.OriginRun, OriginCandidate: item.OriginCandidate, OriginEvidence: item.OriginEvidence,
			Files: slices.Clone(item.Files), Since: since})
	}
	obligations.mu.Unlock()
	slices.SortFunc(response.RegressionObligations, func(a, b engineeringKnowledgeObligation) int {
		activeFirst := cmp.Compare(boolRank(b.Status == obligationActive), boolRank(a.Status == obligationActive))
		return cmp.Or(activeFirst, knowledgeSince(a.Since).Compare(knowledgeSince(b.Since)), strings.Compare(a.ID, b.ID))
	})
	items := response.RegressionObligations
	response.Truncated.RegressionObligations = len(items) > maxKnowledgeRegressionObligations
	response.RegressionObligations = items[:min(len(items), maxKnowledgeRegressionObligations)]
}

func knowledgeSince(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return *value
}

func boolRank(value bool) int {
	if value {
		return 1
	}
	return 0
}

// completeness names each reason archived history is incomplete; a fully read archive is complete.
func (history engineeringKnowledgeHistory) completeness() (bool, string) {
	var reasons []string
	if history.Missing > 0 {
		reasons = append(reasons, fmt.Sprintf("%d archived work graphs have no record", history.Missing))
	}
	if history.Unreadable > 0 {
		reasons = append(reasons, fmt.Sprintf("%d archived work graphs could not be read", history.Unreadable))
	}
	if history.NotRead > 0 {
		reasons = append(reasons, fmt.Sprintf("%d older archived work graphs beyond the %d newest were not read; "+
			"their indexed findings are shown and their decisions are omitted", history.NotRead, maxKnowledgeArchiveReads))
	}
	return len(reasons) == 0, strings.Join(reasons, "; ")
}
