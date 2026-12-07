package main

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// localOperator names the person acting on a loopback control plane without sign-in.
const localOperator = "local operator"

func (store *workGraphStore) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/objectives/{id}/plans", store.listPlans)
	mux.HandleFunc("POST /api/v1/objectives/{id}/plans", store.proposePlan)
	mux.HandleFunc("POST /api/v1/objectives/{id}/plans/{revision}/approve", store.approvePlan)
	mux.HandleFunc("GET /api/v1/objectives/{id}/delivery", store.objectiveDelivery)
	mux.HandleFunc("GET /api/v1/work-graphs", store.listGraphs)
	mux.HandleFunc("GET /api/v1/action-required", store.actionRequired)
	mux.HandleFunc("GET /api/v1/work-graphs/{id}", store.showGraph)
	mux.HandleFunc("GET /api/v1/work-graphs/{id}/report", store.reportGraph)
	mux.HandleFunc("GET /api/v1/products/{id}/environment", store.environment)
	mux.HandleFunc("GET /api/v1/products/{id}/engineering-policy", store.engineeringPolicy)
	mux.HandleFunc("PUT /api/v1/products/{id}/engineering-policy", store.saveEngineeringPolicy)
	mux.HandleFunc("POST /api/v1/products/{id}/archive", store.archiveProduct)
	mux.HandleFunc("POST /api/v1/products/{id}/knowledge", store.addProductKnowledge)
	mux.HandleFunc("POST /api/v1/products/{id}/knowledge/{knowledge}/promote", store.promoteProductKnowledge)
	mux.HandleFunc("POST /api/v1/work-graphs/{id}/cancel", store.cancelGraph)
	mux.HandleFunc("POST /api/v1/work-graphs/{id}/units/{key}/retry", store.retryUnit)
	mux.HandleFunc("POST /api/v1/work-graphs/{id}/decisions/{message}", store.resolveDecision)
	mux.HandleFunc("POST /api/v1/work-graphs/{id}/findings", store.addOperatorFinding)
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

func (store *workGraphStore) listPlans(w http.ResponseWriter, r *http.Request) {
	item, ok := store.visibleObjective(w, r)
	if !ok {
		return
	}
	store.reconcileAll()
	access := accessFor(r)
	store.mu.Lock()
	// A plan names files and work of its repository, so it is shown only to callers granted that repository.
	stored, err := store.plansLocked(item.ID)
	if err != nil {
		store.mu.Unlock()
		log.Printf("%v", err)
		http.Error(w, "an archived plan could not be read", http.StatusInternalServerError)
		return
	}
	plans := slices.DeleteFunc(stored, func(plan objectivePlan) bool {
		return !access.allows(plan.Repository)
	})
	for index := range plans {
		plans[index] = publicPlan(plans[index])
	}
	slices.Reverse(plans)
	body := encodeResponse(plans)
	store.mu.Unlock()
	writeEncoded(w, http.StatusOK, body)
}

// proposePlan records a new plan revision for an objective. The body either carries the plan itself or
// names a read-only agent profile that plans it; both go through the same validation, and neither
// starts any work.
func (store *workGraphStore) proposePlan(w http.ResponseWriter, r *http.Request) {
	item, ok := store.visibleObjective(w, r)
	if !ok {
		return
	}
	var input struct {
		ProjectID      string        `json:"project_id"`
		WorkflowID     string        `json:"workflow_id"`
		PlannerAgentID string        `json:"planner_agent_id"`
		Plan           *planProposal `json:"plan"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	access := accessFor(r)
	project, online := store.runs.registry.onlineProject(strings.ToLower(input.ProjectID))
	if !online || !access.allows(project.GitRemote) || !access.mayDispatchTo(project.WorkerID) {
		http.Error(w, "project_id does not identify an online checkout you may dispatch work to", http.StatusConflict)
		return
	}
	var linkedProduct product
	productContext := ""
	productKnowledgeRevision, organizationKnowledgeRevision := 0, 0
	if item.ProductID != "" {
		var exists bool
		linkedProduct, productContext, productKnowledgeRevision, organizationKnowledgeRevision, exists =
			store.productContext(item.ProductID, access, project.GitRemote)
		if !exists {
			http.Error(w, "the objective's linked product is unavailable", http.StatusConflict)
			return
		}
	}
	// An explicit request wins; otherwise the nearest binding on the item or its ancestors, then the product default.
	binding := workflowBinding{WorkflowID: input.WorkflowID, Source: "request"}
	if input.Plan == nil && input.WorkflowID == "" {
		binding = store.objectives.resolveWorkflow(item, linkedProduct.DefaultWorkflowID)
		input.WorkflowID = binding.WorkflowID
	}
	var definition *workflow
	if input.WorkflowID != "" {
		item, exists := store.savedWorkflow(input.WorkflowID)
		if !exists {
			// A broken binding is reported with its owner instead of falling back to another workflow.
			http.Error(w, fmt.Sprintf("the workflow chosen by the %s (%q) is not a saved workflow; fix that binding or choose a workflow explicitly",
				binding.Source, input.WorkflowID), http.StatusBadRequest)
			return
		}
		if !item.engineering() {
			http.Error(w, fmt.Sprintf("the workflow chosen by the %s is a %s workflow; plans need an engineering workflow",
				binding.Source, item.Scope), http.StatusBadRequest)
			return
		}
		definition = &item
	}
	if input.Plan != nil && definition != nil {
		http.Error(w, "manual plans cannot claim a workflow; omit plan to compile it or select planner guidance", http.StatusBadRequest)
		return
	}
	if blocker := store.unresolvedDependency(item); blocker != "" {
		http.Error(w, "this work item waits for "+blocker+"; plan it after that dependency is completed", http.StatusConflict)
		return
	}
	store.mu.Lock()
	full := len(store.plans[item.ID]) >= maxPlanRevisions
	capacity := store.historyFullLocked()
	store.mu.Unlock()
	if full {
		http.Error(w, "this objective reached its limit of plan revisions", http.StatusConflict)
		return
	}
	if capacity != "" {
		http.Error(w, capacity, http.StatusConflict)
		return
	}
	plan := objectivePlan{ObjectiveID: item.ID, ProjectID: project.ID, Repository: project.GitRemote, SourceCommit: project.Head,
		WorkflowID: input.WorkflowID, WorkflowSource: binding.Source, ObjectiveRevision: item.Revision,
		Status: planProposed, CreatedBy: access.user, CreatedAt: time.Now().UTC()}
	if item.ProductID != "" {
		plan.ProductContext = productContext
		if len(item.RequirementRefs) > 0 {
			specification, err := store.objectives.specification(item)
			if err != nil {
				http.Error(w, "the objective's requirements are unavailable: "+err.Error(), http.StatusConflict)
				return
			}
			plan.RequirementContext = specification
		}
		plan.ProductConfigurationRevision = linkedProduct.configurationRevision()
		plan.ProductKnowledgeRevision = productKnowledgeRevision
		plan.OrganizationKnowledgeRevision = organizationKnowledgeRevision
	}
	if definition != nil {
		plan.WorkflowVersion = definition.Version
	}
	plannerAgentID, plannerGuidance := "", ""
	switch {
	case input.Plan != nil && input.PlannerAgentID == "":
		profiles := store.agentProfiles()
		snapshots, pinProblems := pinPlanProfiles(input.Plan, profiles)
		problems := append(pinProblems, input.Plan.problems(profiles)...)
		problems = append(problems, store.agents.policyProblems(item.ProductID, *input.Plan, profiles)...)
		problems = append(problems, store.runs.admissionProblems(access, *input.Plan, project.GitRemote, item.AdmittedRun)...)
		if len(problems) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string][]string{"problems": problems})
			return
		}
		plan.planProposal, plan.ProfileSnapshots = *input.Plan, snapshots
		plan.Hash = planHash(project.ID, input.WorkflowID, plan.WorkflowVersion, plan.WorkflowMode, plan.frozenContext(),
			plan.ProductConfigurationRevision, *input.Plan)
	case input.Plan == nil && input.PlannerAgentID == "" && definition != nil:
		profiles := store.agentProfiles()
		proposal, problems := compileWorkflow(*definition, profiles)
		if len(problems) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string][]string{"problems": problems})
			return
		}
		plan.ProfileSnapshots, problems = pinPlanProfiles(&proposal, profiles)
		problems = append(problems, store.agents.policyProblems(item.ProductID, proposal, profiles)...)
		if problems = append(problems, proposal.problems(profiles)...); len(problems) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string][]string{"problems": problems})
			return
		}
		plan.planProposal = proposal
		plan.WorkflowMode = workflowModeCompiled
		plan.Hash = planHash(project.ID, input.WorkflowID, plan.WorkflowVersion, plan.WorkflowMode, plan.frozenContext(),
			plan.ProductConfigurationRevision, proposal)
	case input.Plan == nil && input.PlannerAgentID != "":
		if definition != nil {
			var err error
			plannerGuidance, err = plannerWorkflowGuidance(*definition)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			plan.WorkflowMode = workflowModeGuidance
			plan.WorkflowGuidance = plannerGuidance
		}
		plannerAgentID = strings.ToLower(input.PlannerAgentID)
	default:
		http.Error(w, "provide either plan or planner_agent_id", http.StatusBadRequest)
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	// An archive must not race with a proposal whose product context was captured earlier.
	if item.ProductID != "" {
		product, exists := store.objectives.products.get(item.ProductID)
		if !exists || !product.active() || !product.visible(access) {
			http.Error(w, "the objective's linked product is archived or unavailable", http.StatusConflict)
			return
		}
	}
	// A plan identical to the one already approved and still executing needs no second approval.
	if approved, executing := store.executingPlanLocked(item.ID); executing && plan.Hash != "" && approved.Hash == plan.Hash {
		writeJSON(w, http.StatusOK, publicPlan(approved))
		return
	}
	var plannerRunID string
	if plannerAgentID != "" {
		run, status, message := store.queuePlanner(item, project, plannerAgentID, access.user)
		if status != 0 {
			http.Error(w, message, status)
			return
		}
		plannerRunID = run.ID
		plan.Status, plan.PlannerRunID = planPlanning, run.ID
	}
	plan.Revision = len(store.plans[item.ID]) + 1
	store.plans[item.ID] = append(store.plans[item.ID], plan)
	if err := store.persistLocked(); err != nil {
		store.plans[item.ID] = store.plans[item.ID][:plan.Revision-1]
		if plannerRunID != "" {
			if _, status, message := store.runs.cancelRun(plannerRunID); status != 0 {
				http.Error(w, "could not persist the plan or cancel its planner run: "+message, http.StatusInternalServerError)
				return
			}
		}
		http.Error(w, "could not persist the plan", http.StatusInternalServerError)
		return
	}
	plan.ProfileSnapshots = nil
	writeJSON(w, http.StatusCreated, publicPlan(plan))
}

// readOnlyCLIProfile reports whether a profile may run a non-code pass: active, a local CLI, and unable to write code.
func readOnlyCLIProfile(profile agentProfile) bool {
	return profile.Status == "active" && workerapi.IsCLIProvider(profile.Provider) && !slices.Contains(profile.Tools, "code.write")
}

// queuePlanner queues the run in which a read-only agent proposes a plan for the objective.
func (store *workGraphStore) queuePlanner(
	item objective, project projectRecord, agentID, user string,
) (agentRun, int, string) {
	profile, exists := store.agentProfiles()[agentID]
	if !exists || !readOnlyCLIProfile(profile) {
		return agentRun{}, http.StatusConflict, "planner_agent_id must name an active, read-only Codex or Claude Code profile"
	}
	prompt := "Plan the engineering work for this objective: " + item.Title + store.agents.policyGuidance(item.ProductID)
	return store.runs.enqueue(agentRun{AgentID: profile.ID, AgentName: profile.Name, ProjectID: project.ID,
		ProjectName: project.Name, Repository: project.GitRemote, BaseBranch: project.Branch, WorkerID: project.WorkerID,
		WorkerName: project.WorkerName, Provider: profile.Provider, Profile: &profile, CreatedBy: user,
		ObjectivePlanner: true, Prompt: prompt})
}

// executingPlanLocked returns the approved plan of an objective whose graph has not finished.
func (store *workGraphStore) executingPlanLocked(objectiveID string) (objectivePlan, bool) {
	for _, plan := range store.plans[objectiveID] {
		if graph := store.graphs[plan.GraphID]; plan.Status == planApproved && graph != nil &&
			graph.Status != graphCompleted && graph.Status != graphCancelled {
			return plan, true
		}
	}
	return objectivePlan{}, false
}

// admitPlansLocked turns finished planning runs into proposals. A planner's output is only a proposal:
// it is validated like an operator's plan and still needs approval.
func (store *workGraphStore) admitPlansLocked() bool {
	changed := false
	for objectiveID, plans := range store.plans {
		for index := range plans {
			plan := &store.plans[objectiveID][index]
			if plan.Status != planPlanning {
				continue
			}
			run, exists := store.runs.get(plan.PlannerRunID)
			if exists && activeRun(run) {
				continue
			}
			changed = true
			result, err := parseUnitResult(run.Result)
			switch {
			case !exists || run.Status != "succeeded":
				plan.Status, plan.Problems = planInvalid, []string{"The planning run did not finish: " +
					strings.TrimSuffix(cmp.Or(run.Error, run.Status, "it no longer exists"), ".") + "."}
			case err != nil || result.Plan == nil:
				plan.Status, plan.Problems = planInvalid, []string{"The planner reported no plan: " + cmp.Or(errorText(err), "the result carried none") + "."}
			default:
				plan.planProposal, plan.Status, plan.SourceCommit = *result.Plan, planProposed, run.BaseCommit
				profiles := store.agentProfiles()
				plan.ProfileSnapshots, plan.Problems = pinPlanProfiles(&plan.planProposal, profiles)
				plan.Problems = append(plan.Problems, plan.planProposal.problems(profiles)...)
				if planned, found := store.objectives.get(plan.ObjectiveID); found {
					plan.Problems = append(plan.Problems, store.agents.policyProblems(planned.ProductID, plan.planProposal, profiles)...)
					// The repository was access-checked when the plan was proposed; only the admitted run's facts remain.
					plan.Problems = append(plan.Problems,
						store.runs.admissionProblems(requestAccess{}, plan.planProposal, plan.Repository, planned.AdmittedRun)...)
				}
				if len(plan.Problems) > 0 {
					plan.Status = planInvalid
				}
				plan.Hash = planHash(plan.ProjectID, plan.WorkflowID, plan.WorkflowVersion, plan.WorkflowMode,
					plan.frozenContext(), plan.ProductConfigurationRevision, plan.planProposal)
			}
		}
	}
	return changed
}

// approvePlan turns the latest valid proposal into a WorkGraph and starts it. A changed plan is never
// applied to a graph that is still executing: that graph has to be cancelled first, so work admitted
// under the accepted plan is not silently rewritten.
// staleSubjectLocked says why a plan no longer matches its item: the item was edited after the proposal, or the
// workflow its binding resolves to changed. Plans without a recorded item revision predate this check and pass.
// The caller holds store.mu; reading objectives under it keeps the graphs-then-objectives lock order.
func (store *workGraphStore) staleSubjectLocked(itemID string, plan objectivePlan) string {
	if plan.ObjectiveRevision == 0 {
		return ""
	}
	current, exists := store.objectives.get(itemID)
	if !exists || current.Revision != plan.ObjectiveRevision {
		return "the item changed after this plan was proposed; propose the plan again so the change is reviewed"
	}
	if plan.WorkflowSource == "request" {
		return ""
	}
	linked, _ := store.objectives.products.get(current.ProductID)
	if binding := store.objectives.resolveWorkflow(current, linked.DefaultWorkflowID); binding.WorkflowID != plan.WorkflowID {
		return "the workflow bound to this item changed after this plan was proposed; propose the plan again"
	}
	return ""
}

func (store *workGraphStore) approvePlan(w http.ResponseWriter, r *http.Request) {
	item, ok := store.visibleObjective(w, r)
	if !ok {
		return
	}
	revision, err := strconv.Atoi(r.PathValue("revision"))
	graphID, idErr := newHexID()
	if err != nil || idErr != nil {
		http.Error(w, "plan revision is invalid", http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	// #632: a delegate approving under the product's grant is recorded as the delegate, with the granting person kept
	// separately, never as that person.
	var grant *deliveryDelegation
	if delegate := strings.TrimSpace(r.URL.Query().Get("as_delegate")); delegate != "" {
		var granted bool
		if grant, granted = store.objectives.products.planApprovalGrant(access, delegate, item.ProductID); !granted {
			http.Error(w, "no active delegation lets "+delegate+" approve this product's plans", http.StatusForbidden)
			return
		}
	}
	// #720: a delivery that GitHub verifiably cannot publish, merge or verify is refused before any work is dispatched.
	if missing := store.runs.registry.github.dispatchPreflight(r.Context()); missing != "" {
		http.Error(w, "this plan cannot be delivered: "+missing, http.StatusConflict)
		return
	}
	profiles := store.agentProfiles()
	store.mu.Lock()
	// Checked under the graph lock with the item read fresh: a dependency reopened after proposal blocks approval, and
	// one reopened after approval holds the graph's undispatched and unleased work (heldGraphsLocked).
	current, _ := store.objectives.get(item.ID)
	blocker := store.unresolvedDependency(current)
	// Serializes with archiveProduct while its unfinished-graph guard and archive commit execute.
	if item.ProductID != "" {
		product, exists := store.objectives.products.get(item.ProductID)
		if !exists || !product.active() || !product.visible(access) {
			store.mu.Unlock()
			http.Error(w, "the objective's linked product is archived or unavailable", http.StatusConflict)
			return
		}
	}
	plans := store.plans[item.ID]
	if revision < 1 || revision > len(plans) {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	plan := &plans[revision-1]
	project, online := store.runs.registry.onlineProject(plan.ProjectID)
	_, executing := store.executingPlanLocked(item.ID)
	problem := ""
	approved := store.findGraphLocked(plan.GraphID)
	switch {
	case plan.Status == planApproved && approved != nil && store.mayRead(access, approved):
		// Approving an approved plan again changes nothing.
		body := encodeResponse(approved)
		store.mu.Unlock()
		writeEncoded(w, http.StatusOK, body)
		return
	case revision != len(plans) || plan.Status != planProposed:
		problem = "only the latest valid proposal can be approved"
	case blocker != "":
		problem = "this work item waits for " + blocker + "; approve its plan after that dependency is completed"
	case executing:
		problem = "this objective already has a plan executing; cancel its work graph before approving a changed plan"
	case store.historyFullLocked() != "":
		problem = store.historyFullLocked()
	case online && !sameRepository(project.GitRemote, plan.Repository):
		problem = "the plan's checkout repository changed; propose the plan again"
	case !online || !access.allows(project.GitRemote) || !access.mayDispatchTo(project.WorkerID):
		problem = "the plan's project is offline or you may not dispatch work to its worker"
	case project.Verification == workerapi.VerificationSetupMissing && plan.planProposal.integrates():
		// #703: an integrated candidate is published only after verification passes (#717); say so before any run.
		problem = "the worker " + project.WorkerName + " has no verify commands for " + project.GitRemote + ", so the " +
			"integrated candidate could never be verified or published; add them under \"verify\" for this repository in " +
			"that worker's worker.json, restart the worker, then approve again"
	case len(plan.planProposal.problems(profiles)) > 0:
		problem = "the plan is no longer valid: " + strings.Join(plan.planProposal.problems(profiles), "; ")
	case len(store.agents.policyProblems(item.ProductID, plan.planProposal, profiles)) > 0:
		// The current policy version decides: a policy tightened after the proposal fails the plan closed.
		problem = "the plan does not meet the engineering policy: " +
			strings.Join(store.agents.policyProblems(item.ProductID, plan.planProposal, profiles), "; ")
	default:
		problem = store.staleSubjectLocked(item.ID, *plan)
	}
	if problem != "" {
		store.mu.Unlock()
		http.Error(w, problem, http.StatusConflict)
		return
	}
	baseCommit := ""
	if plan.Repository != "" {
		var verdict sourceVerdict
		check, _ := store.runs.get(plan.SourceCheckRunID)
		baseCommit, verdict = plan.judgeSource(check, project, time.Now())
		if verdict != sourceVerified {
			store.answerSourceCheckLocked(w, plan, project, access.user, verdict, check)
			return
		}
	}
	now := time.Now().UTC()
	previousPlans := slices.Clone(plans)
	graph := &workGraph{ID: graphID, ObjectiveID: item.ID, ObjectiveTitle: item.Title, PlanRevision: plan.Revision,
		PlanHash: plan.Hash, Revision: 1, Status: graphActive, ProjectID: project.ID, ProjectName: project.Name,
		Repository: project.GitRemote, WorkerID: project.WorkerID, WorkerName: project.WorkerName, BaseBranch: project.Branch,
		BaseCommit: baseCommit, WorkflowID: plan.WorkflowID, WorkflowVersion: plan.WorkflowVersion, WorkflowMode: plan.WorkflowMode,
		MaxParallel: plan.MaxParallel, Messages: []graphMessage{},
		CreatedBy: access.user, CreatedAt: now, UpdatedAt: now}
	for _, unit := range plan.Units {
		graph.Units = append(graph.Units, workUnit{planUnit: unit, AgentName: profiles[unit.AgentID].Name,
			State: unitWaiting, RunIDs: []string{}})
	}
	for index := range plans {
		if plans[index].Status == planApproved {
			plans[index].Status = planSuperseded
		}
	}
	plan.Status, plan.GraphID, plan.ApprovedBy, plan.ApprovedAt = planApproved, graph.ID, cmp.Or(access.user, localOperator), &now
	if grant != nil {
		plan.ApprovedBy, plan.AutoApprovedBy = "delegate:"+grant.Delegate, grant.DelegatedBy
	}
	plan.SourceCheckRunID, plan.SourceCheckError = "", ""
	store.graphs[graph.ID] = graph
	if err := store.persistLocked(); err != nil {
		delete(store.graphs, graph.ID)
		store.plans[item.ID] = previousPlans
		store.mu.Unlock()
		http.Error(w, "could not persist the work graph", http.StatusInternalServerError)
		return
	}
	store.mu.Unlock()
	store.reconcileAll()
	store.writeGraph(w, http.StatusCreated, graph.ID)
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
	access := accessFor(r)
	store.mu.Lock()
	stored, _, err := store.graphLocked(strings.ToLower(r.PathValue("id")))
	if err != nil {
		store.mu.Unlock()
		writeGraphReadError(w, err)
		return
	}
	if stored == nil || !store.mayRead(access, stored) {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	// Units are rewritten in place by later reconciles; messages are immutable and only appended.
	graph := *stored
	graph.Units = slices.Clone(stored.Units)
	var plan *objectivePlan
	approved, found, err := store.planLocked(graph.ObjectiveID, graph.PlanRevision)
	store.mu.Unlock()
	if err != nil {
		writeGraphReadError(w, err)
		return
	}
	if found {
		plan = &approved
	}
	runs := store.runs.unitRuns(graph.ID)
	report := buildDeliveryReport(graph, runs, plan)
	report.Regressions = store.regressionReport(graph, runs)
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
		if store.runs.graphPublicationInProgress(graph.ID) {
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

// unresolvedDependency names the first dependency of item that is not completed, or returns "". Plans are proposed
// and approved only for items whose dependencies are done, so readiness is enforced here, not only displayed.
func (store *workGraphStore) unresolvedDependency(item objective) string {
	for _, id := range item.DependsOn {
		dependency, exists := store.objectives.get(id)
		if !exists {
			return "an unavailable work item"
		}
		if dependency.Status != "completed" {
			return strconv.Quote(dependency.Title)
		}
	}
	return ""
}
