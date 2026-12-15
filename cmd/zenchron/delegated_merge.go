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

// runEvidence is a recorded check of an exact candidate outside the provider and Zenchron's verification, for example
// a browser check required by the approved plan (#705). It names who recorded it and never stands for a human review.
type runEvidence struct {
	Kind      string    `json:"kind"`
	CommitSHA string    `json:"commit_sha"`
	Result    string    `json:"result"`
	Summary   string    `json:"summary"`
	By        string    `json:"by"`
	At        time.Time `json:"at"`
	// Supersedes names an earlier record of this run, by position, that this one corrects (#733); Reason says why.
	// The earlier record is kept unchanged. A "withdrawn" result corrects without replacing: the check is unverified.
	Supersedes *int   `json:"supersedes,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// Obligation names the regression obligation this check re-verifies on the candidate (#734). Obligations names
	// several at once, all with this record's result (#743), so a candidate's evidence stays bounded however many
	// obligations a product accumulates. A record uses at most one of the two fields.
	Obligation  string   `json:"obligation,omitempty"`
	Obligations []string `json:"obligations,omitempty"`
	// Findings are the finding lineages a person observed resolved on the candidate (#1025); only a record of kind
	// finding has them, and it cites no regression obligation.
	Findings []string `json:"findings,omitempty"`
}

// evidenceFinding is the kind of a person's record that cited findings are resolved on the exact candidate (#1025).
const evidenceFinding = "finding"

// maxEvidenceObligations bounds the obligations one record may cover, and so the record's size.
const maxEvidenceObligations = 200

// covers reports whether the record re-verifies the regression obligation id.
func (record runEvidence) covers(id string) bool {
	return record.Obligation == id || slices.Contains(record.Obligations, id)
}

// regression reports whether the record re-verifies regression obligations rather than the candidate's own work.
func (record runEvidence) regression() bool {
	return record.Obligation != "" || len(record.Obligations) > 0
}

// obligationSet is the sorted set of obligations or findings a record covers, for comparing a correction with its
// original. A record cites only one of the two, and a correction keeps its original's kind.
func (record runEvidence) obligationSet() []string {
	set := append(slices.Clone(record.Obligations), record.Findings...)
	if record.Obligation != "" {
		set = append(set, record.Obligation)
	}
	slices.Sort(set)
	return slices.Compact(set)
}

// evidenceWithdrawn is the result of a correction that invalidates a record without replacement evidence.
const evidenceWithdrawn = "withdrawn"

// effectiveEvidence returns the records that still count: neither superseded by a later correction nor a withdrawal.
func effectiveEvidence(records []runEvidence) []runEvidence {
	superseded := supersededRecords(records)
	var effective []runEvidence
	for index, record := range records {
		if !superseded[index] && record.Result != evidenceWithdrawn {
			effective = append(effective, record)
		}
	}
	return effective
}

// supersededRecords returns the positions of records a later correction replaced.
func supersededRecords(records []runEvidence) map[int]bool {
	superseded := map[int]bool{}
	for _, record := range records {
		if record.Supersedes != nil {
			superseded[*record.Supersedes] = true
		}
	}
	return superseded
}

// supersessionProblem says why a correction of record index by a new record is refused, or returns "".
// A record may be corrected by whoever recorded it, or by a person; a delegate never overturns another party's record.
func supersessionProblem(records []runEvidence, index int, kind, commit, reason, by string, cited []string) string {
	switch {
	case index < 0 || index >= len(records):
		return "supersedes must name an existing evidence record of this run"
	case !slices.Equal(records[index].obligationSet(), runEvidence{Obligations: cited}.obligationSet()):
		return "a correction must cover the same regression obligations or findings as the record it supersedes"
	case records[index].By != by && strings.HasPrefix(by, "delegate:"):
		return "a delegate may correct only evidence it recorded; ask a person to correct " + records[index].By + "'s record"
	case records[index].Kind != kind || records[index].CommitSHA != commit:
		return "a correction must be of the same kind and the same candidate as the record it supersedes"
	case strings.TrimSpace(reason) == "" || len(reason) > 500:
		return "a correction needs a reason of 1 to 500 bytes"
	}
	for _, record := range records {
		if record.Supersedes != nil && *record.Supersedes == index {
			return "that record was already corrected; correct the latest record instead"
		}
	}
	return ""
}

// mergeRecord is the audit of a merge performed through Zenchron: by a delegate under a delivery delegation (#632),
// or by the signed-in operator, with DelegatedBy empty.
type mergeRecord struct {
	By           string    `json:"by"`
	DelegatedBy  string    `json:"delegated_by"`
	GrantProduct string    `json:"grant_product"`
	CandidateSHA string    `json:"candidate_sha"`
	HeadSHA      string    `json:"head_sha"`
	MergeCommit  string    `json:"merge_commit"`
	Checks       []string  `json:"checks"`
	At           time.Time `json:"at"`
}

const maxRunEvidence = 20

// citedObligations normalizes the obligations a request cites: one by "obligation" or several by "obligations".
func citedObligations(single string, several []string) ([]string, string) {
	if strings.TrimSpace(single) != "" && len(several) > 0 {
		return nil, "cite obligations with either obligation or obligations, not both"
	}
	if single = strings.TrimSpace(single); single != "" {
		several = []string{single}
	}
	if len(several) > maxEvidenceObligations {
		return nil, fmt.Sprintf("one record may cover at most %d obligations", maxEvidenceObligations)
	}
	cited := make([]string, 0, len(several))
	for _, id := range several {
		id = strings.ToLower(strings.TrimSpace(id))
		if !validHexID(id) {
			return nil, "every obligation must be a 32-character id"
		}
		cited = append(cited, id)
	}
	slices.Sort(cited)
	return slices.Compact(cited), ""
}

// recordEvidence answers POST /api/v1/agent-runs/{id}/evidence. Evidence is bound to the run's exact candidate.
func (store *agentRunStore) recordEvidence(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Kind        string   `json:"kind"`
		CommitSHA   string   `json:"commit_sha"`
		Result      string   `json:"result"`
		Summary     string   `json:"summary"`
		AsDelegate  string   `json:"as_delegate"`
		Supersedes  *int     `json:"supersedes"`
		Reason      string   `json:"reason"`
		Obligation  string   `json:"obligation"`
		Obligations []string `json:"obligations"`
		Findings    []string `json:"findings"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	withdrawal := input.Result == evidenceWithdrawn && input.Supersedes != nil
	finding := input.Kind == evidenceFinding
	if input.Kind != evidenceBrowser && !finding || (input.Result != "passed" && input.Result != "failed" && !withdrawal) ||
		!fullGitSHA(input.CommitSHA) || strings.TrimSpace(input.Summary) == "" || len(input.Summary) > 2000 {
		http.Error(w, "evidence needs kind browser or finding, result passed or failed (or withdrawn when it supersedes a record), "+
			"a full commit SHA and a summary of at most 2000 bytes", http.StatusBadRequest)
		return
	}
	if finding != (len(input.Findings) > 0) || finding && (input.Obligation != "" || len(input.Obligations) > 0) {
		http.Error(w, "finding evidence cites one or more findings and no regression obligation; other kinds cite no finding",
			http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	store.mu.Lock()
	item, exists := store.items[id]
	store.mu.Unlock()
	if !exists || !access.allows(item.Repository) {
		http.NotFound(w, r)
		return
	}
	by, problem := store.recorderFor(access, input.AsDelegate, item.ProjectID)
	if problem != "" {
		http.Error(w, problem, http.StatusForbidden)
		return
	}
	// #1025, #198: a finding is resolved only by a person's observation. A delegate is the autonomous actor that would
	// also publish and merge, so its record would be the candidate's side approving itself.
	if finding && strings.HasPrefix(by, "delegate:") {
		http.Error(w, "finding evidence is recorded by a person; no delegate resolves a finding", http.StatusForbidden)
		return
	}
	// Checked before the run lock: applicability reads the graph store, which is locked before runs elsewhere.
	// ponytail: an obligation retired, or a candidate replaced, between this check and the write can still be cited;
	// harmless, since the merge gate re-derives applicability and counts only evidence for the current head.
	cited, problem := citedObligations(input.Obligation, input.Obligations)
	if finding {
		cited, problem = citedFindings(input.Findings)
	}
	if problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	if finding {
		problem = "finding evidence belongs on the current integration run of a live work graph"
		if store.graphs != nil {
			problem = store.graphs.findingCitationProblem(item, cited)
		}
		if problem != "" {
			http.Error(w, problem, http.StatusConflict)
			return
		}
	}
	if len(cited) > 0 && !finding {
		var applicable []regressionObligation
		if store.graphs != nil {
			applicable = store.graphs.applicableObligations(item)
		}
		for _, id := range cited {
			if !slices.ContainsFunc(applicable, func(obligation regressionObligation) bool { return obligation.ID == id }) {
				http.Error(w, "obligation "+id+" is not an active regression obligation that applies to this candidate", http.StatusConflict)
				return
			}
		}
	}
	graphID := item.GraphID
	if finding {
		if store.graphs == nil {
			http.Error(w, "finding evidence belongs on the current integration run of a live work graph", http.StatusConflict)
			return
		}
		// Keep the candidate stable through the run write; the graph lock always precedes the run lock.
		store.graphs.mu.Lock()
		defer store.graphs.mu.Unlock()
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	item = store.items[id]
	if item.CommitSHA != input.CommitSHA || finding && item.GraphID != graphID {
		http.Error(w, "evidence must name the run's current candidate "+item.CommitSHA, http.StatusConflict)
		return
	}
	if finding {
		graph := store.graphs.graphs[graphID]
		if graph == nil {
			http.Error(w, "finding evidence belongs on the current integration run of a live work graph", http.StatusConflict)
			return
		}
		integrate := graph.integrateUnit()
		if integrate == nil || integrate.Candidate != input.CommitSHA || len(integrate.RunIDs) == 0 ||
			integrate.RunIDs[len(integrate.RunIDs)-1] != item.ID {
			http.Error(w, "finding evidence must name the current integrated candidate", http.StatusConflict)
			return
		}
	}
	if len(item.Evidence) >= maxRunEvidence {
		http.Error(w, "this run holds the maximum number of evidence records", http.StatusConflict)
		return
	}
	if input.Supersedes != nil {
		if problem := supersessionProblem(item.Evidence, *input.Supersedes, input.Kind, input.CommitSHA, input.Reason, by, cited); problem != "" {
			http.Error(w, problem, http.StatusConflict)
			return
		}
	}
	previous := item
	item.Evidence = append(slices.Clone(item.Evidence), runEvidence{Kind: input.Kind, CommitSHA: input.CommitSHA,
		Result: input.Result, Summary: strings.TrimSpace(input.Summary), By: by, At: time.Now().UTC(),
		Supersedes: input.Supersedes, Reason: strings.TrimSpace(input.Reason)})
	// One cited obligation keeps the original field, so records read the same as before #743.
	switch last := &item.Evidence[len(item.Evidence)-1]; {
	case finding:
		last.Findings = cited
	case len(cited) == 1:
		last.Obligation = cited[0]
	default:
		last.Obligations = cited
	}
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		http.Error(w, "could not persist the evidence", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, item.Evidence[len(item.Evidence)-1])
}

// recorderFor names who records on a run of projectID: the caller, or a delegate one of the caller's active delivery
// delegations names. problem explains a refusal.
func (store *agentRunStore) recorderFor(access requestAccess, asDelegate, projectID string) (by, problem string) {
	delegate := strings.TrimSpace(asDelegate)
	if delegate == "" {
		return cmp.Or(access.user, localOperator), ""
	}
	if store.graphs == nil {
		return "", "no delivery delegation is available"
	}
	grant, granted := store.graphs.objectives.products.deliveryGrant(access, delegate, projectID, false)
	if !granted {
		return "", "no active delivery delegation lets " + delegate + " act on this repository"
	}
	return "delegate:" + grant.Delegate, ""
}

// runForPullRequest returns the run whose candidate Zenchron published as this pull request.
func (store *agentRunStore) runForPullRequest(repository string, number int) (agentRun, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.newestRunForPullRequestLocked(repository, number, true)
}

// delegatedMergeCheck decides whether a delegate may merge pull request number of repository at head. Every
// requirement that a human approval does not replace is checked here; the caller still checks GitHub's mergeability,
// CI and change requests. It returns the run to record the merge on, the grant, or an actionable refusal.
func (store *agentRunStore) delegatedMergeCheck(access requestAccess, delegate, repository string, number int, head string) (agentRun, *deliveryDelegation, string) {
	run, found := store.runForPullRequest(repository, number)
	switch {
	case !found:
		return run, nil, "this pull request was not published by Zenchron, so no verified candidate backs it"
	case store.graphs == nil:
		return run, nil, "no delivery delegation is available"
	}
	grant, granted := store.graphs.objectives.products.deliveryGrant(access, delegate, run.ProjectID, true)
	switch {
	case !granted:
		return run, nil, "no active delivery delegation with merge lets " + delegate + " merge in this repository"
	case run.CommitSHA != head:
		return run, nil, fmt.Sprintf("the pull request head %s is not the verified candidate %s; the changed head needs review and verification first", shortCommit(head), shortCommit(run.CommitSHA))
	case run.Verification != "passed":
		return run, nil, "Zenchron verification of the candidate has not passed (" + cmp.Or(run.Verification, "not run") + ")"
	}
	if problem := store.graphs.findingObligationProblem(run, head); problem != "" {
		return run, nil, problem
	}
	if _, _, _, reviewed := store.graphs.publicationBinding(run, head); !reviewed {
		return run, nil, "the independent reviews of the integrated candidate are not current and accepted"
	}
	plan, integrate, exists := store.graphs.planOf(run)
	switch {
	case !exists:
		return run, nil, "the approved plan of this candidate is unavailable"
	case plan.RequirementContext == "" && store.graphs.objectives.hasRequirements(plan.ObjectiveID):
		return run, nil, "requirements assurance is missing: the approved plan did not carry the objective's confirmed requirements; re-plan it"
	}
	if problem := store.staleCandidate(run); problem != "" {
		return run, nil, problem
	}
	switch {
	case requiresBrowserEvidence(integrate) && !hasPassedEvidence(run, evidenceBrowser, head):
		return run, nil, "the approved plan requires browser verification; record passed browser evidence for " + shortCommit(head)
	case slices.ContainsFunc(effectiveEvidence(run.Evidence), func(item runEvidence) bool { return item.CommitSHA == head && item.Result == "failed" }):
		return run, nil, "failed evidence is recorded for this candidate"
	}
	// #734: delivered behaviour this candidate may break needs fresh evidence on this exact head.
	if problem := obligationProblem(run, store.graphs.applicableObligations(run), head); problem != "" {
		return run, nil, problem
	}
	return run, grant, ""
}

// staleCandidate returns why a WorkGraph candidate whose plan was approved against a superseded requirement may be
// neither published nor merged by anyone, or "" (#632). planOf takes the graph lock, so callers hold no store lock.
func (store *agentRunStore) staleCandidate(run agentRun) string {
	if run.GraphID == "" || store.graphs == nil {
		return ""
	}
	plan, _, planned := store.graphs.planOf(run)
	if !planned {
		return ""
	}
	if stale := store.graphs.staleRequirementOf(plan); stale != "" {
		return staleCandidateProblem(stale)
	}
	return ""
}

// staleMergeCandidate is staleCandidate for the run Zenchron published as pull request number of repository
// ("owner/name"), or "" when Zenchron published none.
func (registry *workerRegistry) staleMergeCandidate(repository string, number int) string {
	if registry.runs == nil {
		return ""
	}
	run, found := registry.runs.runForPullRequest("github.com/"+repository, number)
	if !found {
		return ""
	}
	return registry.runs.staleCandidate(run)
}

// staleCandidateProblem refuses a step on a candidate planned against a requirement revision no longer in force.
func staleCandidateProblem(requirementID string) string {
	return "requirement " + requirementID + " changed after this candidate's plan was approved; re-plan against the revision in force"
}

// requiresBrowserEvidence reports whether the plan's integrate unit names a browser check as acceptance.
func requiresBrowserEvidence(integrate *workUnit) bool {
	return integrate != nil && slices.ContainsFunc(integrate.Acceptance, namesBrowserCheck)
}

// namesBrowserCheck reports whether an acceptance criterion asks for a browser check.
// ponytail: keyword match on "browser"; give acceptance criteria a typed check kind if plans need others.
func namesBrowserCheck(criterion string) bool {
	return strings.Contains(strings.ToLower(criterion), "browser")
}

func hasPassedEvidence(run agentRun, kind, commit string) bool {
	return slices.ContainsFunc(effectiveEvidence(run.Evidence), func(item runEvidence) bool {
		// A re-check of earlier work is not evidence for the candidate's own criteria.
		return item.Kind == kind && item.CommitSHA == commit && item.Result == "passed" && !item.regression()
	})
}

// strictCIPassed requires every reported check to have finished without failure and at least one to have succeeded.
// Skipped and neutral checks (for example a reviewer bot that skipped) never count as success.
func strictCIPassed(checks []gitHubCheckRun, status gitHubCommitStatus) (bool, []string) {
	var passed []string
	for _, check := range checks {
		switch {
		case check.Status != "completed":
			return false, nil
		case check.Conclusion == "success":
			passed = append(passed, check.Name)
		case check.Conclusion != "skipped" && check.Conclusion != "neutral":
			return false, nil
		}
	}
	if status.State == "failure" || status.State == "error" || (status.State == "pending" && len(status.Statuses) > 0) {
		return false, nil
	}
	return len(passed) > 0, passed
}

// recordMerge stores the audit of a merge on the run.
func (store *agentRunStore) recordMerge(runID string, record mergeRecord) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[runID]
	if !exists {
		return fmt.Errorf("run %s is missing", runID)
	}
	previous := item
	item.MergeAudit = &record
	store.items[runID] = item
	if err := store.persistLocked(); err != nil {
		store.items[runID] = previous
		return err
	}
	return nil
}

// planOf returns the approved plan behind a graph run and the plan's integrate unit.
func (store *workGraphStore) planOf(run agentRun) (objectivePlan, *workUnit, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	graph := store.findGraphLocked(run.GraphID)
	if graph == nil {
		return objectivePlan{}, nil, false
	}
	plan, found, err := store.planLocked(graph.ObjectiveID, graph.PlanRevision)
	if err != nil {
		log.Printf("%v", err)
	}
	if !found || err != nil {
		return objectivePlan{}, nil, false
	}
	if plan.GraphID != graph.ID || plan.Hash != graph.PlanHash {
		return objectivePlan{}, nil, false
	}
	for index := range graph.Units {
		if graph.Units[index].Kind == unitIntegrate {
			integrate := graph.Units[index]
			return plan, &integrate, true
		}
	}
	return plan, nil, true
}

// hasRequirements reports whether the objective, or the ancestor it delivers for, was approved against confirmed story
// requirements.
func (store *objectiveStore) hasRequirements(id string) bool {
	store.mu.RLock()
	defer store.mu.RUnlock()
	item, exists := store.items[id]
	return exists && len(deliveredRefs(store.items, item)) > 0
}

// staleRequirementOf returns the short ID of a requirement the plan was frozen at that is no longer the revision in
// force, or "" (#632). A plan proposed before plans froze revisions is judged by its item's delivered revisions, and is
// also stale when one of them was confirmed after the plan was made: approving the change into the item must not make
// the old candidate current.
func (store *workGraphStore) staleRequirementOf(plan objectivePlan) string {
	if len(plan.RequirementRefs) > 0 {
		return store.objectives.staleRefsUnlocked(plan.RequirementRefs)
	}
	item, exists := store.objectives.get(plan.ObjectiveID)
	if !exists {
		return ""
	}
	refs := store.objectives.deliveredRefs(item)
	if stale := store.objectives.staleRefsUnlocked(refs); stale != "" {
		return stale
	}
	return store.objectives.confirmedAfterUnlocked(refs, plan.CreatedAt)
}
