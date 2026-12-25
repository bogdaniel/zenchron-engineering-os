package main

import (
	"log"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const maxBatchIssues = 20

// issueBatchStatus is the aggregate of one issue batch (#268): one ordinary governed run per issue, executed under the
// existing worker concurrency limit. The batch adds no scheduler and no store; its runs carry its id.
type issueBatchStatus struct {
	ID     string           `json:"id"`
	Counts map[string]int   `json:"counts"`
	Runs   []issueBatchItem `json:"runs"`
	// Replayed marks the answer to a repeated submission id: nothing was queued by this request.
	Replayed bool `json:"replayed,omitempty"`
}

type issueBatchItem struct {
	IssueNumber    int    `json:"issue_number"`
	IssueTitle     string `json:"issue_title"`
	RunID          string `json:"run_id"`
	Status         string `json:"status"`
	PullRequestURL string `json:"pull_request_url,omitempty"`
	// Handoff is the run's typed handoff summary; NeedsHandoff marks a succeeded run that reported none, which the
	// batch does not count as delivered.
	Handoff      string `json:"handoff,omitempty"`
	NeedsHandoff bool   `json:"needs_handoff,omitempty"`
}

// createIssueBatch queues one run per issue with one agent on one checkout. Every issue is checked before any run is
// queued, so an unknown, untrusted or non-issue number creates nothing.
func (store *agentRunStore) createIssueBatch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID           string `json:"id"` // optional; names this submission so that a retry is not a second batch
		AgentID      string `json:"agent_id"`
		ProjectID    string `json:"project_id"`
		IssueNumbers []int  `json:"issue_numbers"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.ID, input.AgentID, input.ProjectID = strings.ToLower(input.ID), strings.ToLower(input.AgentID), strings.ToLower(input.ProjectID)
	if input.ID != "" && !validHexID(input.ID) {
		http.Error(w, "id must be 32 hex characters", http.StatusBadRequest)
		return
	}
	sorted := slices.Clone(input.IssueNumbers)
	slices.Sort(sorted)
	if len(sorted) == 0 || len(sorted) > maxBatchIssues || sorted[0] < 1 || len(slices.Compact(slices.Clone(sorted))) != len(sorted) {
		http.Error(w, "issue_numbers must list 1 to 20 distinct positive issue numbers", http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	batchID := input.ID
	if batchID == "" {
		var err error
		if batchID, err = newHexID(); err != nil {
			http.Error(w, "could not create a batch id", http.StatusInternalServerError)
			return
		}
	}
	var submitted []agentRun
	for _, number := range input.IssueNumbers {
		submitted = append(submitted, agentRun{ID: batchRunID(batchID, number), AgentID: input.AgentID,
			ProjectID: input.ProjectID, IssueNumber: number})
	}
	// A retry is answered before the checks below. The lock keeps it from seeing a batch that is still being queued.
	answered := func() bool {
		store.batches.Lock()
		defer store.batches.Unlock()
		return store.answerBatchResubmission(w, access, batchID, submitted)
	}
	if input.ID != "" && answered() {
		return
	}
	store.agents.mu.RLock()
	profile, exists := store.agents.items[input.AgentID]
	store.agents.mu.RUnlock()
	if exists {
		profile, exists = store.agents.activeSnapshot(profile)
	}
	if !exists || !workerapi.ExecutableProvider(profile.Provider) {
		http.Error(w, "agent_id must name an active profile whose provider a worker can execute", http.StatusConflict)
		return
	}
	project, online := store.registry.onlineProject(input.ProjectID)
	if !online || !access.allows(project.GitRemote) || !access.mayDispatchTo(project.WorkerID) {
		http.Error(w, "project has no online worker you may dispatch to", http.StatusConflict)
		return
	}
	var prepared []agentRun
	for _, number := range input.IssueNumbers {
		item := agentRun{ID: batchRunID(batchID, number), AgentID: profile.ID, AgentName: profile.Name, ProjectID: project.ID, ProjectName: project.Name,
			Repository: project.GitRemote, BaseBranch: project.Branch, WorkerID: project.WorkerID, WorkerName: project.WorkerName,
			Provider: profile.Provider, Profile: &profile, CreatedBy: access.user, BatchID: batchID}
		if status, message := store.attachIssue(r.Context(), &item, number); status != 0 {
			http.Error(w, "issue #"+strconv.Itoa(number)+": "+message+"; no run was queued", status)
			return
		}
		prepared = append(prepared, item)
	}
	store.batches.Lock()
	defer store.batches.Unlock()
	// A simultaneous submission of the same id may have been queued since the lookup above.
	if input.ID != "" && store.answerBatchResubmission(w, access, batchID, submitted) {
		return
	}
	if status, message := store.enqueueAll(prepared); status != 0 {
		http.Error(w, "could not queue the batch: "+message, status)
		return
	}
	store.writeBatch(w, batchID, access, false)
}

// writeBatch answers a batch submission with the batch's aggregate status.
func (store *agentRunStore) writeBatch(w http.ResponseWriter, id string, access requestAccess, replayed bool) {
	status, err := store.batchStatus(id, access)
	if err != nil {
		log.Printf("%v", err)
		http.Error(w, "the archived run could not be read", http.StatusInternalServerError)
		return
	}
	status.Replayed = replayed
	writeJSON(w, http.StatusCreated, status)
}

// issueBatch reports the aggregate status of a batch the caller may see.
func (store *agentRunStore) issueBatch(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	status, err := store.batchStatus(id, accessFor(r))
	if err != nil {
		log.Printf("%v", err)
		http.Error(w, "the archived run could not be read", http.StatusInternalServerError)
		return
	}
	if !validHexID(id) || len(status.Runs) == 0 {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// batchRunsLocked returns every run of a batch, live or archived. The caller holds store.mu.
func (store *agentRunStore) batchRunsLocked(id string) ([]agentRun, error) {
	var runs []agentRun
	for _, run := range store.items {
		if run.BatchID == id {
			runs = append(runs, run)
		}
	}
	for runID, entry := range store.archived {
		if _, live := store.items[runID]; live || entry.BatchID != id {
			continue
		}
		run, _, err := store.archivedLocked(runID)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

func (store *agentRunStore) batchStatus(id string, access requestAccess) (issueBatchStatus, error) {
	status := issueBatchStatus{ID: id, Counts: map[string]int{}, Runs: []issueBatchItem{}}
	store.mu.Lock()
	defer store.mu.Unlock()
	runs, err := store.batchRunsLocked(id)
	if err != nil {
		return status, err
	}
	for _, run := range runs {
		if !access.allows(run.Repository) {
			continue
		}
		entry := issueBatchItem{IssueNumber: run.IssueNumber, IssueTitle: run.IssueTitle, RunID: run.ID,
			Status: run.Status, PullRequestURL: run.PullRequestURL}
		if run.Status == "succeeded" {
			if result, err := parseUnitResult(run.Result); err == nil && result.Handoff != nil {
				entry.Handoff = result.Handoff.Summary
			} else {
				entry.NeedsHandoff = true
				status.Counts["needs_handoff"]++
			}
		}
		status.Counts[run.Status]++
		status.Runs = append(status.Runs, entry)
	}
	sort.Slice(status.Runs, func(i, j int) bool { return status.Runs[i].IssueNumber < status.Runs[j].IssueNumber })
	return status, nil
}
