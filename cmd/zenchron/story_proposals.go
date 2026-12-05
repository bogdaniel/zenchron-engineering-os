package main

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Objective proposal statuses. Approval creates the work item; a merged proposal was folded into another.
const (
	proposalProposed = "proposed"
	proposalApproved = "approved"
	proposalRejected = "rejected"
	proposalMerged   = "merged"

	maxStoryProposals       = 100
	maxProposalRequirements = 50
)

// objectiveProposal is a suggested Objective or Task that delivers confirmed requirements of one story (#623).
type objectiveProposal struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Rationale      string   `json:"rationale"`
	Kind           string   `json:"kind"`
	RequirementIDs []string `json:"requirement_ids"`
	Status         string   `json:"status"`
	// Revision increments on every change; approve and edit require the revision the person reviewed.
	Revision    int       `json:"revision"`
	ProposedBy  string    `json:"proposed_by"`
	DecidedBy   string    `json:"decided_by,omitempty"`
	MergedInto  string    `json:"merged_into,omitempty"`
	ObjectiveID string    `json:"objective_id,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// objectiveSuggestion is how a discovery agent proposes an Objective. It may cite only confirmed requirements.
type objectiveSuggestion struct {
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Rationale    string   `json:"rationale"`
	Kind         string   `json:"kind"`
	Requirements []string `json:"requirements"`
}

func (item story) requirementByID(id string) (requirement, bool) {
	index := slices.IndexFunc(item.Requirements, func(existing requirement) bool { return existing.ID == id })
	if index < 0 {
		return requirement{}, false
	}
	return item.Requirements[index], true
}

// checkProposal validates a proposal's fields against the story's confirmed requirements.
func (item story) checkProposal(proposal objectiveProposal) error {
	if t := strings.TrimSpace(proposal.Title); t == "" || len(t) > 200 || len(proposal.Description) > 5000 || len(proposal.Rationale) > 2000 {
		return fmt.Errorf("a proposal needs a title of at most 200 bytes, a description of 5000 and a rationale of 2000")
	}
	if proposal.Kind != kindObjective && proposal.Kind != kindTask {
		return fmt.Errorf("a proposal is an objective or a task")
	}
	if len(proposal.RequirementIDs) == 0 || len(proposal.RequirementIDs) > maxProposalRequirements {
		return fmt.Errorf("a proposal must deliver 1 to %d requirements", maxProposalRequirements)
	}
	for index, id := range proposal.RequirementIDs {
		found, exists := item.requirementByID(id)
		if !exists || found.current().Status != requirementConfirmed || slices.Contains(proposal.RequirementIDs[:index], id) {
			return fmt.Errorf("requirement %q is not a distinct confirmed requirement of this story", id)
		}
	}
	return nil
}

func newProposalID() (string, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", fmt.Errorf("could not create a proposal id")
	}
	return hex.EncodeToString(id), nil
}

// addProposal appends a validated proposal to the story copy.
func (item *story) addProposal(proposal objectiveProposal) error {
	if len(item.Proposals) >= maxStoryProposals {
		return fmt.Errorf("a story holds at most %d proposals", maxStoryProposals)
	}
	if err := item.checkProposal(proposal); err != nil {
		return err
	}
	id, err := newProposalID()
	if err != nil {
		return err
	}
	proposal.ID, proposal.Status, proposal.Revision, proposal.UpdatedAt = id, proposalProposed, 1, time.Now().UTC()
	proposal.Title = strings.TrimSpace(proposal.Title)
	item.Proposals = append(item.Proposals, proposal)
	return nil
}

// admitSuggestions turns an agent's suggestions into proposals and reports the ones it dropped.
func (item *story) admitSuggestions(suggestions []objectiveSuggestion, run agentRun) []string {
	var problems []string
	for _, suggestion := range suggestions {
		proposal := objectiveProposal{Title: suggestion.Title, Description: suggestion.Description,
			Rationale: suggestion.Rationale, Kind: cmp.Or(suggestion.Kind, kindObjective),
			RequirementIDs: slices.Clone(suggestion.Requirements), ProposedBy: "agent:" + run.AgentName}
		if err := item.addProposal(proposal); err != nil {
			problems = append(problems, fmt.Sprintf("Dropped proposal %q: %s", truncateUTF8(suggestion.Title, 80), err))
		}
	}
	return problems
}

// proposalChange is a person's edit or decision on one proposal.
type proposalChange struct {
	Title            *string   `json:"title"`
	Description      *string   `json:"description"`
	Kind             *string   `json:"kind"`
	RequirementIDs   *[]string `json:"requirement_ids"`
	Status           string    `json:"status"`
	MergedInto       string    `json:"merged_into"`
	ExpectedRevision int       `json:"expected_revision"`
}

// changeProposal edits, rejects or marks a proposal merged. Approved proposals are final.
func (item *story) changeProposal(id, by string, change proposalChange) (int, error) {
	index := slices.IndexFunc(item.Proposals, func(existing objectiveProposal) bool { return existing.ID == id })
	if index < 0 {
		return http.StatusNotFound, fmt.Errorf("proposal not found")
	}
	next := item.Proposals[index]
	if next.Status != proposalProposed {
		return http.StatusConflict, fmt.Errorf("only a proposed proposal can change; this one is %s", next.Status)
	}
	if change.ExpectedRevision != next.Revision {
		return http.StatusConflict, fmt.Errorf("the proposal changed since it was read; reload and retry")
	}
	if change.Title != nil {
		next.Title = strings.TrimSpace(*change.Title)
	}
	if change.Description != nil {
		next.Description = *change.Description
	}
	if change.Kind != nil {
		next.Kind = *change.Kind
	}
	if change.RequirementIDs != nil {
		next.RequirementIDs = slices.Clone(*change.RequirementIDs)
	}
	switch change.Status {
	case "":
		if err := item.checkProposal(next); err != nil {
			return http.StatusBadRequest, err
		}
	case proposalRejected:
		next.DecidedBy = by
	case proposalMerged:
		target := slices.IndexFunc(item.Proposals, func(other objectiveProposal) bool { return other.ID == change.MergedInto })
		if target < 0 || change.MergedInto == id || item.Proposals[target].Status != proposalProposed {
			return http.StatusBadRequest, fmt.Errorf("merged_into must name another proposed proposal of this story")
		}
		// The target takes over every requirement of the merged proposal, so no requirement loses its proposal.
		merged := item.Proposals[target]
		for _, id := range next.RequirementIDs {
			if !slices.Contains(merged.RequirementIDs, id) {
				merged.RequirementIDs = append(slices.Clone(merged.RequirementIDs), id)
			}
		}
		if err := item.checkProposal(merged); err != nil {
			return http.StatusBadRequest, err
		}
		merged.Revision++
		merged.UpdatedAt = time.Now().UTC()
		item.Proposals[target] = merged
		next.MergedInto, next.DecidedBy = change.MergedInto, by
	default:
		return http.StatusBadRequest, fmt.Errorf("status may be rejected or merged; approve through the approve action")
	}
	next.Status = cmp.Or(change.Status, next.Status)
	next.Revision++
	next.UpdatedAt = time.Now().UTC()
	item.Proposals[index] = next
	return 0, nil
}
