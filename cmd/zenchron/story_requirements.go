package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// requestDiscovery queues one read-only agent run over the story on a checkout of the story's product (#622).
func (store *storyStore) requestDiscovery(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AgentID    string `json:"agent_id"`
		ProjectID  string `json:"project_id"`
		WorkflowID string `json:"workflow_id"`
		AsDelegate string `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	item, ok := store.visibleStory(w, r, true)
	if !ok {
		return
	}
	delegate, ok := store.products.delegateActor(w, r, input.AsDelegate, item.ProductID)
	if !ok {
		return
	}
	guidance, version, err := scopedGuidance(store.products.workflows, strings.TrimSpace(input.WorkflowID), scopeDiscovery)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	linked, _ := store.products.get(item.ProductID)
	project, online := store.runs.registry.onlineProject(strings.ToLower(input.ProjectID))
	if !online || !slices.Contains(linked.RepositoryIDs, project.ID) || !access.allows(project.GitRemote) ||
		!access.mayDispatchTo(project.WorkerID) {
		http.Error(w, "project_id must be an online checkout of this product's repositories that you may dispatch to", http.StatusConflict)
		return
	}
	store.runs.agents.mu.RLock()
	profile, exists := store.runs.agents.items[strings.ToLower(input.AgentID)]
	store.runs.agents.mu.RUnlock()
	if !exists || !readOnlyCLIProfile(profile) {
		http.Error(w, "agent_id must name an active, read-only Codex or Claude Code profile", http.StatusConflict)
		return
	}
	// The story lock is held from queueing to persistence, so a worker claiming the run waits for the
	// discovery record before its context is built.
	store.mu.Lock()
	defer store.mu.Unlock()
	item = store.items[item.ID]
	if !store.writableLocked(w, r, item.ProductID) {
		return
	}
	if slices.ContainsFunc(item.Discoveries, func(pass storyDiscovery) bool {
		return pass.Status == "running" || pass.Status == decisionWaiting
	}) {
		http.Error(w, "a discovery pass is already running or waiting for a decision on this story", http.StatusConflict)
		return
	}
	store.startDiscoveryLocked(w, r, item, item, profile, project, storyDiscovery{
		WorkflowID: strings.TrimSpace(input.WorkflowID), WorkflowVersion: version, Guidance: guidance, RequestedBy: delegate})
}

// startDiscoveryLocked queues a discovery run over item and records pass (its workflow fields, and RequestedBy when a
// delegate requests it, set by the caller) on it; previous is the stored story restored when persisting fails. The caller holds store.mu.
func (store *storyStore) startDiscoveryLocked(w http.ResponseWriter, r *http.Request, item, previous story,
	profile agentProfile, project projectRecord, pass storyDiscovery) {
	access := accessFor(r)
	run, status, message := store.runs.enqueue(agentRun{AgentID: profile.ID, AgentName: profile.Name, ProjectID: project.ID,
		ProjectName: project.Name, Repository: project.GitRemote, BaseBranch: project.Branch, WorkerID: project.WorkerID,
		WorkerName: project.WorkerName, Provider: profile.Provider, Profile: &profile, CreatedBy: access.user,
		Prompt: discoveryTask + item.Title})
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	pass.RunID, pass.AgentName, pass.EntryCount, pass.RequirementRevisions = run.ID, profile.Name, len(item.Entries), item.requirementRevisions()
	pass.RequestedBy, pass.CreatedAt, pass.Status = cmp.Or(pass.RequestedBy, access.user, "local"), time.Now().UTC(), "running"
	item.Discoveries = append(slices.Clone(item.Discoveries), pass)
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		store.items[item.ID] = previous
		if _, status, message := store.runs.cancelRun(run.ID); status != 0 {
			http.Error(w, "could not persist the discovery pass or cancel its run: "+message, http.StatusInternalServerError)
			return
		}
		http.Error(w, "could not persist the discovery pass", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

// admitDiscoveriesLocked records the results of ended discovery runs, once each. The caller holds store.mu.
// It reports whether anything changed so the caller persists.
func (store *storyStore) admitDiscoveriesLocked(item *story) bool {
	changed := false
	for index := range item.Discoveries {
		pass := &item.Discoveries[index]
		if pass.Status != "running" || store.runs == nil {
			continue
		}
		run, exists := store.runs.get(pass.RunID)
		if exists && activeRun(run) {
			continue
		}
		changed = true
		result, err := parseUnitResult(run.Result)
		switch {
		case !exists || run.Status != "succeeded":
			pass.Status, pass.Problems = "failed", []string{"The discovery run did not finish: " + cmp.Or(run.Error, run.Status, "it no longer exists")}
		case err == nil && result.Discovery == nil && result.DecisionRequest != nil:
			pass.waitForDecision(result.DecisionRequest.Question, result.DecisionRequest.Options)
		case err != nil || result.Discovery == nil:
			pass.Status, pass.Problems = "failed", []string{"The agent reported no discovery result: " + cmp.Or(errorText(err), "the result carried none")}
		default:
			_, received := store.discoveryInput(*item, *pass)
			pass.Status, pass.Problems = "admitted", append(item.admitDiscovery(*result.Discovery, run, *pass, received),
				item.admitSuggestions(result.Discovery.Objectives, run, *pass)...)
		}
	}
	return changed
}

// admitDiscovery adds the valid proposals of one result and returns why any were dropped. Questions become
// question entries authored by the agent; they never replace client statements.
func (item *story) admitDiscovery(result discoveryResult, run agentRun, pass storyDiscovery, received []storyEntry) []string {
	var problems []string
	// Sources must come from the entries the run actually received: not entries appended while it ran, nor entries
	// left out because the context limit was reached.
	entries := story{Entries: received}.entryKinds()
	now := time.Now().UTC()
	for _, proposed := range result.Requirements {
		criteria := slices.Clone(proposed.AcceptanceCriteria)
		// #632: a repeated pass must not restate requirements the story already holds; a refinement is a new wording.
		if existing, repeated := item.liveRequirementStating(proposed.Statement); repeated {
			problems = append(problems, fmt.Sprintf("Dropped %q: it repeats requirement %s", truncateUTF8(proposed.Statement, 80), existing))
			continue
		}
		if proposed.Revises != "" {
			if err := item.reviseRequirement(proposed, run, pass, entries, now); err != nil {
				problems = append(problems, fmt.Sprintf("Dropped revision %q: %s", truncateUTF8(proposed.Statement, 80), err))
			}
			continue
		}
		if err := cmp.Or(checkRequirementText(proposed.Statement, criteria), checkRequirementSources(proposed.Sources, entries)); err != nil ||
			!validRequirementKind(proposed.Kind) || len(item.Requirements) >= maxStoryRequirements {
			problems = append(problems, fmt.Sprintf("Dropped %q: %s", truncateUTF8(proposed.Statement, 80),
				cmp.Or(errorText(err), "invalid kind or the story's requirement limit was reached")))
			continue
		}
		id, err := newStoryID()
		if err != nil {
			problems = append(problems, "Could not create a requirement id.")
			continue
		}
		status := requirementProposed
		if proposed.Conflict {
			status = requirementConflicting
		}
		item.Requirements = append(item.Requirements, requirement{ID: id, Kind: proposed.Kind,
			Sources: slices.Clone(proposed.Sources), DiscoveryRunID: run.ID, Revisions: []requirementRevision{{Revision: 1,
				Statement: strings.TrimSpace(proposed.Statement), AcceptanceCriteria: criteria, Status: status,
				By: "agent:" + run.AgentName, At: now}}})
	}
	for _, question := range result.Questions {
		id, err := newStoryID()
		entry := storyEntry{ID: id, Kind: "question", Text: strings.TrimSpace(question), Author: "agent:" + run.AgentName, CreatedAt: now}
		if err != nil || validStoryEntry(entry, item.entryKinds()) != nil || len(item.Entries) >= maxStoryEntries {
			problems = append(problems, fmt.Sprintf("Dropped question %q.", truncateUTF8(question, 80)))
			continue
		}
		item.Entries = append(item.Entries, entry)
	}
	return problems
}

// reviseRequirement appends one agent-proposed revision to the requirement with id, leaving its earlier revisions
// untouched: a confirmed revision stays the confirmed record until a person confirms the new one. The requirement must
// be one the pass was shown, unchanged since then, so a person's edit made while the run worked is never overtaken.
func (item *story) reviseRequirement(proposed proposedRequirement, run agentRun, pass storyDiscovery,
	entries map[string]string, now time.Time) error {
	id, criteria := proposed.Revises, slices.Clone(proposed.AcceptanceCriteria)
	index := slices.IndexFunc(item.Requirements, func(existing requirement) bool { return existing.ID == id })
	if index < 0 {
		return fmt.Errorf("it revises unknown requirement %q", truncateUTF8(id, 40))
	}
	target := item.Requirements[index]
	if pinned, shown := pass.RequirementRevisions[id]; !shown || pinned != len(target.Revisions) {
		return fmt.Errorf("requirement %s changed since the pass read it", id)
	}
	if err := cmp.Or(checkRequirementText(proposed.Statement, criteria), checkRequirementSources(proposed.Sources, entries)); err != nil {
		return err
	}
	status := requirementProposed
	if proposed.Conflict {
		status = requirementConflicting
	}
	for _, source := range proposed.Sources {
		if !slices.Contains(target.Sources, source) {
			target.Sources = append(slices.Clone(target.Sources), source)
		}
	}
	target.Revisions = append(slices.Clone(target.Revisions), requirementRevision{Revision: len(target.Revisions) + 1,
		Statement: strings.TrimSpace(proposed.Statement), AcceptanceCriteria: criteria, Status: status, By: "agent:" + run.AgentName, At: now})
	if err := validRequirement(target, entries); err != nil {
		return err
	}
	item.Requirements = slices.Clone(item.Requirements)
	item.Requirements[index] = target
	return nil
}

// saveRequirement records a person's requirement, or a person's revision or decision on an existing one.
func (store *storyStore) saveRequirement(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Kind               string    `json:"kind"`
		Sources            []string  `json:"sources"`
		Statement          *string   `json:"statement"`
		AcceptanceCriteria *[]string `json:"acceptance_criteria"`
		Status             string    `json:"status"`
		ExpectedRevision   int       `json:"expected_revision"`
	}
	if !decodeJSONBody(w, r, &input) {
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
	previous := item
	item.Requirements = slices.Clone(item.Requirements)
	by := cmp.Or(accessFor(r).user, "local")
	requirementID := strings.ToLower(r.PathValue("requirement"))
	if status, message := item.applyRequirement(requirementID, by, input.Kind, input.Sources, input.Statement,
		input.AcceptanceCriteria, input.Status, input.ExpectedRevision); status != 0 {
		http.Error(w, message, status)
		return
	}
	item.UpdatedAt = time.Now().UTC()
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		store.items[item.ID] = previous
		http.Error(w, "could not persist the requirement", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// applyRequirement creates (requirementID empty) or revises a requirement on the story copy.
func (item *story) applyRequirement(requirementID, by, kind string, sources []string, statement *string,
	criteria *[]string, status string, expected int) (int, string) {
	now := time.Now().UTC()
	if requirementID == "" {
		if statement == nil || !validRequirementKind(kind) || len(item.Requirements) >= maxStoryRequirements {
			return http.StatusBadRequest, "a new requirement needs kind functional or non_functional and a statement"
		}
		id, err := newStoryID()
		if err != nil {
			return http.StatusInternalServerError, "could not create a requirement id"
		}
		created := requirement{ID: id, Kind: kind, Sources: sources, Revisions: []requirementRevision{{Revision: 1,
			Statement: strings.TrimSpace(*statement), AcceptanceCriteria: nonNilStrings(criteria),
			Status: cmp.Or(status, requirementProposed), By: by, At: now}}}
		if err := validRequirement(created, item.entryKinds()); err != nil {
			return http.StatusBadRequest, err.Error()
		}
		item.Requirements = append(item.Requirements, created)
		return 0, ""
	}
	index := slices.IndexFunc(item.Requirements, func(existing requirement) bool { return existing.ID == requirementID })
	if index < 0 {
		return http.StatusNotFound, "requirement not found"
	}
	target := item.Requirements[index]
	if expected != len(target.Revisions) {
		return http.StatusConflict, "the requirement changed since it was read; reload and retry"
	}
	next := target.current()
	next.Revision, next.By, next.At = next.Revision+1, by, now
	if statement != nil {
		next.Statement = strings.TrimSpace(*statement)
	}
	if criteria != nil {
		next.AcceptanceCriteria = *criteria
	}
	next.Status = cmp.Or(status, next.Status)
	target.Revisions = append(slices.Clone(target.Revisions), next)
	if err := validRequirement(target, item.entryKinds()); err != nil {
		return http.StatusBadRequest, err.Error()
	}
	item.Requirements[index] = target
	return 0, ""
}

func nonNilStrings(values *[]string) []string {
	if values == nil || *values == nil {
		return []string{}
	}
	return *values
}

// liveRequirementStating returns the id of a requirement that is not rejected and whose current statement matches
// statement, ignoring case, spacing and a trailing full stop.
func (item story) liveRequirementStating(statement string) (string, bool) {
	normalize := func(text string) string {
		return strings.TrimSuffix(strings.Join(strings.Fields(strings.ToLower(text)), " "), ".")
	}
	wanted := normalize(statement)
	for _, existing := range item.Requirements {
		if current := existing.current(); current.Status != requirementRejected && normalize(current.Statement) == wanted {
			return existing.ID, true
		}
	}
	return "", false
}
