package main

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// saveProposal records a person's proposal (POST) or a change to one (PATCH): edit, reject, or merge.
// Splitting is a new proposal for some requirements plus an edit that removes them from the original.
func (store *storyStore) saveProposal(w http.ResponseWriter, r *http.Request) {
	var change proposalChange
	if !decodeJSONBody(w, r, &change) {
		return
	}
	visible, ok := store.visibleStory(w, r, true)
	if !ok {
		return
	}
	proposalID := strings.ToLower(r.PathValue("proposal"))
	if proposalID != "" && (change.AsDelegate != "" || r.URL.Query().Has("as_delegate")) {
		http.Error(w, "as_delegate applies only when creating a proposal", http.StatusBadRequest)
		return
	}
	delegate, ok := store.products.delegateActor(w, r, change.AsDelegate, visible.ProductID)
	if !ok {
		return
	}
	by := cmp.Or(delegate, accessFor(r).user, "local")
	store.mu.Lock()
	defer store.mu.Unlock()
	item := store.items[strings.ToLower(r.PathValue("id"))]
	if !store.writableLocked(w, r, item.ProductID) {
		return
	}
	previous := item
	item.Proposals = slices.Clone(item.Proposals)
	// A pending approval is finished before any change, so nothing can alter a proposal after it was approved.
	store.recoverApprovalsLocked(&item)
	if proposalID == "" {
		proposal := objectiveProposal{Kind: kindObjective, ProposedBy: by}
		if change.Title != nil {
			proposal.Title = *change.Title
		}
		if change.Description != nil {
			proposal.Description = *change.Description
		}
		if change.Kind != nil {
			proposal.Kind = *change.Kind
		}
		if change.RequirementIDs != nil {
			proposal.RequirementIDs = slices.Clone(*change.RequirementIDs)
		}
		if err := item.addProposal(proposal); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	} else if status, err := item.changeProposal(proposalID, by, change); err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	store.commitLocked(w, previous, item, http.StatusOK)
}

// commitLocked persists the changed story or restores the previous one. The caller holds store.mu.
func (store *storyStore) commitLocked(w http.ResponseWriter, previous, item story, status int) {
	item.UpdatedAt = time.Now().UTC()
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		store.items[item.ID] = previous
		http.Error(w, "could not persist the story", http.StatusInternalServerError)
		return
	}
	writeJSON(w, status, item)
}

// approveProposal creates the proposed Objective or Task in the story's product, pinned to the requirement
// revisions it delivers. The work item reuses the proposal ID, so a retry after a failed story write finds the
// item it already created instead of creating a duplicate.
func (store *storyStore) approveProposal(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ExpectedRevision int    `json:"expected_revision"`
		ParentID         string `json:"parent_id"`
		// ObjectiveID adds the proposal's requirements to this existing work item instead of creating one (#623).
		ObjectiveID string `json:"objective_id"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if _, ok := store.visibleStory(w, r, true); !ok {
		return
	}
	access := accessFor(r)
	by := cmp.Or(access.user, "local")
	store.mu.Lock()
	defer store.mu.Unlock()
	item := store.items[strings.ToLower(r.PathValue("id"))]
	if !store.writableLocked(w, r, item.ProductID) {
		return
	}
	previous := item
	item.Proposals = slices.Clone(item.Proposals)
	store.recoverApprovalsLocked(&item)
	index := slices.IndexFunc(item.Proposals, func(existing objectiveProposal) bool {
		return existing.ID == strings.ToLower(r.PathValue("proposal"))
	})
	if index < 0 {
		http.NotFound(w, r)
		return
	}
	proposal := item.Proposals[index]
	if proposal.Status != proposalProposed || proposal.Revision != input.ExpectedRevision {
		http.Error(w, "the proposal is no longer the proposed revision you reviewed; reload and retry", http.StatusConflict)
		return
	}
	if err := item.checkProposal(proposal); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if unsettled := item.pendingRequirement(proposal.RequirementIDs); unsettled != "" {
		http.Error(w, "requirement "+unsettled+" has a proposed or conflicting revision that is not in force; confirm or "+
			"reject it before approving this proposal", http.StatusConflict)
		return
	}
	if stale := item.changedSince(proposal.RequirementIDs, proposal.RequirementRevisions); stale != "" {
		http.Error(w, "requirement "+stale+" changed after this proposal was made; edit or re-propose it so the change is reviewed", http.StatusConflict)
		return
	}
	var dependsOn []string
	for _, id := range proposal.After {
		before := item.Proposals[slices.IndexFunc(item.Proposals, func(other objectiveProposal) bool { return other.ID == id })]
		if before.Status != proposalApproved || before.ObjectiveID == "" {
			http.Error(w, "approve "+strconv.Quote(before.Title)+" first: this proposal is ordered after it", http.StatusConflict)
			return
		}
		dependsOn = append(dependsOn, before.ObjectiveID)
	}
	work := item.workItemFor(proposal, by, input.ParentID)
	work.DependsOn = dependsOn
	insert := store.objectives.insert
	if target := strings.ToLower(strings.TrimSpace(input.ObjectiveID)); target != "" {
		if input.ParentID != "" || len(dependsOn) > 0 {
			http.Error(w, "a proposal added to an existing work item takes neither a parent nor an order", http.StatusBadRequest)
			return
		}
		receipt := contributionReceipt{StoryID: item.ID, ProposalID: proposal.ID, Revision: proposal.Revision, By: by}
		insert = func(access requestAccess, work objective) (objective, int, error) {
			return store.objectives.contribute(access, target, proposal.Kind, item.ProductID, receipt, work.RequirementRefs)
		}
	}
	created, status, err := insert(access, work)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	proposal.Status, proposal.DecidedBy, proposal.ObjectiveID = proposalApproved, by, created.ID
	proposal.Revision++
	proposal.UpdatedAt = time.Now().UTC()
	item.Proposals[index] = proposal
	store.commitLocked(w, previous, item, http.StatusCreated)
}

// workItemFor is the Objective or Task an approved proposal creates.
func (item story) workItemFor(proposal objectiveProposal, by, parentID string) objective {
	now := time.Now().UTC()
	refs := make([]requirementRef, 0, len(proposal.RequirementIDs))
	for _, id := range proposal.RequirementIDs {
		refs = append(refs, requirementRef{StoryID: item.ID, RequirementID: id, Revision: proposal.RequirementRevisions[id]})
	}
	return objective{ID: proposal.ID, Title: proposal.Title, Description: proposal.Description, ProductID: item.ProductID,
		Owner: by, Status: "in_progress", CreatedAt: now, UpdatedAt: now, CreatedBy: by, Kind: proposal.Kind,
		ParentID: strings.ToLower(parentID), Revision: 1, RequirementRefs: refs,
		Proposal: &proposalReceipt{StoryID: item.ID, Revision: proposal.Revision}}
}

// recoverApprovalsLocked finishes approvals whose work item was written but whose story write then failed. A created
// item carries the proposal's ID and a receipt of the story and the exact proposal revision approved; an item the
// proposal was added to carries a contribution receipt naming them. Only a proposal still at that revision is marked
// approved, attributed to whoever approved it. The caller holds store.mu; it only
// reads the objective store, keeping the stories-then-objectives lock order.
func (store *storyStore) recoverApprovalsLocked(item *story) bool {
	if store.objectives == nil {
		return false
	}
	recovered := false
	for index, proposal := range item.Proposals {
		if proposal.Status != proposalProposed {
			continue
		}
		objectiveID, decidedBy := "", ""
		if created, exists := store.objectives.get(proposal.ID); exists && created.Proposal != nil &&
			created.Proposal.StoryID == item.ID && created.Proposal.Revision == proposal.Revision {
			objectiveID, decidedBy = created.ID, created.CreatedBy
		} else if target, by, found := store.objectives.contributionTo(item.ID, proposal.ID, proposal.Revision); found {
			objectiveID, decidedBy = target, by
		} else {
			continue
		}
		proposal.Status, proposal.ObjectiveID, proposal.DecidedBy = proposalApproved, objectiveID, decidedBy
		proposal.Revision++
		proposal.UpdatedAt = time.Now().UTC()
		item.Proposals[index] = proposal
		recovered = true
	}
	return recovered
}
