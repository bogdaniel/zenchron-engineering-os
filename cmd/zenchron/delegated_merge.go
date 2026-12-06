package main

import (
	"cmp"
	"fmt"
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

// recordEvidence answers POST /api/v1/agent-runs/{id}/evidence. Evidence is bound to the run's exact candidate.
func (store *agentRunStore) recordEvidence(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Kind       string `json:"kind"`
		CommitSHA  string `json:"commit_sha"`
		Result     string `json:"result"`
		Summary    string `json:"summary"`
		AsDelegate string `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if input.Kind != "browser" || (input.Result != "passed" && input.Result != "failed") || !fullGitSHA(input.CommitSHA) ||
		strings.TrimSpace(input.Summary) == "" || len(input.Summary) > 2000 {
		http.Error(w, "evidence needs kind browser, result passed or failed, a full commit SHA and a summary of at most 2000 bytes", http.StatusBadRequest)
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
	by := cmp.Or(access.user, localOperator)
	if delegate := strings.TrimSpace(input.AsDelegate); delegate != "" {
		if store.graphs == nil {
			http.Error(w, "no delivery delegation is available", http.StatusForbidden)
			return
		}
		grant, granted := store.graphs.objectives.products.deliveryGrant(access, delegate, item.ProjectID, false)
		if !granted {
			http.Error(w, "no active delivery delegation lets "+delegate+" act on this repository", http.StatusForbidden)
			return
		}
		by = "delegate:" + grant.Delegate
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	item = store.items[id]
	if item.CommitSHA != input.CommitSHA {
		http.Error(w, "evidence must name the run's current candidate "+item.CommitSHA, http.StatusConflict)
		return
	}
	if len(item.Evidence) >= maxRunEvidence {
		http.Error(w, "this run holds the maximum number of evidence records", http.StatusConflict)
		return
	}
	previous := item
	item.Evidence = append(slices.Clone(item.Evidence), runEvidence{Kind: input.Kind, CommitSHA: input.CommitSHA,
		Result: input.Result, Summary: strings.TrimSpace(input.Summary), By: by, At: time.Now().UTC()})
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		http.Error(w, "could not persist the evidence", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, item.Evidence[len(item.Evidence)-1])
}

// runForPullRequest returns the run whose candidate Zenchron published as this pull request.
func (store *agentRunStore) runForPullRequest(repository string, number int) (agentRun, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, item := range store.items {
		if sameRepository(item.Repository, repository) && item.PullRequestNumber == number && item.Publication == publicationPublished {
			return item, true
		}
	}
	return agentRun{}, false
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
	if _, _, _, reviewed := store.graphs.publicationBinding(run, head); !reviewed {
		return run, nil, "the independent reviews of the integrated candidate are not current and accepted"
	}
	plan, integrate, exists := store.graphs.planOf(run)
	switch {
	case !exists:
		return run, nil, "the approved plan of this candidate is unavailable"
	case plan.RequirementContext == "" && store.graphs.objectives.hasRequirements(plan.ObjectiveID):
		return run, nil, "requirements assurance is missing: the approved plan did not carry the objective's confirmed requirements; re-plan it"
	case requiresBrowserEvidence(integrate) && !hasPassedEvidence(run, evidenceBrowser, head):
		return run, nil, "the approved plan requires browser verification; record passed browser evidence for " + shortCommit(head)
	case slices.ContainsFunc(run.Evidence, func(item runEvidence) bool { return item.CommitSHA == head && item.Result == "failed" }):
		return run, nil, "failed evidence is recorded for this candidate"
	}
	return run, grant, ""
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
	return slices.ContainsFunc(run.Evidence, func(item runEvidence) bool {
		return item.Kind == kind && item.CommitSHA == commit && item.Result == "passed"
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
	graph := store.graphs[run.GraphID]
	if graph == nil || graph.PlanRevision < 1 || graph.PlanRevision > len(store.plans[graph.ObjectiveID]) {
		return objectivePlan{}, nil, false
	}
	plan := store.plans[graph.ObjectiveID][graph.PlanRevision-1]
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

// hasRequirements reports whether the objective was approved against confirmed story requirements.
func (store *objectiveStore) hasRequirements(id string) bool {
	item, exists := store.get(id)
	return exists && len(item.RequirementRefs) > 0
}
