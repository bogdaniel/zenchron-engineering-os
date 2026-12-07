package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #624: a contribution that reopens a Task reopens its completed Objective too, clearing the Objective's acceptance
// and delivery and moving its scope revision; a failed save leaves the Objective exactly as it was.
func TestContributionReopensCompletedAncestorAndRollsBackOnPersistFailure(t *testing.T) {
	objectives := newObjectiveStore(newProductStore())
	now := time.Now().UTC()
	parent := objective{ID: "0000000000000000000000000000000a", Title: "Checkout", Kind: kindObjective, Status: "completed",
		Progress: 100, Revision: 3, CreatedAt: now, UpdatedAt: now,
		Acceptance: &objectiveAcceptance{AcceptedBy: "owner", AcceptedAt: now, Revision: 3, Evidence: "verified"},
		Delivery:   &objectiveDelivery{RunID: "run", RecordedAt: now}}
	child := objective{ID: "0000000000000000000000000000000b", Title: "Payments", Kind: kindTask, ParentID: parent.ID,
		Status: "completed", Progress: 100, Revision: 1, CreatedAt: now, UpdatedAt: now}
	objectives.items[parent.ID], objectives.items[child.ID] = parent, child
	receipt := contributionReceipt{StoryID: "story", ProposalID: "proposal", Revision: 1, By: "someone"}
	refs := []requirementRef{{StoryID: "story", RequirementID: "requirement", Revision: 1}}

	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	objectives.path = filepath.Join(blocker, "objectives.json")
	if _, _, err := objectives.contribute(requestAccess{}, child.ID, kindTask, "", receipt, refs); err == nil {
		t.Fatal("contribution persisted into an unwritable state path")
	}
	if kept, _ := objectives.get(parent.ID); kept.Status != "completed" || kept.Acceptance == nil ||
		kept.Delivery == nil || kept.Revision != parent.Revision {
		t.Fatalf("failed save changed the ancestor: %#v", kept)
	}

	objectives.path = ""
	if _, status, err := objectives.contribute(requestAccess{}, child.ID, kindTask, "", receipt, refs); err != nil {
		t.Fatalf("contribute = %d %v", status, err)
	}
	reopened, _ := objectives.get(parent.ID)
	if reopened.Status != "in_progress" || reopened.Progress != 0 || reopened.Acceptance != nil ||
		reopened.Delivery != nil || reopened.Revision != parent.Revision+1 || reopened.ScopeRevision != reopened.Revision {
		t.Fatalf("reopened ancestor = %#v", reopened)
	}
}
