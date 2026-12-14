package main

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// localOperator names the person acting on a loopback control plane without sign-in.
const localOperator = "local operator"

func (store *workGraphStore) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/objectives/{id}/plans", store.listPlans)
	mux.HandleFunc("POST /api/v1/objectives/{id}/plans", store.proposePlan)
	mux.HandleFunc("GET /api/v1/products/{id}/backlog", store.listBacklog)
	mux.HandleFunc("POST /api/v1/objectives/{id}/plans/{revision}/approve", store.approvePlan)
	mux.HandleFunc("GET /api/v1/objectives/{id}/delivery", store.objectiveDelivery)
	mux.HandleFunc("GET /api/v1/work-graphs", store.listGraphs)
	mux.HandleFunc("GET /api/v1/projects/{id}/agent-routing", store.agentRouting)
	mux.HandleFunc("GET /api/v1/action-required", store.actionRequired)
	mux.HandleFunc("GET /api/v1/work-graphs/{id}", store.showGraph)
	mux.HandleFunc("GET /api/v1/work-graphs/{id}/report", store.reportGraph)
	mux.HandleFunc("GET /api/v1/work-graphs/{id}/recovery-plan", store.recoveryPlan)
	mux.HandleFunc("GET /api/v1/products/{id}/environment", store.environment)
	mux.HandleFunc("GET /api/v1/products/{id}/engineering-knowledge", store.engineeringKnowledge)
	mux.HandleFunc("GET /api/v1/products/{id}/engineering-policy", store.engineeringPolicy)
	mux.HandleFunc("PUT /api/v1/products/{id}/engineering-policy", store.saveEngineeringPolicy)
	mux.HandleFunc("POST /api/v1/products/{id}/archive", store.archiveProduct)
	mux.HandleFunc("POST /api/v1/products/{id}/knowledge", store.addProductKnowledge)
	mux.HandleFunc("POST /api/v1/products/{id}/knowledge/{knowledge}/withdraw", store.withdrawProductKnowledge)
	mux.HandleFunc("POST /api/v1/products/{id}/knowledge/{knowledge}/promote", store.promoteProductKnowledge)
	mux.HandleFunc("POST /api/v1/work-graphs/{id}/cancel", store.cancelGraph)
	mux.HandleFunc("POST /api/v1/work-graphs/{id}/units/{key}/retry", store.retryUnit)
	mux.HandleFunc("POST /api/v1/work-graphs/{id}/decisions/{message}", store.resolveDecision)
	mux.HandleFunc("POST /api/v1/work-graphs/{id}/findings", store.addOperatorFinding)
	mux.HandleFunc("GET /api/v1/planning-lessons", store.planningLessons)
	mux.HandleFunc("POST /api/v1/planning-lessons/overrides", store.overrideLesson)
}

// visibleObjective returns the objective named in the path, or answers 404 exactly as for one that
// does not exist when the caller may not see it.
func (store *workGraphStore) visibleObjective(w http.ResponseWriter, r *http.Request) (objective, bool) {
	item, exists := store.objectives.get(strings.ToLower(r.PathValue("id")))
	if !exists || !store.objectives.visible(accessFor(r), item) {
		http.NotFound(w, r)
		return objective{}, false
	}
	return item, true
}

func (store *workGraphStore) agentProfiles() map[string]agentProfile {
	store.agents.mu.RLock()
	defer store.agents.mu.RUnlock()
	profiles := make(map[string]agentProfile, len(store.agents.items))
	for id, profile := range store.agents.items {
		if persona, exists := store.agents.personas[profile.PersonaID]; profile.PersonaID != "" && exists {
			persona.Responsibilities = append([]string{}, persona.Responsibilities...)
			profile.PersonaSnapshot = &persona
		}
		profiles[id] = profile
	}
	return profiles
}

func newHexID() (string, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	return hex.EncodeToString(id), nil
}

// encodeResponse encodes a value while the caller holds the store lock. Graphs are changed in place by
// every reconcile, so a response is never encoded from a graph after the lock is released.
func encodeResponse(value any) []byte {
	// Plans and graphs hold only strings, numbers, times, and slices of them, which always encode.
	body, _ := json.Marshal(value)
	return body
}

func publicPlan(plan objectivePlan) objectivePlan {
	plan.ProfileSnapshots, plan.ProductContext, plan.WorkflowGuidance = nil, "", ""
	return plan
}

func writeEncoded(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func (store *workGraphStore) writeGraph(w http.ResponseWriter, status int, graphID string) {
	store.mu.Lock()
	body := encodeResponse(store.findGraphLocked(graphID))
	store.mu.Unlock()
	writeEncoded(w, status, body)
}

func (store *workGraphStore) listGraphs(w http.ResponseWriter, r *http.Request) {
	store.reconcileAll()
	access := accessFor(r)
	store.mu.Lock()
	graphs := make([]*workGraph, 0, len(store.graphs))
	for _, graph := range store.graphs {
		if store.mayRead(access, graph) {
			graphs = append(graphs, graph)
		}
	}
	slices.SortFunc(graphs, func(a, b *workGraph) int { return b.CreatedAt.Compare(a.CreatedAt) })
	body := encodeResponse(graphs)
	store.mu.Unlock()
	writeEncoded(w, http.StatusOK, body)
}

// reportGraph answers the delivery report of one graph from what is already stored. It never
// reconciles or persists, so reading a report cannot change the run it describes.
func (store *workGraphStore) reportGraph(w http.ResponseWriter, r *http.Request) {
	graph, plan, err := store.reportSource(strings.ToLower(r.PathValue("id")), accessFor(r))
	if err != nil {
		writeGraphReadError(w, err)
		return
	}
	if graph == nil {
		http.NotFound(w, r)
		return
	}
	runs := store.runs.unitRuns(graph.ID)
	report := buildDeliveryReport(*graph, runs, plan)
	report.Regressions = store.regressionReport(*graph, runs)
	report.observePullRequest(r.Context(), graph.Repository, store.runs.registry.github)
	writeJSON(w, http.StatusOK, report)
}

func (store *workGraphStore) mayRead(access requestAccess, graph *workGraph) bool {
	item, exists := store.objectives.get(graph.ObjectiveID)
	return exists && store.objectives.visible(access, item) && access.allows(graph.Repository)
}

// change applies one authorized change to a graph, persists it, and reconciles. Only a signed-in user
// who may see the objective and dispatch work to the graph's worker may change a graph; worker
// credentials are confined to the worker routes and can never reach these handlers.
func (store *workGraphStore) change(w http.ResponseWriter, r *http.Request, apply func(graph *workGraph) (int, string)) {
	store.changeAfterCommit(w, r, apply, nil)
}

func (store *workGraphStore) changeAfterCommit(
	w http.ResponseWriter, r *http.Request, apply func(graph *workGraph) (int, string),
	afterCommit func(graphID string) (int, string),
) {
	access := accessFor(r)
	store.mu.Lock()
	graph, archived, err := store.graphLocked(strings.ToLower(r.PathValue("id")))
	if err != nil {
		store.mu.Unlock()
		writeGraphReadError(w, err)
		return
	}
	if graph == nil || !store.mayRead(access, graph) {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if archived {
		store.mu.Unlock()
		http.Error(w, "this work graph is archived: it finished and can no longer change", http.StatusConflict)
		return
	}
	if !access.mayDispatchTo(graph.WorkerID) {
		store.mu.Unlock()
		http.Error(w, "this work graph runs on another user's worker", http.StatusForbidden)
		return
	}
	updated := *graph
	updated.Units, updated.Messages = slices.Clone(graph.Units), slices.Clone(graph.Messages)
	// A refused change must leave the graph untouched, so apply validates before it mutates. HTTP 200 means the graph
	// is already in the requested state (an idempotent replay): nothing is written and the graph is returned as is.
	status, message := apply(&updated)
	if status == http.StatusOK {
		store.mu.Unlock()
		store.writeGraph(w, http.StatusOK, graph.ID)
		return
	}
	if status != 0 {
		store.mu.Unlock()
		http.Error(w, message, status)
		return
	}
	updated.Revision, updated.UpdatedAt = updated.Revision+1, time.Now().UTC()
	store.graphs[updated.ID] = &updated
	if err := store.persistLocked(); err != nil {
		store.graphs[graph.ID] = graph
		store.mu.Unlock()
		http.Error(w, "could not persist work graph", http.StatusInternalServerError)
		return
	}
	// Persist run cancellation before result acceptance can observe the cancelled graph.
	if afterCommit != nil {
		if status, message := afterCommit(updated.ID); status != 0 {
			store.mu.Unlock()
			http.Error(w, message, status)
			return
		}
	}
	store.mu.Unlock()
	store.reconcileAll()
	store.writeGraph(w, http.StatusOK, updated.ID)
}

// cancelGraph stops a graph: nothing further is queued and its active runs are cancelled.
func (store *workGraphStore) cancelGraph(w http.ResponseWriter, r *http.Request) {
	by, ok := store.actor(w, r, "")
	if !ok {
		return
	}
	store.changeAfterCommit(w, r, func(graph *workGraph) (int, string) {
		if graph.Status == graphCompleted || graph.Status == graphCancelled {
			return http.StatusConflict, "the work graph has already finished"
		}
		// #992: a failed graph has already ended, so closing it only records that and frees its objective for a governed
		// recovery. Its published pull request is left untouched, for a person or the recovery to supersede; only a
		// publication still in flight blocks. An unfinished graph keeps the old rule: its pull request would be orphaned.
		if store.runs.graphPublicationAttemptActive(graph.ID) ||
			graph.Status != graphFailed && store.runs.graphPublicationInProgress(graph.ID) {
			return http.StatusConflict, "an authorized publication pass or pull request is in progress or already exists"
		}
		graph.Status = graphCancelled
		graph.add(graphMessage{Type: messageStateUpdate, From: "operator", By: by, Body: "Work graph cancelled by " + by + "."})
		return 0, ""
	}, store.runs.cancelGraphRuns)
}

// retryUnit gives a failed unit a fresh run with fresh attempts.
func (store *workGraphStore) retryUnit(w http.ResponseWriter, r *http.Request) {
	by, ok := store.actor(w, r, "")
	if !ok {
		return
	}
	store.change(w, r, func(graph *workGraph) (int, string) {
		unit := graph.unit(r.PathValue("key"))
		if unit == nil || unit.Failure == "" || graph.Status == graphCancelled {
			return http.StatusConflict, "only a failed unit of an unfinished work graph can be retried"
		}
		if len(unit.RunIDs) >= maxUnitRuns {
			return http.StatusConflict, "the unit has used all of its runs and cannot be retried"
		}
		graph.add(graphMessage{Type: messageStateUpdate, From: "operator", By: by,
			Body: fmt.Sprintf("Unit %q retried by %s after: %s", unit.Key, by, truncateUTF8(unit.Failure, 300))})
		unit.Failure, unit.Restart = "", true
		return 0, ""
	})
}

// resolveDecision records a person's answer to a unit's decision request. The answer is stored as an
// immutable message; the unit resumes on the next reconcile with the answer in its context.
func (store *workGraphStore) resolveDecision(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Resolution string `json:"resolution"`
		AsDelegate string `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	// A decision request exists because only a person can settle it (#731); no delivery delegation covers it.
	if strings.TrimSpace(cmp.Or(input.AsDelegate, r.URL.Query().Get("as_delegate"))) != "" || !localOrAuthorizedClient(r) {
		http.Error(w, "decisions are resolved only by a local or signed-in person, never by a delegate", http.StatusForbidden)
		return
	}
	input.Resolution = strings.TrimSpace(input.Resolution)
	if input.Resolution == "" || len(input.Resolution) > 2000 {
		http.Error(w, "resolution must be between 1 and 2000 bytes", http.StatusBadRequest)
		return
	}
	store.change(w, r, func(graph *workGraph) (int, string) {
		index := slices.IndexFunc(graph.Messages, func(message graphMessage) bool {
			return message.ID == r.PathValue("message") && message.Type == messageDecisionRequest
		})
		if index < 0 {
			return http.StatusNotFound, "decision request not found"
		}
		request := graph.Messages[index]
		by := cmp.Or(accessFor(r).user, localOperator)
		// A retry after a lost reply replays the identical answer: report success without a second resolution.
		if slices.ContainsFunc(graph.Messages, func(message graphMessage) bool {
			return message.Type == messageDecisionResolution && message.Resolves == request.ID && message.By == by &&
				message.Body == input.Resolution
		}) {
			return http.StatusOK, ""
		}
		if open, undecided := graph.openDecision(request.From); !undecided || open.ID != request.ID || graph.Status == graphCancelled {
			return http.StatusConflict, "this decision is already resolved or its work graph was cancelled"
		}
		graph.add(graphMessage{Type: messageDecisionResolution, From: "operator", To: []string{request.From},
			Resolves: request.ID, By: by, Body: input.Resolution})
		return 0, ""
	})
}

// unresolvedDependencyID returns the id of the first dependency that is not completed, or "".
func (store *workGraphStore) unresolvedDependencyID(item objective) string {
	for _, id := range item.DependsOn {
		if dependency, exists := store.objectives.get(id); !exists || dependency.Status != "completed" {
			return id
		}
	}
	return ""
}

// unresolvedDependency names the first dependency of item that is not completed, or returns "". Plans are proposed
// and approved only for items whose dependencies are done, so readiness is enforced here, not only displayed.
func (store *workGraphStore) unresolvedDependency(item objective) string {
	id := store.unresolvedDependencyID(item)
	if id == "" {
		return ""
	}
	if dependency, exists := store.objectives.get(id); exists {
		return strconv.Quote(dependency.Title)
	}
	return "an unavailable work item"
}
