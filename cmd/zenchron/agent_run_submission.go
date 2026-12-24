package main

import (
	"log"
	"net/http"
)

// answerResubmission handles a submission whose client id already names a run, live or archived (#937): the same
// request gets that run back, so a retry after a lost response queues nothing, and any other request is a conflict.
// want holds the request as submitted. It reports false, writing nothing, for an unused id.
func (store *agentRunStore) answerResubmission(w http.ResponseWriter, access requestAccess, want agentRun) bool {
	store.mu.Lock()
	item, found := store.items[want.ID]
	var err error
	if !found {
		item, found, err = store.archivedLocked(want.ID)
	}
	store.mu.Unlock()
	if err != nil {
		log.Printf("%v", err)
		http.Error(w, "the archived run could not be read", http.StatusInternalServerError)
		return true
	}
	if !found {
		return false
	}
	if want.Prompt == "" { // only an issue run may omit the prompt, and it stored a generated one
		want.Prompt = issuePrompt(want.IssueNumber, item.IssueTitle)
	}
	if item.CreatedBy != access.user || !access.allows(item.Repository) || item.AgentID != want.AgentID ||
		item.ProjectID != want.ProjectID || item.IssueNumber != want.IssueNumber || item.Prompt != want.Prompt {
		http.Error(w, "this id already names a different agent run; submit with a new id", http.StatusConflict)
		return true
	}
	writeJSON(w, http.StatusAccepted, publicAgentRun(item))
	return true
}
