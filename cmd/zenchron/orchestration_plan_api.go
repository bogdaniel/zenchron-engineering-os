package main

import (
	"cmp"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func (store *workGraphStore) listPlans(w http.ResponseWriter, r *http.Request) {
	item, ok := store.visibleObjective(w, r)
	if !ok {
		return
	}
	store.reconcileAll()
	body, err := store.planListBody(item.ID, accessFor(r))
	if err != nil {
		log.Printf("%v", err)
		http.Error(w, "an archived plan could not be read", http.StatusInternalServerError)
		return
	}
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
		if refs := store.objectives.deliveredRefs(item); len(refs) > 0 {
			specification, err := store.objectives.specification(item, refs)
			if err != nil {
				http.Error(w, "the objective's requirements are unavailable: "+err.Error(), http.StatusConflict)
				return
			}
			plan.RequirementContext = specification + store.objectives.requirementChanges(refs)
			plan.RequirementRefs = refs
		}
		plan.ProductConfigurationRevision = linkedProduct.configurationRevision()
		plan.ProductKnowledgeRevision = productKnowledgeRevision
		plan.OrganizationKnowledgeRevision = organizationKnowledgeRevision
	}
	if definition != nil {
		plan.WorkflowVersion = definition.Version
	}
	outcomes := store.visibleRepositoryOutcomes(access, project.GitRemote)
	plan.RecommendedStrategy, plan.RecommendedStrategyReason = recommendStrategy(len(plan.RequirementRefs), outcomes)
	plannerAgentID, plannerGuidance := "", ""
	switch {
	case input.Plan != nil && input.PlannerAgentID == "":
		profiles := store.agentProfiles()
		var budget *routingBudget
		if item.ProductID != "" && slices.ContainsFunc(input.Plan.Units, routedAutomatically) {
			measured := store.productBudget(linkedProduct)
			budget = &measured
		}
		if problems := store.routePlanUnits(input.Plan, project, item.ProductID, profiles, budget, outcomes); len(problems) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string][]string{"problems": problems})
			return
		}
		snapshots, pinProblems := pinPlanProfiles(input.Plan, profiles)
		problems := append(pinProblems, input.Plan.problems(profiles)...)
		if len(problems) == 0 {
			plan.planProposal = *input.Plan
			problems = plan.currentProposalProblems()
		}
		problems = append(problems, store.agents.policyProblems(item.ProductID, *input.Plan, profiles)...)
		problems = append(problems, store.runs.admissionProblems(access, *input.Plan, project.GitRemote, item.AdmittedRun)...)
		if len(problems) == 0 {
			store.mu.Lock()
			problems = store.admittedAuthorProblemsLocked(*input.Plan, profiles, item.ProductID)
			store.mu.Unlock()
		}
		if len(problems) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string][]string{"problems": problems})
			return
		}
		plan.planProposal, plan.ProfileSnapshots = *input.Plan, snapshots
		plan.Strategy, plan.StrategyReason = plan.strategy()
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
		plan.Strategy, plan.StrategyReason = plan.strategy()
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

// readOnlyCLIProfile reports whether a profile may run a non-code pass: active, executable by a worker, and unable to
// write code. A native endpoint stays read-only too: its tools offer writing only to code.write profiles (#256 K4).
func readOnlyCLIProfile(profile agentProfile) bool {
	return profile.Status == "active" && workerapi.ExecutableProvider(profile.Provider) &&
		!slices.Contains(profile.Tools, "code.write")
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
				planned, found := store.objectives.get(plan.ObjectiveID)
				plan.Problems = store.routePlannedUnitsLocked(plan, planned.ProductID, profiles)
				snapshots, pinProblems := pinPlanProfiles(&plan.planProposal, profiles)
				plan.ProfileSnapshots, plan.Problems = snapshots, append(plan.Problems, pinProblems...)
				plan.Problems = append(plan.Problems, plan.planProposal.problems(profiles)...)
				if len(plan.Problems) == 0 {
					plan.Problems = plan.currentProposalProblems()
				}
				if found {
					plan.Problems = append(plan.Problems, store.agents.policyProblems(planned.ProductID, plan.planProposal, profiles)...)
					// The repository was access-checked when the plan was proposed; only the admitted run's facts remain.
					plan.Problems = append(plan.Problems,
						store.runs.admissionProblems(requestAccess{}, plan.planProposal, plan.Repository, planned.AdmittedRun)...)
					plan.Problems = append(plan.Problems, store.admittedAuthorProblemsLocked(plan.planProposal, profiles, planned.ProductID)...)
				}
				if len(plan.Problems) > 0 {
					plan.Status = planInvalid
				} else {
					plan.Strategy, plan.StrategyReason = plan.strategy()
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
	worker, _ := store.runs.registry.onlineWorker(project.WorkerID)
	reviewerProblems := reviewerWorkspaceProblems(worker, plan.planProposal, profiles)
	proposalProblems := store.approvalProposalProblems(*plan, access)
	authorProblems := store.admittedAuthorProblemsLocked(plan.planProposal, profiles, item.ProductID)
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
	case len(proposalProblems) > 0:
		problem = "the plan does not meet the current proposal checks: " + strings.Join(proposalProblems, "; ")
	case len(reviewerProblems) > 0:
		problem = "the plan's reviewers cannot work on this worker: " + strings.Join(reviewerProblems, "; ")
	case len(store.agents.policyProblems(item.ProductID, plan.planProposal, profiles)) > 0:
		// The current policy version decides: a policy tightened after the proposal fails the plan closed.
		problem = "the plan does not meet the engineering policy: " +
			strings.Join(store.agents.policyProblems(item.ProductID, plan.planProposal, profiles), "; ")
	case len(authorProblems) > 0:
		problem = "the plan's reviewers are not independent of the admitted work: " + strings.Join(authorProblems, "; ")
	default:
		problem = cmp.Or(store.staleSubjectLocked(item.ID, *plan), store.objectives.products.withdrawnPlanKnowledge(*plan))
	}
	if problem != "" {
		store.mu.Unlock()
		http.Error(w, problem, http.StatusConflict)
		return
	}
	var recovered *workGraph
	if plan.RecoversGraphID != "" {
		// #992: a recovery continues one failed or cancelled graph of the same objective, and nothing else.
		if problem := store.recoveryProblemLocked(access, item.ID, project, plan.planProposal, &recovered); problem != "" {
			store.mu.Unlock()
			http.Error(w, problem, http.StatusConflict)
			return
		}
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
		MaxParallel: plan.graphParallel(), Messages: []graphMessage{},
		CreatedBy: access.user, CreatedAt: now, UpdatedAt: now}
	if policy, exists := store.agents.policyFor(item.ProductID); exists {
		graph.ReviewPolicy = &reviewPolicyPin{Version: policy.Version, Digest: policy.Digest,
			Independence: slices.Clone(policy.Obligations.Independence)}
	}
	policy := agentRun{ProjectID: project.ID}
	store.runs.freezeVerificationPolicy(&policy, store.runs.productsOfRepositories())
	graph.VerificationPreference, graph.VerificationPolicyReason, graph.VerificationPolicyRevision =
		policy.VerificationPreference, policy.VerificationPolicyReason, policy.VerificationPolicyRevision
	for _, unit := range plan.Units {
		graph.Units = append(graph.Units, workUnit{planUnit: unit, AgentName: profiles[unit.AgentID].Name,
			State: unitWaiting, RunIDs: []string{}})
	}
	if recovered != nil {
		graph.RecoversGraphID = recovered.ID
		for _, finding := range carriedFindings(recovered, graph) {
			graph.add(finding)
		}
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
