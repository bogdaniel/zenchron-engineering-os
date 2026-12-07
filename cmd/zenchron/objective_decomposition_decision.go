package main

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"
)

// waitForDecision records a valid decision request on the pass, or fails the pass with the reason (#625).
func (pass *decompositionPass) waitForDecision(question string, options []string) {
	decision, problem := newRunDecision(question, options)
	if problem != "" {
		pass.Status, pass.Problems = "failed", []string{problem}
		return
	}
	pass.Status, pass.Decision = decisionWaiting, decision
}

// resolveDecompositionDecision records a person's answer to a waiting decomposition pass and starts a new pass, on
// the same agent and checkout, with the question and answer in its prompt. No delegate may answer it.
func (store *objectiveStore) resolveDecompositionDecision(w http.ResponseWriter, r *http.Request) {
	resolution, ok := decodePersonResolution(w, r)
	if !ok {
		return
	}
	access := accessFor(r)
	item, exists := store.get(strings.ToLower(r.PathValue("id")))
	if !exists || !store.visible(access, item) {
		http.NotFound(w, r)
		return
	}
	index := slices.IndexFunc(item.Decompositions, func(pass decompositionPass) bool { return pass.RunID == r.PathValue("run") })
	if index < 0 || item.Decompositions[index].Decision == nil {
		http.Error(w, "decision request not found", http.StatusNotFound)
		return
	}
	waiting := item.Decompositions[index]
	by := cmp.Or(access.user, "local")
	replay, code, message := waiting.Decision.answerOutcome(waiting.Status, by, resolution)
	if replay {
		writeJSON(w, http.StatusOK, item)
		return
	}
	if code != 0 {
		http.Error(w, message, code)
		return
	}
	run, exists := store.runs.get(waiting.RunID)
	if !exists {
		http.Error(w, "the waiting pass's run no longer exists; request a new decomposition", http.StatusConflict)
		return
	}
	waiting.Decision = waiting.Decision.answered(resolution, by, time.Now().UTC())
	store.startDecomposition(w, r, item, "", run.AgentID, run.ProjectID, waiting.WorkflowID, &waiting)
}
