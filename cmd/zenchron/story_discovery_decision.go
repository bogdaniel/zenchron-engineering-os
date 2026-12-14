package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

const discoveryDecisionEntryPrefix = "Discovery question: "

// discoveryDecisionEntryOverflow returns the count of trailing discovery decision entries that older
// builds could append past maxStoryEntries (#958). Accepting only those entries on load recovers existing
// 1,001-entry snapshots without losing earlier conversations or the decision, while still rejecting other overflows.
func discoveryDecisionEntryOverflow(item story) int {
	if len(item.Entries) <= maxStoryEntries {
		return 0
	}
	decided := 0
	for _, pass := range item.Discoveries {
		if pass.Status == decisionDecided && pass.Decision != nil {
			decided++
		}
	}
	overflow := len(item.Entries) - maxStoryEntries
	if overflow > decided {
		return 0
	}
	for _, entry := range item.Entries[maxStoryEntries:] {
		if entry.Kind != "decision" || entry.RepliesTo != "" || !strings.HasPrefix(entry.Text, discoveryDecisionEntryPrefix) {
			return 0
		}
	}
	return overflow
}

// waitForDecision records a valid decision request on the pass, or fails the pass with the reason.
func (pass *storyDiscovery) waitForDecision(question string, options []string) {
	decision, problem := newRunDecision(question, options)
	if problem != "" {
		pass.Status, pass.Problems = "failed", []string{problem}
		return
	}
	pass.Status, pass.Decision = decisionWaiting, decision
}

// resumedDecisionContext states the decision a resumed pass continues from, or "" for a first pass.
func (item story) resumedDecisionContext(pass storyDiscovery) string {
	index := slices.IndexFunc(item.Discoveries, func(earlier storyDiscovery) bool { return earlier.RunID == pass.Resumes })
	if pass.Resumes == "" || index < 0 || item.Discoveries[index].Decision == nil {
		return ""
	}
	return item.Discoveries[index].Decision.resumeContext("discovery")
}

// resolveDiscoveryDecision records a person's answer to a waiting discovery pass as a decision entry and starts a
// new pass with the question and answer in its context. Like a work-graph decision, no delegate may answer it.
func (store *storyStore) resolveDiscoveryDecision(w http.ResponseWriter, r *http.Request) {
	resolution, ok := decodePersonResolution(w, r)
	if !ok {
		return
	}
	if _, ok := store.visibleStory(w, r, true); !ok {
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	item := store.items[strings.ToLower(r.PathValue("id"))]
	if !store.writableLocked(w, r, item.ProductID) {
		return
	}
	access := accessFor(r)
	by := cmp.Or(access.user, "local")
	index := slices.IndexFunc(item.Discoveries, func(pass storyDiscovery) bool { return pass.RunID == r.PathValue("run") })
	if index < 0 || item.Discoveries[index].Decision == nil {
		http.Error(w, "decision request not found", http.StatusNotFound)
		return
	}
	waiting := item.Discoveries[index]
	replay, code, message := waiting.Decision.answerOutcome(waiting.Status, by, resolution)
	if replay {
		writeJSON(w, http.StatusOK, item)
		return
	}
	if code != 0 {
		http.Error(w, message, code)
		return
	}
	if len(item.Entries) >= maxStoryEntries {
		http.Error(w, fmt.Sprintf("a story holds at most %d entries", maxStoryEntries), http.StatusConflict)
		return
	}
	if store.runs == nil {
		http.Error(w, "agent runs are unavailable", http.StatusServiceUnavailable)
		return
	}
	run, _ := store.runs.get(waiting.RunID)
	store.runs.agents.mu.RLock()
	profile, exists := store.runs.agents.items[run.AgentID]
	store.runs.agents.mu.RUnlock()
	project, online := store.runs.registry.onlineProject(run.ProjectID)
	if !exists || !readOnlyCLIProfile(profile) || !online || !access.allows(project.GitRemote) || !access.mayDispatchTo(project.WorkerID) {
		http.Error(w, "the pass's read-only agent and checkout must still be active, online and yours to dispatch to", http.StatusConflict)
		return
	}
	entryID, err := newStoryID()
	if err != nil {
		http.Error(w, "could not create a decision entry id", http.StatusInternalServerError)
		return
	}
	previous := item
	now := time.Now().UTC()
	decision := waiting.Decision.answered(resolution, by, now)
	waiting.Status, waiting.Decision = decisionDecided, decision
	item.Discoveries = slices.Clone(item.Discoveries)
	item.Discoveries[index] = waiting
	item.Entries = append(slices.Clone(item.Entries), storyEntry{ID: entryID, Kind: "decision", Author: by, CreatedAt: now,
		Text: truncateUTF8(discoveryDecisionEntryPrefix+decision.Question+"\nDecision: "+decision.Answer, maxStoryEntry)})
	item.UpdatedAt = now
	store.startDiscoveryLocked(w, r, item, previous, profile, project, storyDiscovery{Resumes: waiting.RunID,
		WorkflowID: waiting.WorkflowID, WorkflowVersion: waiting.WorkflowVersion, Guidance: waiting.Guidance})
}
