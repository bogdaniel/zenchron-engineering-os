package main

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"
)

// approveDecomposition creates the chosen Tasks of a proposed decomposition pass in one action (#627). The approval
// names the pass revision it was shown; it is refused when the pass, the Objective or its children changed since, so
// changed scope is never approved by accident. Repeating an approval that already took effect changes nothing.
func (store *objectiveStore) approveDecomposition(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision   int      `json:"revision"`
		TaskKeys   []string `json:"task_keys"`
		AsDelegate string   `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if strings.TrimSpace(cmp.Or(input.AsDelegate, r.URL.Query().Get("as_delegate"))) != "" || !localOrAuthorizedClient(r) {
		http.Error(w, "approving decomposed Tasks is a local or signed-in person's decision, never a delegate's",
			http.StatusForbidden)
		return
	}
	if input.Revision <= 0 || len(input.TaskKeys) == 0 || len(input.TaskKeys) > maxDecompositionTasks {
		http.Error(w, "an approval names the pass revision it was shown and 1 to 20 task_keys", http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.get(id)
	if !exists || !store.visible(access, item) {
		http.NotFound(w, r)
		return
	}
	index := slices.IndexFunc(item.Decompositions, func(pass decompositionPass) bool { return pass.RunID == r.PathValue("run") })
	if index < 0 {
		http.NotFound(w, r)
		return
	}
	// The run and the reused issues are read before the objective lock, as admission does.
	run, known := store.runs.get(item.Decompositions[index].RunID)
	if !known {
		http.Error(w, "the decomposition run is no longer available", http.StatusConflict)
		return
	}
	if !access.allows(run.Repository) {
		http.Error(w, "the decomposition run's repository is not yours", http.StatusForbidden)
		return
	}
	issues := store.readReusedIssues(run)
	status, message := store.approveTasks(id, run, issues, input.Revision, input.TaskKeys, cmp.Or(access.user, "local"))
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	updated, _ := store.get(id)
	writeJSON(w, http.StatusOK, updated)
}

// approveTasks creates the Tasks of keys from the pass of run, recording approver, or reports why it may not.
func (store *objectiveStore) approveTasks(id string, run agentRun, issues map[int]gitHubIssue, revision int,
	keys []string, approver string) (int, string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	item := store.items[id]
	index := slices.IndexFunc(item.Decompositions, func(pass decompositionPass) bool { return pass.RunID == run.ID })
	if index < 0 || item.Decompositions[index].Result == nil {
		return http.StatusConflict, "only a proposed decomposition pass can be approved"
	}
	pass := item.Decompositions[index]
	approved := map[string]string{}
	for _, task := range pass.Tasks {
		if task.ID != "" {
			approved[task.Key] = task.ID
		}
	}
	// Keys approved earlier are no-ops, so a retried or overlapping batch creates only what is still pending.
	pending := slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return approved[key] != "" })
	if len(pending) == 0 {
		return 0, ""
	}
	if pass.Status != "proposed" {
		return http.StatusConflict, "only a proposed decomposition pass can be approved"
	}
	shown := slices.Clone(pass.ChildIDs)
	for _, taskID := range approved {
		shown = append(shown, taskID)
	}
	slices.Sort(shown)
	switch {
	case revision != pass.Revision:
		return http.StatusConflict, "the decomposition changed since it was shown; review it again"
	case item.Revision != pass.ObjectiveRevision:
		return http.StatusConflict, "the Objective changed after this decomposition was proposed; request a new pass"
	case !slices.Equal(shown, childIDs(store.items, item.ID)):
		return http.StatusConflict, "the Objective's Tasks changed after this decomposition was proposed; request a new pass"
	}
	chosen := decompositionResult{}
	for _, task := range pass.Result.Tasks {
		if slices.Contains(pending, task.Key) && approved[task.Key] == "" {
			chosen.Tasks = append(chosen.Tasks, task)
		}
	}
	if len(chosen.Tasks) != len(pending) {
		return http.StatusConflict, "task_keys must name distinct proposed Tasks of this pass that are not approved yet"
	}
	batch, created, tasks, err := store.buildBacklogLocked(item, chosen, run, issues, approved)
	if err != nil {
		return http.StatusConflict, "the chosen Tasks cannot be created: " + err.Error()
	}
	now := time.Now().UTC()
	pass.Tasks = slices.Clone(pass.Tasks)
	for _, made := range tasks {
		index := slices.IndexFunc(pass.Tasks, func(task decomposedTask) bool { return task.Key == made.Key })
		pass.Tasks[index].ID, pass.Tasks[index].ApprovedBy, pass.Tasks[index].ApprovedAt = made.ID, approver, &now
	}
	pass.Created = append(slices.Clone(pass.Created), created...)
	pass.Revision++
	if !slices.ContainsFunc(pass.Tasks, func(task decomposedTask) bool { return task.ID == "" }) {
		pass.Status = "approved"
	}
	item.Decompositions = slices.Clone(item.Decompositions)
	item.Decompositions[index] = pass
	batch[id] = item
	previous := store.items
	store.items = batch
	// New Tasks reopen a completed Objective and clear acceptance above them (#624).
	store.invalidateAncestorsLocked(item.ID)
	if err := store.persistLocked(); err != nil {
		store.items = previous
		return http.StatusInternalServerError, "could not persist the approval"
	}
	return 0, ""
}
