package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Finished plans leave live state for the archive beside their graphs (#744). Each archived plan's full record is
// written to plans/<objective>-<revision>.json and its stub (every field but the proposal, its frozen context and
// profile snapshots) to the append-only plans/index.jsonl, keyed by objective and revision. At startup the index and
// live state are merged back into store.plans, so every lookup by revision, graph, approval and hash still works and
// live work-graphs.json keeps only the plans unfinished work needs. Readers that show plan content use planLocked or
// plansLocked.
// ponytail: every plan stub is held in memory, about 600 bytes each, like the other archive indexes; move them into a
// database before installs reach millions of plans.

// planIndexKey names a plan revision in the plan archive index.
func planIndexKey(objectiveID string, revision int) string {
	return objectiveID + "-" + strconv.Itoa(revision)
}

func (store *workGraphStore) planIndexPath() string {
	return filepath.Join(store.archiveDir, "plans", "index.jsonl")
}

// openPlanArchiveLocked merges the plan archive index with the live plans. A plan in both was archived when the
// process stopped before live state was saved without it, or changed after it was indexed; the live copy wins and is
// indexed again later. Every objective's revisions must then run from 1 without a gap, or startup fails loudly.
func (store *workGraphStore) openPlanArchiveLocked(live map[string][]objectivePlan) error {
	store.indexedPlans = map[string]objectivePlan{}
	if store.archiveDir != "" {
		if err := loadIndexLog(store.planIndexPath(), store.indexedPlans); err != nil {
			return fmt.Errorf("load plan archive index: %w", err)
		}
	}
	byRevision := map[string]map[int]objectivePlan{}
	add := func(plan objectivePlan) {
		if byRevision[plan.ObjectiveID] == nil {
			byRevision[plan.ObjectiveID] = map[int]objectivePlan{}
		}
		byRevision[plan.ObjectiveID][plan.Revision] = plan
	}
	for key, plan := range store.indexedPlans {
		if !plan.Archived || !validHexID(plan.ObjectiveID) || plan.Revision < 1 ||
			key != planIndexKey(plan.ObjectiveID, plan.Revision) {
			return fmt.Errorf("load plan archive index: invalid entry %q", key)
		}
		add(plan)
	}
	for objectiveID, plans := range live {
		for _, plan := range plans {
			if !validHexID(objectiveID) || plan.ObjectiveID != objectiveID || plan.Revision < 1 {
				return fmt.Errorf("load work graphs: invalid plan for objective %q", objectiveID)
			}
			add(plan)
		}
	}
	store.plans = make(map[string][]objectivePlan, len(byRevision))
	for objectiveID, revisions := range byRevision {
		plans := make([]objectivePlan, len(revisions))
		for revision, plan := range revisions {
			if revision > len(plans) {
				return fmt.Errorf("load work graphs: plan revisions of objective %q have a gap", objectiveID)
			}
			plans[revision-1] = plan
		}
		store.plans[objectiveID] = plans
	}
	if store.archiveDir == "" {
		return nil
	}
	// A lost index can take every revision of an objective with it, which leaves no gap above to notice.
	err := refuseOrphanedRecords(filepath.Dir(store.planIndexPath()), func(name string) bool {
		objectiveID, number, _ := strings.Cut(name, "-")
		revision, err := strconv.Atoi(number)
		return err != nil || !validHexID(objectiveID) || revision <= len(store.plans[objectiveID])
	})
	if err != nil {
		return fmt.Errorf("load plan archive: %w", err)
	}
	return nil
}

// indexArchivedPlansLocked appends every archived plan whose stub is not yet indexed as it is now, in one synced
// write, so live state may then leave it out. That covers plans just archived, stubs kept live before the index
// existed, and a stub whose status changed after it was indexed. It returns how many it indexed. The caller holds
// store.mu.
func (store *workGraphStore) indexArchivedPlansLocked() (int, error) {
	entries := map[string]objectivePlan{}
	for objectiveID, plans := range store.plans {
		for _, plan := range plans {
			key := planIndexKey(objectiveID, plan.Revision)
			// ponytail: compares every stub on each archive pass, fine below ~100k plans; track changed stubs if it shows.
			if indexed, exists := store.indexedPlans[key]; plan.Archived && (!exists || !reflect.DeepEqual(indexed, plan)) {
				entries[key] = plan
			}
		}
	}
	if len(entries) == 0 {
		return 0, nil
	}
	if store.archiveDir != "" {
		if err := ensureDurableDirectory(filepath.Dir(store.planIndexPath())); err != nil {
			return 0, fmt.Errorf("create the plan archive: %w", err)
		}
		if err := appendIndexLog(store.planIndexPath(), entries); err != nil {
			return 0, fmt.Errorf("save the plan archive index: %w", err)
		}
	}
	maps.Copy(store.indexedPlans, entries)
	return len(entries), nil
}

// livePlansLocked is what live state saves of the plans: every plan except archived stubs indexed as they are now.
// The caller holds store.mu.
func (store *workGraphStore) livePlansLocked() map[string][]objectivePlan {
	live := map[string][]objectivePlan{}
	for objectiveID, plans := range store.plans {
		for _, plan := range plans {
			indexed, exists := store.indexedPlans[planIndexKey(objectiveID, plan.Revision)]
			if plan.Archived && exists && reflect.DeepEqual(indexed, plan) {
				continue
			}
			live[objectiveID] = append(live[objectiveID], plan)
		}
	}
	return live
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
