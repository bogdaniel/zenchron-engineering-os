package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
)

// Finished plans leave their content in the archive beside their graphs (#744). The plan keeps its place in live
// state, so revisions stay numbered by position and every lookup by revision, graph, approval and hash still works;
// only the proposal, its frozen context and profile snapshots move out. Readers that show that content use planLocked
// or plansLocked.

// planStubWarningCount is how many archived plan stubs make system status warn about live work graph state.
// ponytail: archived plans keep a stub of about 600 bytes in live state, so lookups by revision, graph, approval and
// hash stay unchanged; about 25,000 stubs (15 MiB) take the room of four of the ~15 unfinished graphs admission
// reserves. Move the stubs of closed objectives into the archive, with a lookup fallback, before installs get there.
const planStubWarningCount = 20_000

// planStubWarningLocked warns system status once archived plan stubs approach their ceiling. The caller holds store.mu.
func (store *workGraphStore) planStubWarningLocked() string {
	stubs := 0
	for _, plans := range store.plans {
		for _, plan := range plans {
			if plan.Archived {
				stubs++
			}
		}
	}
	if stubs < planStubWarningCount {
		return ""
	}
	return fmt.Sprintf("%d archived plans keep stubs in live work graph state, which leaves less room for unfinished "+
		"work graphs; at about 25,000 new work may be refused until the stubs move into the archive", stubs)
}

// archivedPlanName is the archive file of an objective's plan revision.
func archivedPlanName(objectiveID string, revision int) string {
	return filepath.Join("plans", objectiveID+"-"+strconv.Itoa(revision)+".json")
}

// stub is what live state keeps of an archived plan.
func (plan objectivePlan) stub() objectivePlan {
	plan.planProposal = planProposal{}
	plan.ProductContext, plan.RequirementContext, plan.WorkflowGuidance = "", "", ""
	plan.ProfileSnapshots, plan.Problems = nil, nil
	plan.Archived = true
	return plan
}

// withContent restores the content an archived plan's record holds into its live stub. Everything else, such as a
// status that changed after archiving, comes from the stub.
func (plan objectivePlan) withContent(record objectivePlan) objectivePlan {
	plan.planProposal = record.planProposal
	plan.ProductContext, plan.RequirementContext, plan.WorkflowGuidance = record.ProductContext, record.RequirementContext, record.WorkflowGuidance
	plan.ProfileSnapshots, plan.Problems = record.ProfileSnapshots, record.Problems
	return plan
}

// planArchivableLocked reports whether a plan can no longer change and nothing reads its content live: it is no
// longer being planned or awaiting approval, its graph (if any) is archived, and it is not the latest plan of an
// objective that is still open, which a new revision or approval would start from.
func (store *workGraphStore) planArchivableLocked(plan objectivePlan, latest, objectiveOpen bool) bool {
	if plan.Archived || plan.Status == planPlanning || plan.Status == planProposed || (latest && objectiveOpen) {
		return false
	}
	if plan.GraphID == "" {
		return true
	}
	_, live := store.graphs[plan.GraphID]
	_, archived := store.archived[plan.GraphID]
	return !live && archived
}

// archiveFinishedPlansLocked writes each finished plan's record to the archive and replaces it in live state by its
// stub. It returns the previous plans of every objective it changed, so the caller can restore them when saving live
// state fails. The caller holds store.mu and persists.
func (store *workGraphStore) archiveFinishedPlansLocked() (map[string][]objectivePlan, error) {
	previous := map[string][]objectivePlan{}
	for _, objectiveID := range slices.Sorted(maps.Keys(store.plans)) {
		plans := store.plans[objectiveID]
		objective, exists := store.objectives.get(objectiveID)
		open := exists && objective.Status != "completed" && objective.Status != "cancelled"
		for index, plan := range plans {
			if !store.planArchivableLocked(plan, index == len(plans)-1, open) {
				continue
			}
			if err := store.writeArchivedLocked(archivedPlanName(objectiveID, plan.Revision), plan); err != nil {
				for id, saved := range previous {
					store.plans[id] = saved
				}
				return nil, fmt.Errorf("archive plan %d of %s: %w", plan.Revision, objectiveID, err)
			}
			if _, saved := previous[objectiveID]; !saved {
				previous[objectiveID] = slices.Clone(plans)
			}
			plans[index] = plan.stub()
		}
	}
	return previous, nil
}

// planLocked returns an objective's plan revision with its content, reading it from the archive when the plan is
// archived. found is false only for a revision that was never stored; an archived plan that cannot be read is an
// error, never reported as missing. The caller holds store.mu.
func (store *workGraphStore) planLocked(objectiveID string, revision int) (plan objectivePlan, found bool, err error) {
	plans := store.plans[objectiveID]
	if revision < 1 || revision > len(plans) {
		return objectivePlan{}, false, nil
	}
	plan = plans[revision-1]
	if !plan.Archived {
		return plan, true, nil
	}
	name := archivedPlanName(objectiveID, revision)
	if store.archiveDir == "" {
		record, exists := store.archive[name].(objectivePlan)
		if !exists {
			return plan, true, fmt.Errorf("archived plan %d of %s is missing", revision, objectiveID)
		}
		return plan.withContent(record), true, nil
	}
	var record objectivePlan
	exists, err := loadStateFileWithLimit(filepath.Join(store.archiveDir, name), &record, maxGraphStateFileSize)
	if err == nil && !exists {
		err = fmt.Errorf("its record is missing")
	}
	if err != nil {
		return plan, true, fmt.Errorf("read archived plan %d of %s: %w", revision, objectiveID, err)
	}
	return plan.withContent(record), true, nil
}

// planListBody encodes an objective's plans, newest first, with their content. A plan names files and work of its
// repository, so it is listed only to callers granted that repository.
func (store *workGraphStore) planListBody(objectiveID string, access requestAccess) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	stored, err := store.plansLocked(objectiveID)
	if err != nil {
		return nil, err
	}
	plans := slices.DeleteFunc(stored, func(plan objectivePlan) bool { return !access.allows(plan.Repository) })
	for index := range plans {
		plans[index] = publicPlan(plans[index])
	}
	slices.Reverse(plans)
	return encodeResponse(plans), nil
}

// reportSource copies a graph the caller may read, live or archived, with its approved plan for a delivery report.
// graph is nil when it was never stored or the caller may not read it; an unreadable archived record is an error.
func (store *workGraphStore) reportSource(id string, access requestAccess) (*workGraph, *objectivePlan, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	stored, _, err := store.graphLocked(id)
	if err != nil || stored == nil || !store.mayRead(access, stored) {
		return nil, nil, err
	}
	// Units are rewritten in place by later reconciles; messages are immutable and only appended.
	graph := *stored
	graph.Units = slices.Clone(stored.Units)
	plan, found, err := store.planLocked(graph.ObjectiveID, graph.PlanRevision)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return &graph, nil, nil
	}
	return &graph, &plan, nil
}

// plansLocked returns every plan revision of an objective with its content. The caller holds store.mu.
func (store *workGraphStore) plansLocked(objectiveID string) ([]objectivePlan, error) {
	plans := make([]objectivePlan, 0, len(store.plans[objectiveID]))
	for revision := 1; revision <= len(store.plans[objectiveID]); revision++ {
		plan, _, err := store.planLocked(objectiveID, revision)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, nil
}
