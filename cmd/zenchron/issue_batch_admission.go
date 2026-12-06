package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// admittedTask is one issue of a batch turned into a governed Task.
type admittedTask struct {
	TaskID      string   `json:"task_id"`
	IssueNumber int      `json:"issue_number"`
	RunID       string   `json:"run_id"`
	Candidate   string   `json:"candidate"`
	Files       []string `json:"files"`
	DependsOn   []string `json:"depends_on"`
}

// admitIssueBatch turns a finished issue batch into governed delivery (#723). Each issue becomes a Task under one
// new Objective, linked to its GitHub issue and naming its finished run as the candidate to admit. A task whose
// candidate changes a file an earlier issue's candidate changed depends on that task, so the dependency hold
// delivers them one after another on a fresh base instead of as conflicting pull requests. Nothing is reviewed,
// published or merged here: each Task is planned, reviewed, integrated and verified through the WorkGraph path.
func (store *agentRunStore) admitIssueBatch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProductID string `json:"product_id"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if store.graphs == nil || store.graphs.objectives == nil {
		http.Error(w, "governed delivery is unavailable", http.StatusConflict)
		return
	}
	id, access := strings.ToLower(r.PathValue("id")), accessFor(r)
	batch := store.batchStatus(id, access)
	if !validHexID(id) || len(batch.Runs) == 0 {
		http.NotFound(w, r)
		return
	}
	sources, files, problem := store.batchCandidates(batch)
	if problem != "" {
		http.Error(w, problem, http.StatusConflict)
		return
	}
	objectives := store.graphs.objectives
	// ponytail: check-then-insert; two simultaneous admissions of one batch can both pass. Hold one lock across both
	// if admission ever becomes automatic.
	if existing := objectives.admittingTask(sources); existing != "" {
		http.Error(w, "this batch is already admitted: task "+existing+" admits one of its runs", http.StatusConflict)
		return
	}
	parentID, err := newHexID()
	if err != nil {
		http.Error(w, "could not create an objective id", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	parent := objective{ID: parentID, Title: fmt.Sprintf("Issue batch %s: %d issues", id[:8], len(sources)),
		Description: "Governed delivery of issue batch " + id + ": each issue's finished candidate is admitted for " +
			"independent review, integration, verification and merge.", ProductID: strings.ToLower(input.ProductID),
		Status: "in_progress", Kind: kindObjective, Revision: 1, CreatedAt: now, UpdatedAt: now, CreatedBy: access.user}
	if _, status, err := objectives.insert(access, parent); err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	tasks := make([]admittedTask, 0, len(sources))
	for index, source := range sources {
		dependencies := []string{}
		for earlier := range index {
			if overlaps(files[index], files[earlier]) {
				dependencies = append(dependencies, tasks[earlier].TaskID)
			}
		}
		// The nearest overlapping issues are kept; earlier ones are reached through them.
		dependencies = dependencies[max(0, len(dependencies)-maxDependencies):]
		taskID, err := newHexID()
		if err != nil {
			http.Error(w, fmt.Sprintf("could not create a task id; %d tasks were created under %s", index, parent.ID),
				http.StatusInternalServerError)
			return
		}
		owner, repository, _ := githubRepositoryParts(source.Repository)
		item := objective{ID: taskID, Title: truncateUTF8(fmt.Sprintf("#%d %s", source.IssueNumber, source.IssueTitle), 200),
			Description: truncateUTF8(source.Prompt, 5000), ProductID: parent.ProductID, Status: "in_progress",
			Kind: kindTask, ParentID: parent.ID, Revision: 1, CreatedAt: now, UpdatedAt: now, CreatedBy: access.user,
			DependsOn: dependencies, AdmittedRun: source.ID,
			GitHubIssue: &gitHubIssueLink{Repository: owner + "/" + repository, Number: source.IssueNumber,
				URL: source.IssueURL, Title: source.IssueTitle, State: "open", SyncedAt: now}}
		if _, status, err := objectives.insert(access, item); err != nil {
			// Tasks created so far stay under the parent, which names the batch, so the admission can be inspected.
			http.Error(w, fmt.Sprintf("issue #%d: %v; %d tasks were created under %s", source.IssueNumber, err, index, parent.ID), status)
			return
		}
		tasks = append(tasks, admittedTask{TaskID: taskID, IssueNumber: source.IssueNumber, RunID: source.ID,
			Candidate: source.CommitSHA, Files: files[index], DependsOn: dependencies})
	}
	writeJSON(w, http.StatusCreated, map[string]any{"objective_id": parent.ID, "tasks": tasks})
}

// batchCandidates returns each batch run, in issue order, with the files its candidate changed. Every run must have
// finished with a commit and a stored diff: without the diff, the conflict risk between issues is unknown.
func (store *agentRunStore) batchCandidates(batch issueBatchStatus) ([]agentRun, [][]string, string) {
	sources := make([]agentRun, 0, len(batch.Runs))
	files := make([][]string, 0, len(batch.Runs))
	for _, entry := range batch.Runs {
		run, exists := store.get(entry.RunID)
		if !exists || run.Status != "succeeded" || !fullGitSHA(run.CommitSHA) {
			return nil, nil, fmt.Sprintf("issue #%d has no finished candidate; admit the batch once every run has finished",
				entry.IssueNumber)
		}
		diff, err := store.readDiff(run)
		if !run.DiffAvailable || err != nil {
			return nil, nil, fmt.Sprintf("issue #%d has no stored diff, so its conflict risk is unknown", entry.IssueNumber)
		}
		changed := []string{}
		// The "diff --git a/X b/Y" header names both sides, so added, deleted and renamed files all count.
		for line := range strings.SplitSeq(diff, "\n") {
			paths, ok := strings.CutPrefix(line, "diff --git a/")
			if !ok {
				continue
			}
			before, after, _ := strings.Cut(paths, " b/")
			for _, file := range []string{before, after} {
				if file != "" && !slices.Contains(changed, file) {
					changed = append(changed, file)
				}
			}
		}
		sources, files = append(sources, run), append(files, changed)
	}
	return sources, files, ""
}

func overlaps(left, right []string) bool {
	return slices.ContainsFunc(left, func(file string) bool { return slices.Contains(right, file) })
}

// admittingTask returns a work item that already admits one of these runs, if any.
func (store *objectiveStore) admittingTask(runs []agentRun) string {
	store.mu.RLock()
	defer store.mu.RUnlock()
	for _, item := range store.items {
		if item.AdmittedRun != "" && slices.ContainsFunc(runs, func(run agentRun) bool { return run.ID == item.AdmittedRun }) {
			return item.ID
		}
	}
	return ""
}
