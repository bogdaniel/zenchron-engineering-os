package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Cost states of a routing candidate: every evaluated run reported a cost, some did, or none did. Subscription CLI
// usage usually reports none, and an unknown cost is never turned into a number.
const (
	costKnown   = "known"
	costPartial = "partial"
	costUnknown = "unknown"
)

// routingCandidate is one agent profile judged for a role on a project: first whether it may do the work at all,
// then, only if so, what the recorded outcomes of its exact provider version, model, role and repository say.
type routingCandidate struct {
	AgentID         string   `json:"agent_id"`
	Name            string   `json:"name"`
	Provider        string   `json:"provider"`
	ProviderVersion string   `json:"provider_version,omitempty"`
	Model           string   `json:"model"`
	Eligible        bool     `json:"eligible"`
	Exclusions      []string `json:"exclusions,omitempty"`
	// Rank orders eligible candidates with at least limited evidence, from 1; zero means not ranked.
	Rank     int    `json:"rank,omitempty"`
	Evidence string `json:"evidence"`
	Runs     int    `json:"runs"`
	// FirstAttemptSuccessRate is measured over Runs; absent without evidence.
	FirstAttemptSuccessRate *float64 `json:"first_attempt_success_rate,omitempty"`
	CostState               string   `json:"cost_state"`
	// MeanKnownCostUSD averages only runs that reported a cost.
	MeanKnownCostUSD    *float64 `json:"mean_known_cost_usd,omitempty"`
	MedianActiveSeconds *float64 `json:"median_active_seconds,omitempty"`
	Reason              string   `json:"reason"`
}

// agentRouting is the response of GET /api/v1/projects/{id}/agent-routing. It recommends; it assigns nothing, so a
// plan's assignment and its approval stay where they are.
type agentRouting struct {
	ProjectID string `json:"project_id"`
	// Budget is present when the request names a product: what this month has used of its budgets.
	Budget       *routingBudget     `json:"budget,omitempty"`
	Repository   string             `json:"repository"`
	Role         string             `json:"role"`
	Capabilities []string           `json:"capabilities"`
	Candidates   []routingCandidate `json:"candidates"`
}

// routingBudget is a product's spending this UTC month against its budgets. Spending counts only runs that reported a
// cost; UnknownCostRuns says how many did not report all of it (none, or a partial cost, #1000), so RemainingUSD is an
// upper bound whenever it is non-zero.
type routingBudget struct {
	ProductID        string   `json:"product_id"`
	MonthlyBudgetUSD *float64 `json:"monthly_budget_usd,omitempty"`
	SpentKnownUSD    float64  `json:"spent_known_usd"`
	UnknownCostRuns  int      `json:"unknown_cost_runs"`
	RemainingUSD     *float64 `json:"remaining_usd,omitempty"`
	RunsThisMonth    int      `json:"runs_this_month"`
	MaxRunsPerMonth  int      `json:"max_runs_per_month,omitempty"`
}

// applyBudget excludes every candidate once the delegated monthly run cap is used, and a candidate whose known mean
// cost per run exceeds the remaining monthly budget. An unknown cost cannot be checked and says so.
func applyBudget(candidates []routingCandidate, budget routingBudget) {
	for index := range candidates {
		candidate := &candidates[index]
		if !candidate.Eligible {
			continue
		}
		switch {
		case budget.MaxRunsPerMonth > 0 && budget.RunsThisMonth >= budget.MaxRunsPerMonth:
			candidate.Exclusions = append(candidate.Exclusions, fmt.Sprintf("the product's delegated budget of %d runs "+
				"this month is used", budget.MaxRunsPerMonth))
		case budget.RemainingUSD != nil && candidate.MeanKnownCostUSD != nil && *candidate.MeanKnownCostUSD > *budget.RemainingUSD:
			candidate.Exclusions = append(candidate.Exclusions, fmt.Sprintf("its mean known cost of $%.2f per run exceeds "+
				"the product's remaining monthly budget of $%.2f", *candidate.MeanKnownCostUSD, *budget.RemainingUSD))
		case budget.RemainingUSD != nil && candidate.CostState != costKnown:
			candidate.Reason += "; cost not fully known, so the monthly budget could not be fully checked"
			continue
		default:
			continue
		}
		candidate.Eligible, candidate.Rank = false, 0
		candidate.Reason = "not eligible: " + strings.Join(candidate.Exclusions, "; ")
	}
	slices.SortFunc(candidates, compareCandidates)
	rank := 0
	for index := range candidates {
		candidates[index].Rank = 0
		if candidates[index].Eligible && candidates[index].Evidence != evidenceInsufficient {
			rank++
			candidates[index].Rank = rank
		}
	}
}

// productBudget measures a product's spending this UTC month from one walk of its WorkGraphs' runs, live and archived.
func (store *workGraphStore) productBudget(linked product) routingBudget {
	return productBudgetOf(linked, store.productRunsThisMonth(linked.ID))
}

func productBudgetOf(linked product, runs []archivedRun) routingBudget {
	budget := routingBudget{ProductID: linked.ID, RunsThisMonth: len(runs)}
	if linked.Delegation != nil {
		budget.MaxRunsPerMonth = linked.Delegation.MaxRunsPerMonth
	}
	for _, run := range runs {
		if run.Usage == nil || run.Usage.CostUSD == nil {
			budget.UnknownCostRuns++
			continue
		}
		budget.SpentKnownUSD += *run.Usage.CostUSD
		// A partial run's cost is a lower bound (#1000): its known spend counts, and so does its unreported rest.
		if run.Usage.Partial {
			budget.UnknownCostRuns++
		}
	}
	if linked.MonthlyBudgetCents > 0 {
		monthly := float64(linked.MonthlyBudgetCents) / 100
		remaining := max(0, monthly-budget.SpentKnownUSD)
		budget.MonthlyBudgetUSD, budget.RemainingUSD = &monthly, &remaining
	}
	return budget
}

// routeAgents judges every profile for role on a worker and ranks the eligible ones by evidence: first-attempt
// success, then known cost per run, then median active time. Pure, so the API and tests share it.
func routeAgents(profiles map[string]agentProfile, worker workerRecord, repository, role string, capabilities []string,
	independentOf string, evaluation agentEvaluation) []routingCandidate {
	candidates := []routingCandidate{}
	for _, profile := range profiles {
		candidates = append(candidates, judgeCandidate(profile, profiles, worker, repository, role, capabilities,
			independentOf, evaluation))
	}
	slices.SortFunc(candidates, compareCandidates)
	rank := 0
	for index := range candidates {
		if candidates[index].Eligible && candidates[index].Evidence != evidenceInsufficient {
			rank++
			candidates[index].Rank = rank
		}
	}
	return candidates
}

func judgeCandidate(profile agentProfile, profiles map[string]agentProfile, worker workerRecord, repository, role string,
	capabilities []string, independentOf string, evaluation agentEvaluation) routingCandidate {
	candidate := routingCandidate{AgentID: profile.ID, Name: profile.Name, Provider: profile.Provider,
		Model: cmp.Or(profile.Model, "provider default"), Evidence: evidenceInsufficient, CostState: costUnknown}
	unit := planUnit{AgentID: profile.ID, PersonaID: profile.PersonaID, Capabilities: capabilities}
	if problem := assignmentProblem(unit, profiles, role == roleProducer); problem != "" {
		candidate.Exclusions = append(candidate.Exclusions, strings.TrimPrefix(problem, "is assigned to "))
	}
	if profile.ID == independentOf {
		candidate.Exclusions = append(candidate.Exclusions, "is the agent whose work is reviewed; a reviewer must be independent")
	}
	index := slices.IndexFunc(worker.Providers, func(status workerapi.ProviderStatus) bool { return status.ID == profile.Provider })
	switch {
	case index < 0:
		candidate.Exclusions = append(candidate.Exclusions, fmt.Sprintf("provider %s is not installed on worker %s",
			profile.Provider, worker.Name))
	case !worker.Providers[index].Ready:
		candidate.Exclusions = append(candidate.Exclusions, fmt.Sprintf("provider %s is not ready on worker %s: %s",
			profile.Provider, worker.Name, cmp.Or(worker.Providers[index].Reason, "no reason reported")))
	case role == roleProducer && worker.Providers[index].NoFileEdits:
		candidate.Exclusions = append(candidate.Exclusions, fmt.Sprintf("provider %s cannot change files on worker %s, "+
			"which producing code needs", profile.Provider, worker.Name))
	case role == roleReviewer && !worker.Providers[index].SandboxedCommands:
		candidate.Exclusions = append(candidate.Exclusions, fmt.Sprintf("provider %s cannot run Git and checks in a "+
			"sandbox on worker %s, which a review needs", profile.Provider, worker.Name))
	default:
		candidate.ProviderVersion = worker.Providers[index].Version
	}
	candidate.Eligible = len(candidate.Exclusions) == 0
	if !candidate.Eligible {
		candidate.Reason = "not eligible: " + strings.Join(candidate.Exclusions, "; ")
		return candidate
	}
	// Evidence comes only from the version the worker runs now; another version's results are not this one's.
	for _, cohort := range evaluation.Cohorts {
		if cohort.Provider == candidate.Provider && cohort.ProviderVersion == candidate.ProviderVersion &&
			cohort.Model == candidate.Model && cohort.Role == role && cohort.Repository == repository {
			candidate.describe(cohort)
		}
	}
	if candidate.Evidence == evidenceInsufficient {
		candidate.Reason = fmt.Sprintf("eligible; not ranked: %d recorded runs of %s %s as %s here is insufficient evidence",
			candidate.Runs, candidate.Provider, cmp.Or(candidate.ProviderVersion, "(version unknown)"), role)
	}
	return candidate
}

func (candidate *routingCandidate) describe(cohort agentCohort) {
	candidate.Runs, candidate.Evidence = cohort.Runs, cohort.Evidence
	rate := float64(cohort.FirstAttemptSucceeded) / float64(cohort.Runs)
	median := cohort.MedianActiveSeconds
	candidate.FirstAttemptSuccessRate, candidate.MedianActiveSeconds = &rate, &median
	switch {
	// A partial run's cost is a lower bound (#1000), so its cohort's cost is not known.
	case cohort.RunsWithCost == cohort.Runs && cohort.RunsWithPartialUsage == 0:
		candidate.CostState = costKnown
	case cohort.RunsWithCost > 0:
		candidate.CostState = costPartial
	}
	if cohort.RunsWithCost > 0 {
		mean := cohort.CostUSD / float64(cohort.RunsWithCost)
		candidate.MeanKnownCostUSD = &mean
	}
	candidate.Reason = fmt.Sprintf("eligible; %d of %d runs succeeded on the first attempt (%s evidence), cost %s",
		cohort.FirstAttemptSucceeded, cohort.Runs, cohort.Evidence, candidate.CostState)
}

// compareCandidates puts eligible candidates with evidence first, best first, as one lexicographic order so the
// ranking never depends on input order: first-attempt success, then cost state (known before partial before
// unknown, so an unknown cost never looks cheap), then mean known cost within fully known costs, then median active
// time, then name.
func compareCandidates(a, b routingCandidate) int {
	rankable := func(candidate routingCandidate) int {
		switch {
		case candidate.Eligible && candidate.Evidence != evidenceInsufficient:
			return 0
		case candidate.Eligible:
			return 1
		}
		return 2
	}
	if order := cmp.Compare(rankable(a), rankable(b)); order != 0 || rankable(a) != 0 {
		return cmp.Or(order, cmp.Compare(a.Name, b.Name), cmp.Compare(a.AgentID, b.AgentID))
	}
	costOrder := map[string]int{costKnown: 0, costPartial: 1, costUnknown: 2}
	order := cmp.Or(cmp.Compare(*b.FirstAttemptSuccessRate, *a.FirstAttemptSuccessRate),
		cmp.Compare(costOrder[a.CostState], costOrder[b.CostState]))
	if order == 0 && a.CostState == costKnown {
		order = cmp.Compare(*a.MeanKnownCostUSD, *b.MeanKnownCostUSD)
	}
	return cmp.Or(order, cmp.Compare(*a.MedianActiveSeconds, *b.MedianActiveSeconds), cmp.Compare(a.Name, b.Name),
		cmp.Compare(a.AgentID, b.AgentID))
}

// agentRouting answers GET /api/v1/projects/{id}/agent-routing?role=producer|reviewer&capabilities=a,b&independent_of=id.
func (store *workGraphStore) agentRouting(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	role := query.Get("role")
	if role != roleProducer && role != roleReviewer {
		http.Error(w, "role must be producer or reviewer", http.StatusBadRequest)
		return
	}
	var capabilities []string
	if raw := strings.TrimSpace(query.Get("capabilities")); raw != "" {
		for _, capability := range strings.Split(raw, ",") {
			capabilities = append(capabilities, strings.TrimSpace(capability))
		}
	}
	if !validAgentTools(capabilities) {
		http.Error(w, "capabilities must be known, distinct agent tools", http.StatusBadRequest)
		return
	}
	project, online := store.runs.registry.onlineProject(r.PathValue("id"))
	if !online || !accessFor(r).allows(project.GitRemote) {
		http.Error(w, "project not found or its worker is offline", http.StatusNotFound)
		return
	}
	worker, online := store.runs.registry.onlineWorker(project.WorkerID)
	if !online {
		http.Error(w, "project not found or its worker is offline", http.StatusNotFound)
		return
	}
	evaluation := store.runs.evaluate(accessFor(r))
	routing := agentRouting{ProjectID: project.ID, Repository: project.GitRemote, Role: role,
		Capabilities: append([]string{}, capabilities...), Candidates: routeAgents(store.agentProfiles(), worker,
			project.GitRemote, role, capabilities, strings.ToLower(query.Get("independent_of")), evaluation)}
	if productID := strings.ToLower(query.Get("product_id")); productID != "" {
		linked, exists := store.objectives.products.get(productID)
		if !exists || !linked.visible(accessFor(r)) {
			http.Error(w, "product not found", http.StatusNotFound)
			return
		}
		if !slices.Contains(linked.RepositoryIDs, project.ID) {
			http.Error(w, "the product does not include this project", http.StatusBadRequest)
			return
		}
		budget := store.productBudget(linked)
		applyBudget(routing.Candidates, budget)
		routing.Budget = &budget
	}
	writeJSON(w, http.StatusOK, routing)
}
