package main

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"strconv"
)

// batchRunID derives the id of a batch's run for one issue, so that a resubmitted batch names the same runs.
func batchRunID(batchID string, issueNumber int) string {
	sum := sha256.Sum256([]byte(batchID + "/" + strconv.Itoa(issueNumber)))
	return hex.EncodeToString(sum[:16])
}

// submittedRun finds the run, live or archived, that a submission's id already names (#937). want holds the request as
// submitted. A run that answers a different request is a conflict; found is false for an unused id.
func (store *agentRunStore) submittedRun(access requestAccess, want agentRun) (item agentRun, found bool, status int, message string) {
	store.mu.Lock()
	item, found = store.items[want.ID]
	var err error
	if !found {
		item, found, err = store.archivedLocked(want.ID)
	}
	store.mu.Unlock()
	if err != nil {
		log.Printf("%v", err)
		return agentRun{}, false, http.StatusInternalServerError, "the archived run could not be read"
	}
	if !found {
		return agentRun{}, false, 0, ""
	}
	if want.Prompt == "" { // only an issue run may omit the prompt, and it stored a generated one
		want.Prompt = issuePrompt(want.IssueNumber, item.IssueTitle)
	}
	if item.CreatedBy != access.user || !access.allows(item.Repository) || item.AgentID != want.AgentID ||
		item.ProjectID != want.ProjectID || item.IssueNumber != want.IssueNumber || item.Prompt != want.Prompt {
		return agentRun{}, false, http.StatusConflict, "this id already names a different agent run; submit with a new id"
	}
	return item, true, 0, ""
}

// answerResubmission returns the run a repeated submission already queued, marked replayed, so a retry after a lost
// response queues nothing and is not mistaken for new work. It reports false, writing nothing, for an unused id.
func (store *agentRunStore) answerResubmission(w http.ResponseWriter, access requestAccess, want agentRun) bool {
	item, found, status, message := store.submittedRun(access, want)
	switch {
	case status != 0:
		http.Error(w, message, status)
	case found:
		writeJSON(w, http.StatusAccepted, struct {
			agentRun
			Replayed bool `json:"replayed"` // response only: never part of the stored run
		}{publicAgentRun(item), true})
	default:
		return false
	}
	return true
}

// answerBatchResubmission is answerResubmission for an issue batch: only the same set of issues gets the batch back. A
// batch is stored whole or not at all, so any other overlap is a conflict. The caller holds store.batches.
func (store *agentRunStore) answerBatchResubmission(w http.ResponseWriter, access requestAccess, batchID string, wants []agentRun) bool {
	found := 0
	for _, want := range wants {
		_, exists, status, message := store.submittedRun(access, want)
		if status != 0 {
			http.Error(w, message, status)
			return true
		}
		if exists {
			found++
		}
	}
	// Every run stored under this batch id, including any the request does not name.
	store.mu.Lock()
	runs, err := store.batchRunsLocked(batchID)
	store.mu.Unlock()
	switch {
	case err != nil:
		log.Printf("%v", err)
		http.Error(w, "the archived run could not be read", http.StatusInternalServerError)
	case found == 0 && len(runs) == 0:
		return false
	case found != len(wants) || len(runs) != len(wants):
		http.Error(w, "this id already names a different issue batch; submit with a new id", http.StatusConflict)
	default:
		store.writeBatch(w, batchID, access, true)
	}
	return true
}
