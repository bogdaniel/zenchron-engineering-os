package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// specificationPath is where an Objective's approved specification is written in its repository.
func specificationPath(id string) string { return "docs/specs/" + id + ".md" }

// specification renders the publishable specification of an Objective: its title and description, and the confirmed
// requirement statements and acceptance criteria at the revisions refs pin: those the Objective, or the ancestor it
// delivers for, was approved against. Conversations, attachments and other discovery material are never included.
func (store *objectiveStore) specification(item objective, refs []requirementRef) (string, error) {
	var spec strings.Builder
	fmt.Fprintf(&spec, "# %s\n\n<!-- zenchron:objective %s revision %d -->\n\n%s\n", item.Title, item.ID, item.Revision,
		cmp.Or(strings.TrimSpace(item.Description), "_No description._"))
	stories := store.products.stories
	if len(refs) > 0 && stories == nil {
		return "", fmt.Errorf("requirements are unavailable")
	}
	if len(refs) > 0 {
		spec.WriteString("\n## Requirements\n")
		stories.mu.Lock()
		defer stories.mu.Unlock()
	}
	for _, ref := range refs {
		source, exists := stories.items[ref.StoryID]
		if !exists {
			return "", fmt.Errorf("a delivered requirement's story is missing")
		}
		requirement, found := source.requirementByID(ref.RequirementID)
		if !found || ref.Revision < 1 || ref.Revision > len(requirement.Revisions) ||
			requirement.Revisions[ref.Revision-1].Status != requirementConfirmed {
			return "", fmt.Errorf("a delivered requirement is not confirmed at the approved revision")
		}
		revision := requirement.Revisions[ref.Revision-1]
		fmt.Fprintf(&spec, "\n- %s _(requirement %s, revision %d)_\n", revision.Statement, requirement.ID[:8], revision.Revision)
		for _, criterion := range revision.AcceptanceCriteria {
			fmt.Fprintf(&spec, "  - Acceptance: %s\n", criterion)
		}
	}
	return spec.String(), nil
}

// requirementChanges tells a planning agent which delivered requirements changed after the Objective's approval: a
// newer confirmed revision now in force, a pending revision that is not in force and must not be planned, or approved
// wording that is no longer agreed because a person rejected or reopened it (#631).
// It is empty when nothing changed. specification has already checked every ref.
func (store *objectiveStore) requirementChanges(refs []requirementRef) string {
	stories := store.products.stories
	if stories == nil {
		return ""
	}
	stories.mu.Lock()
	defer stories.mu.Unlock()
	var notes strings.Builder
	for _, ref := range refs {
		requirement, found := stories.items[ref.StoryID].requirementByID(ref.RequirementID)
		if !found {
			continue
		}
		agreed, latest := requirement.effective(), requirement.current()
		if agreed.Status != requirementConfirmed {
			fmt.Fprintf(&notes, "- Requirement %s: the wording this Objective was approved against (revision %d) is no longer "+
				"agreed; revision %d (%s by %s) is in force. Do not plan for the approved wording.\n",
				requirement.ID[:8], ref.Revision, agreed.Revision, agreed.Status, agreed.By)
			continue
		}
		if agreed.Revision != ref.Revision {
			fmt.Fprintf(&notes, "- Requirement %s: revision %d is confirmed and in force; this Objective was approved against "+
				"revision %d. In force: %s\n", requirement.ID[:8], agreed.Revision, ref.Revision, agreed.Statement)
		}
		if latest.Revision != agreed.Revision && latest.Status != requirementRejected {
			fmt.Fprintf(&notes, "- Requirement %s: revision %d (%s by %s) is pending and NOT in force; do not plan for it: %s\n",
				requirement.ID[:8], latest.Revision, latest.Status, latest.By, latest.Statement)
		}
	}
	if notes.Len() == 0 {
		return ""
	}
	return "\n## Requirement changes since approval\n" + notes.String()
}

// publishSpecification queues an ordinary agent run that writes the Objective's specification to the repository.
// The run's pull request goes through the existing governed review and publication; nothing is published here.
func (store *objectiveStore) publishSpecification(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AgentID   string `json:"agent_id"`
		ProjectID string `json:"project_id"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.get(id)
	if !exists || !store.visible(access, item) {
		http.NotFound(w, r)
		return
	}
	linked, hasProduct := store.products.get(item.ProductID)
	project, online := store.runs.registry.onlineProject(strings.ToLower(input.ProjectID))
	if !hasProduct || !linked.active() || !online || !slices.Contains(linked.RepositoryIDs, project.ID) ||
		!access.allows(project.GitRemote) || !access.mayDispatchTo(project.WorkerID) {
		http.Error(w, "a specification needs an active product and an online checkout of its repositories you may dispatch to", http.StatusConflict)
		return
	}
	store.runs.agents.mu.RLock()
	profile, known := store.runs.agents.items[strings.ToLower(input.AgentID)]
	store.runs.agents.mu.RUnlock()
	if known {
		profile, known = store.runs.agents.activeSnapshot(profile)
	}
	if !known || !slices.Contains(profile.Tools, "code.write") {
		http.Error(w, "agent_id must name an active profile that may write files", http.StatusConflict)
		return
	}
	spec, err := store.specification(item, store.deliveredRefsUnlocked(item))
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	prompt := "Write the file " + specificationPath(item.ID) + " with exactly the content between the markers, creating " +
		"directories as needed. Change no other file.\n-----BEGIN SPECIFICATION-----\n" + spec + "-----END SPECIFICATION-----\n"
	if len(prompt) > maxStoredPrompt {
		http.Error(w, "this specification is too long for one run; split the Objective or shorten its description", http.StatusRequestEntityTooLarge)
		return
	}
	run, status, message := store.runs.enqueue(agentRun{AgentID: profile.ID, AgentName: profile.Name, ProjectID: project.ID,
		ProjectName: project.Name, Repository: project.GitRemote, BaseBranch: project.Branch, WorkerID: project.WorkerID,
		WorkerName: project.WorkerName, Provider: profile.Provider, Profile: &profile, CreatedBy: access.user, Prompt: prompt})
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run_id": run.ID, "path": specificationPath(item.ID),
		"objective_revision": item.Revision})
}
