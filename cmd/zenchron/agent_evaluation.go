package main

import (
	"cmp"
	"net/http"
	"slices"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Evaluation roles follow what a run was allowed to do, read from its frozen profile, not what it was asked to do.
const (
	roleProducer   = "producer"
	roleReviewer   = "reviewer"
	roleIntegrator = "integrator"
	rolePlanner    = "planner"
	roleUnknown    = "unknown"
)

// Evidence strength of a cohort by sample size: a new provider version or model starts insufficient and never
// inherits another version's results.
const (
	evidenceInsufficient = "insufficient"
	evidenceLimited      = "limited"
	evidenceModerate     = "moderate"

	minLimitedSample  = 5
	minModerateSample = 20
)

// runOutcome is what an evaluation needs from a settled run. It is kept in the archive index, so archived runs are
// evaluated without reading their records (#744); runs archived before it existed carry none and are not evaluated.
type runOutcome struct {
	Repository        string `json:"repository,omitempty"`
	Provider          string `json:"provider,omitempty"`
	ProviderVersion   string `json:"provider_version,omitempty"`
	Model             string `json:"model,omitempty"`
	Role              string `json:"role"`
	Status            string `json:"status"`
	TerminationReason string `json:"termination_reason,omitempty"`
	Verification      string `json:"verification,omitempty"`
	Attempts          int    `json:"attempts"`
	// ActiveSeconds sums finished attempts; TimedAttempts counts them, so a run whose attempts never finished (a lost
	// lease) is not read as zero seconds.
	ActiveSeconds float64          `json:"active_seconds"`
	TimedAttempts int              `json:"timed_attempts"`
	Usage         *workerapi.Usage `json:"usage,omitempty"`
	// SettledAt dates the outcome for lesson freshness: a live run's last change, or an archived run's creation as
	// recorded in its index entry. Not stored, so the index format gains no field for it.
	SettledAt time.Time `json:"-"`
	// Review is what the run's finished WorkGraph recorded about its unit (#820); absent for direct runs, for runs
	// archived before it was recorded, and while the graph is unfinished.
	Review *unitEvidence `json:"review,omitempty"`
	// MergedCandidate is the candidate the run's merge audit names; escaped defects are recorded against it.
	MergedCandidate string `json:"merged_candidate,omitempty"`
	// Attributed at evaluation from the escaped-defect records, never stored.
	deliveredCandidates, escapedDefects, attestedClean int
}

// outcomeOf reports a settled agent run's outcome; source checks and unsettled runs are not agent work to evaluate.
func outcomeOf(run agentRun) (runOutcome, bool) {
	if run.VerifySource || run.Status == "queued" || run.Status == "running" {
		return runOutcome{}, false
	}
	outcome := runOutcome{Repository: run.Repository, Provider: run.Provider, ProviderVersion: run.ProviderVersion,
		Role: runRole(run), Status: run.Status, TerminationReason: run.TerminationReason, Verification: run.Verification,
		Attempts: run.Attempts, Usage: run.totalUsage(), SettledAt: run.UpdatedAt}
	if run.Profile != nil {
		outcome.Model = run.Profile.Model
		outcome.Provider = cmp.Or(outcome.Provider, run.Profile.Provider)
	}
	if run.MergeAudit != nil {
		outcome.MergedCandidate = run.MergeAudit.CandidateSHA
	}
	for _, attempt := range run.AttemptLog {
		if attempt.FinishedAt != nil {
			outcome.ActiveSeconds += attempt.FinishedAt.Sub(attempt.StartedAt).Seconds()
			outcome.TimedAttempts++
		}
	}
	return outcome, true
}

func runRole(run agentRun) string {
	switch {
	case run.ObjectivePlanner:
		return rolePlanner
	case len(run.Merge) > 0:
		return roleIntegrator
	case run.Profile == nil:
		return roleUnknown
	case slices.Contains(run.Profile.Tools, "code.write"):
		return roleProducer
	}
	return roleReviewer
}

// agentCohort aggregates outcomes of one provider version, model, role and repository. Rates are left to the reader
// with their denominators; nothing is reported as a single score.
type agentCohort struct {
	Provider        string `json:"provider"`
	ProviderVersion string `json:"provider_version"`
	Model           string `json:"model"`
	Role            string `json:"role"`
	Repository      string `json:"repository"`
	Runs            int    `json:"runs"`
	Evidence        string `json:"evidence"`
	Succeeded       int    `json:"succeeded"`
	Failed          int    `json:"failed"`
	Cancelled       int    `json:"cancelled"`
	// FirstAttemptSucceeded counts runs that succeeded on their first claim.
	FirstAttemptSucceeded int `json:"first_attempt_succeeded"`
	// Terminations counts each recorded termination reason, so provider, sandbox, timeout and verification failures
	// stay apart.
	Terminations        map[string]int `json:"terminations"`
	VerificationPassed  int            `json:"verification_passed"`
	VerificationFailed  int            `json:"verification_failed"`
	MedianActiveSeconds float64        `json:"median_active_seconds"`
	InputTokens         int64          `json:"input_tokens"`
	OutputTokens        int64          `json:"output_tokens"`
	RunsWithUsage       int            `json:"runs_with_usage"`
	// RunsWithPartialUsage counts the runs of RunsWithUsage whose usage and cost are a lower bound (#1000), or whose
	// report left a token count unknown.
	RunsWithPartialUsage int     `json:"runs_with_partial_usage"`
	CostUSD              float64 `json:"cost_usd"`
	RunsWithCost         int     `json:"runs_with_cost"`
	// Engineering outcomes beyond execution (#820), from runs whose WorkGraph finished. ReviewedUnits is the
	// denominator for produce units with reviewers: accepted by every reviewer, accepted without a review finding,
	// findings from reviewers and from later stages, remediation passes. ReviewVerdicts is the denominator for
	// reviewers: their final verdicts, and findings later stages reported on work they had accepted.
	ReviewedUnits         int `json:"reviewed_units"`
	IndependentlyAccepted int `json:"independently_accepted"`
	AcceptedFirstReview   int `json:"accepted_first_review"`
	ReviewFindings        int `json:"review_findings"`
	LaterFindings         int `json:"later_findings"`
	RemediationPasses     int `json:"remediation_passes"`
	ReviewVerdicts        int `json:"review_verdicts"`
	ReviewAccepts         int `json:"review_accepts"`
	ReviewsWithEscapes    int `json:"reviews_with_escaped_findings"`
	EscapedFindings       int `json:"escaped_findings"`
	// Defects recorded after merge (#815) against delivered candidates this cohort delivered, produced, or accepted as
	// reviewer. AttestedCandidates were attested free of defects by a person or delegate and have none standing.
	// The state is recorded when a defect stands, verified_zero only when every delivered candidate is attested
	// clean, and unknown otherwise: absence of records is never read as zero.
	DeliveredCandidates int    `json:"delivered_candidates"`
	AttestedCandidates  int    `json:"attested_candidates"`
	EscapedDefects      int    `json:"escaped_defects"`
	EscapedDefectsState string `json:"escaped_defects_state"`
	active              []float64
}

// agentEvaluation is the response of GET /api/v1/agent-evaluations.
type agentEvaluation struct {
	Cohorts []agentCohort `json:"cohorts"`
	// Unknown names what the evaluation does not measure yet, so absent figures are not read as zero.
	Unknown []string `json:"unknown"`
}

const escapedDefectsUnknown = "escaped_defects_after_merge"

// Escaped-defect states of a cohort: not established, every delivered candidate attested free of defects, or defects
// recorded.
const (
	defectsUnknown      = "unknown"
	defectsVerifiedZero = "verified_zero"
	defectsRecorded     = "recorded"
)

var evaluationUnknowns = []string{escapedDefectsUnknown, "human_supervision_minutes",
	"review_evidence_of_runs_archived_before_it_was_recorded", "review_evidence_of_unfinished_work_graphs",
	"runs_archived_before_outcomes_were_recorded", "task_class_beyond_role_and_repository"}

// evaluateAgents aggregates outcomes into cohorts. Pure, so the API and tests share it.
func evaluateAgents(outcomes []runOutcome) agentEvaluation {
	cohorts := map[[5]string]*agentCohort{}
	for _, outcome := range outcomes {
		key := [5]string{outcome.Provider, outcome.ProviderVersion, cmp.Or(outcome.Model, "provider default"), outcome.Role,
			outcome.Repository}
		cohort := cohorts[key]
		if cohort == nil {
			cohort = &agentCohort{Provider: key[0], ProviderVersion: key[1], Model: key[2], Role: key[3], Repository: key[4],
				Terminations: map[string]int{}}
			cohorts[key] = cohort
		}
		cohort.add(outcome)
	}
	evaluation := agentEvaluation{Cohorts: []agentCohort{}, Unknown: evaluationUnknowns}
	for _, cohort := range cohorts {
		cohort.finish()
		evaluation.Cohorts = append(evaluation.Cohorts, *cohort)
	}
	// Escaped defects after merge are known only when every cohort with delivered candidates is attested clean.
	delivering := slices.DeleteFunc(slices.Clone(evaluation.Cohorts), func(cohort agentCohort) bool {
		return cohort.DeliveredCandidates == 0
	})
	if len(delivering) > 0 && !slices.ContainsFunc(delivering, func(cohort agentCohort) bool {
		return cohort.EscapedDefectsState != defectsVerifiedZero
	}) {
		evaluation.Unknown = slices.DeleteFunc(slices.Clone(evaluationUnknowns), func(name string) bool {
			return name == escapedDefectsUnknown
		})
	}
	slices.SortFunc(evaluation.Cohorts, func(a, b agentCohort) int {
		return cmp.Or(cmp.Compare(b.Runs, a.Runs), cmp.Compare(a.Provider, b.Provider),
			cmp.Compare(a.ProviderVersion, b.ProviderVersion), cmp.Compare(a.Model, b.Model), cmp.Compare(a.Role, b.Role),
			cmp.Compare(a.Repository, b.Repository))
	})
	return evaluation
}

func (cohort *agentCohort) add(outcome runOutcome) {
	cohort.Runs++
	switch outcome.Status {
	case "succeeded":
		cohort.Succeeded++
		if outcome.Attempts == 1 {
			cohort.FirstAttemptSucceeded++
		}
	case "failed":
		cohort.Failed++
	case "cancelled":
		cohort.Cancelled++
	}
	if outcome.TerminationReason != "" {
		cohort.Terminations[outcome.TerminationReason]++
	}
	switch outcome.Verification {
	case workerapi.VerificationPassed:
		cohort.VerificationPassed++
	case workerapi.VerificationFailed:
		cohort.VerificationFailed++
	}
	if outcome.TimedAttempts > 0 {
		cohort.active = append(cohort.active, outcome.ActiveSeconds)
	}
	cohort.addReview(outcome.Review)
	cohort.DeliveredCandidates += outcome.deliveredCandidates
	cohort.EscapedDefects += outcome.escapedDefects
	cohort.AttestedCandidates += outcome.attestedClean
	if usage := outcome.Usage; usage != nil {
		cohort.RunsWithUsage++
		input, output, lowerBound := usage.KnownTokens()
		if lowerBound {
			cohort.RunsWithPartialUsage++
		}
		cohort.InputTokens += input
		cohort.OutputTokens += output
		if usage.CostUSD != nil {
			cohort.RunsWithCost++
			cohort.CostUSD += *usage.CostUSD
		}
	}
}

func (cohort *agentCohort) addReview(evidence *unitEvidence) {
	switch {
	case evidence == nil:
		return
	case evidence.Kind == unitReview:
		cohort.ReviewVerdicts++
		if evidence.Verdict == "accept" {
			cohort.ReviewAccepts++
		}
		if evidence.EscapedFindings > 0 {
			cohort.ReviewsWithEscapes++
		}
		cohort.EscapedFindings += evidence.EscapedFindings
		return
	}
	cohort.ReviewedUnits++
	if evidence.Accepted {
		cohort.IndependentlyAccepted++
	}
	if evidence.AcceptedFirstReview {
		cohort.AcceptedFirstReview++
	}
	cohort.ReviewFindings += evidence.ReviewFindings
	cohort.LaterFindings += evidence.LaterFindings
	cohort.RemediationPasses += evidence.RemediationPasses
}

func (cohort *agentCohort) finish() {
	switch {
	case cohort.Runs >= minModerateSample:
		cohort.Evidence = evidenceModerate
	case cohort.Runs >= minLimitedSample:
		cohort.Evidence = evidenceLimited
	default:
		cohort.Evidence = evidenceInsufficient
	}
	switch {
	case cohort.EscapedDefects > 0:
		cohort.EscapedDefectsState = defectsRecorded
	case cohort.DeliveredCandidates > 0 && cohort.AttestedCandidates == cohort.DeliveredCandidates:
		cohort.EscapedDefectsState = defectsVerifiedZero
	default:
		cohort.EscapedDefectsState = defectsUnknown
	}
	slices.Sort(cohort.active)
	if count := len(cohort.active); count > 0 {
		cohort.MedianActiveSeconds = (cohort.active[(count-1)/2] + cohort.active[count/2]) / 2
	}
}

// agentEvaluations answers GET /api/v1/agent-evaluations over live and archived runs of repositories the caller may
// read; runs of other repositories influence no cohort or count.
func (store *agentRunStore) agentEvaluations(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, store.evaluate(accessFor(r)))
}

// evaluate aggregates the outcomes of runs of repositories access may read.
func (store *agentRunStore) evaluate(access requestAccess) agentEvaluation {
	store.mu.Lock()
	var runs []evaluatedRun
	for id, item := range store.items {
		if outcome, settled := outcomeOf(item); settled && access.allows(item.Repository) {
			runs = append(runs, evaluatedRun{id: id, graphID: item.GraphID, outcome: outcome})
		}
	}
	for id, entry := range store.archived {
		if _, live := store.items[id]; !live && entry.Outcome != nil && access.allows(entry.Outcome.Repository) {
			runs = append(runs, evaluatedRun{id: id, graphID: entry.GraphID, outcome: *entry.Outcome})
		}
	}
	defects := store.standingDefectsLocked()
	store.mu.Unlock()
	return evaluateAgents(attributeEscapedDefects(runs, defects))
}
