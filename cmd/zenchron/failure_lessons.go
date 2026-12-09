package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// failureClass is what a recorded termination reason says about planning, and what a planner can do about it.
type failureClass struct {
	category string
	advice   string
}

// failureClasses maps recorded termination reasons to lessons (#60). Reasons that say nothing about planning
// (completed, cancelled) have none.
var failureClasses = map[string]failureClass{
	workerapi.TerminationMergeConflict: {"integration_conflict", "give concurrent produce units disjoint owns, or order " +
		"units that touch the same files with depends_on"},
	workerapi.TerminationVerification: {"verification_failure", "name the repository checks each produce unit must pass " +
		"in its acceptance and assign agents that offer tests.run"},
	workerapi.TerminationWallClock:   {"timeout", "keep each unit small enough to finish within the run limits"},
	workerapi.TerminationInactivity:  {"timeout", "keep each unit small enough to finish within the run limits"},
	workerapi.TerminationToolTimeout: {"timeout", "keep each unit small enough to finish within the run limits"},
	workerapi.TerminationProviderExit: {"provider_failure", "prefer agents whose provider has recent successful runs " +
		"in this repository"},
	workerapi.TerminationWorkerError: {"worker_or_sandbox_failure", "do not plan checks the worker's sandbox refuses; " +
		"leave browser and end-to-end checks to integration"},
	workerapi.TerminationLeaseLost: {"operational_interruption", "expect interruptions; prefer several small units over " +
		"one long one"},
}

const (
	// minFailureRecurrence separates a recurring pattern from an isolated incident.
	minFailureRecurrence = 2
	// supersedingSuccesses is how many later successful runs of the failing roles retire a failure lesson (#822).
	supersedingSuccesses = 3
	// lessonFreshness is how long after its latest occurrence a lesson still reaches planners.
	// ponytail: one fixed window for every kind of lesson; make it per kind if one kind stays relevant much longer.
	lessonFreshness = 90 * 24 * time.Hour
	// maxFindingLessons bounds the review-finding lessons one planner context carries, most findings first.
	maxFindingLessons = 5
)

// Lesson statuses: only active and corrected lessons reach planners.
const (
	lessonActive     = "active"
	lessonCorrected  = "corrected"
	lessonSuppressed = "suppressed"
	lessonStale      = "stale"
	lessonSuperseded = "superseded"
)

// planningLesson is one recurring pattern recorded in a repository, with the counts it rests on and advice for the
// shape of the next plan (#60, #822). It is advisory planning context and changes no rule, review or gate.
type planningLesson struct {
	ID string `json:"id"`
	// Line is what the planner reads: the counts and the advice, or an operator's correction.
	Line string `json:"line"`
	// LatestAt is the latest occurrence; zero when the evidence predates recorded times, which is never judged stale.
	LatestAt time.Time       `json:"latest_at,omitzero"`
	Status   string          `json:"status"`
	Override *lessonOverride `json:"override,omitempty"`
}

// failureLessons turns a repository's recorded run outcomes into one lesson per failure category that recurred. A
// lesson is superseded once the failing roles succeeded supersedingSuccesses times after its latest occurrence.
func failureLessons(outcomes []runOutcome) []planningLesson {
	counts, reasons, roles, latest := map[string]int{}, map[string][]string{}, map[string][]string{}, map[string]time.Time{}
	for _, outcome := range outcomes {
		class, known := failureClasses[outcome.TerminationReason]
		if !known {
			continue
		}
		counts[class.category]++
		if !slices.Contains(reasons[class.category], outcome.TerminationReason) {
			reasons[class.category] = append(reasons[class.category], outcome.TerminationReason)
		}
		if !slices.Contains(roles[class.category], outcome.Role) {
			roles[class.category] = append(roles[class.category], outcome.Role)
		}
		if outcome.SettledAt.After(latest[class.category]) {
			latest[class.category] = outcome.SettledAt
		}
	}
	var lessons []planningLesson
	for category, count := range counts {
		if count < minFailureRecurrence {
			continue
		}
		var advice string
		for _, reason := range reasons[category] {
			advice = failureClasses[reason].advice
		}
		slices.Sort(reasons[category])
		lesson := planningLesson{ID: "failure:" + category, LatestAt: latest[category], Status: lessonActive,
			Line: fmt.Sprintf("- %s: %d of %d recorded runs in this repository ended with %s; %s.",
				category, count, len(outcomes), strings.Join(reasons[category], " or "), advice)}
		if laterSuccesses(outcomes, roles[category], lesson.LatestAt) >= supersedingSuccesses {
			lesson.Status = lessonSuperseded
		}
		lessons = append(lessons, lesson)
	}
	return lessons
}

// laterSuccesses counts successful runs of roles settled after since; none when since is unknown.
func laterSuccesses(outcomes []runOutcome, roles []string, since time.Time) int {
	if since.IsZero() {
		return 0
	}
	successes := 0
	for _, outcome := range outcomes {
		if outcome.Status == "succeeded" && slices.Contains(roles, outcome.Role) && outcome.SettledAt.After(since) {
			successes++
		}
	}
	return successes
}

// findingLessons turns review findings on the same file in at least minFailureRecurrence work graphs into a lesson,
// with how many were resolved and then accepted: addressed by their unit in a graph that completed (#822). Only
// findings that name a file count, which are the independent reviewers' findings; a person's or Zenchron's
// verification findings name none. Lessons carry the path and counts, never the findings' text.
func findingLessons(graphs []archivedGraph) []planningLesson {
	type pattern struct {
		findings, resolved int
		graphs             map[int]bool
		latest             time.Time
	}
	patterns := map[string]*pattern{}
	for index, graph := range graphs {
		for _, finding := range graph.Findings {
			if finding.File == "" {
				continue
			}
			found := patterns[finding.File]
			if found == nil {
				found = &pattern{graphs: map[int]bool{}}
				patterns[finding.File] = found
			}
			found.findings++
			found.graphs[index] = true
			if finding.Addressed && graph.Status == graphCompleted {
				found.resolved++
			}
			if finding.CreatedAt.After(found.latest) {
				found.latest = finding.CreatedAt
			}
		}
	}
	files := slices.Collect(func(yield func(string) bool) {
		for file, found := range patterns {
			if len(found.graphs) >= minFailureRecurrence && !yield(file) {
				return
			}
		}
	})
	slices.SortFunc(files, func(a, b string) int {
		return cmp.Or(cmp.Compare(patterns[b].findings, patterns[a].findings), cmp.Compare(a, b))
	})
	var lessons []planningLesson
	for _, file := range files[:min(len(files), maxFindingLessons)] {
		found := patterns[file]
		lessons = append(lessons, planningLesson{ID: "findings:" + file, LatestAt: found.latest, Status: lessonActive,
			Line: fmt.Sprintf("- review_findings: %q drew %d review findings in %d of %d work graphs in this repository, "+
				"%d resolved and accepted; give the unit that owns it acceptance criteria and checks for what review "+
				"keeps finding there.", truncateUTF8(file, 200), found.findings, len(found.graphs), len(graphs), found.resolved)})
	}
	return lessons
}

// decompositionLessons turns recurring decomposition outcomes into lessons: work graphs that ran a revised plan of
// their Objective, and work graphs that were cancelled (#822).
// ponytail: no supersession for these, only freshness; retire them by later first-revision completions if they linger.
func decompositionLessons(graphs []archivedGraph) []planningLesson {
	var replanned, cancelled []time.Time
	for _, graph := range graphs {
		if graph.PlanRevision > 1 {
			replanned = append(replanned, graph.CreatedAt)
		}
		if graph.Status == graphCancelled {
			cancelled = append(cancelled, graph.CreatedAt)
		}
	}
	var lessons []planningLesson
	if len(replanned) >= minFailureRecurrence {
		lessons = append(lessons, planningLesson{ID: "decomposition:replanned", LatestAt: slices.MaxFunc(replanned,
			time.Time.Compare), Status: lessonActive, Line: fmt.Sprintf("- replanned_work: %d of %d work graphs in this "+
			"repository ran a revised plan; read the repository before planning and give each unit owns and acceptance "+
			"the code supports.", len(replanned), len(graphs))})
	}
	if len(cancelled) >= minFailureRecurrence {
		lessons = append(lessons, planningLesson{ID: "decomposition:cancelled", LatestAt: slices.MaxFunc(cancelled,
			time.Time.Compare), Status: lessonActive, Line: fmt.Sprintf("- cancelled_work: %d of %d work graphs in this "+
			"repository were cancelled; plan independently deliverable units so finished work survives a cancelled "+
			"sibling.", len(cancelled), len(graphs))})
	}
	return lessons
}

// judgeLessons marks lessons stale past lessonFreshness and applies each lesson's latest override: a suppression
// always holds, a correction replaces the line of a lesson that would otherwise reach planners, and a restoration
// returns it to its computed status. Earlier overrides are superseded by later ones. Sorted by ID.
func judgeLessons(lessons []planningLesson, overrides []lessonOverride, now time.Time) []planningLesson {
	for index := range lessons {
		lesson := &lessons[index]
		if lesson.Status == lessonActive && !lesson.LatestAt.IsZero() && now.Sub(lesson.LatestAt) > lessonFreshness {
			lesson.Status = lessonStale
		}
		for _, override := range overrides {
			if override.Lesson == lesson.ID {
				lesson.Override = &override
			}
		}
		switch {
		case lesson.Override == nil:
		case lesson.Override.Action == lessonSuppress:
			lesson.Status = lessonSuppressed
		case lesson.Override.Action == lessonCorrect && lesson.Status == lessonActive:
			lesson.Status = lessonCorrected
			// Who corrected it stays in the record; the planner reads only the advice.
			lesson.Line = fmt.Sprintf("- %q: %s (corrected by an operator)", truncateUTF8(lesson.ID, 200),
				lesson.Override.Advice)
		}
	}
	slices.SortFunc(lessons, func(a, b planningLesson) int { return cmp.Compare(a.ID, b.ID) })
	return lessons
}

// repositoryLessonsLocked judges every lesson of repository from its run outcomes, its live and archived work graphs
// and its overrides. The caller holds store.mu; the run store is locked after it, the existing order.
// ponytail: scans every archived graph entry for the repository match; use archivedByRepository with one normalized
// key if archives grow into the tens of thousands.
func (store *workGraphStore) repositoryLessonsLocked(access requestAccess, repository string, now time.Time) []planningLesson {
	// Only work of objectives access may see teaches, so hidden objectives never shape a planner's context (#815).
	visible := func(objectiveID string) bool {
		item, exists := store.objectives.get(objectiveID)
		return exists && store.objectives.visible(access, item)
	}
	var graphs []archivedGraph
	for _, graph := range store.graphs {
		if sameRepository(graph.Repository, repository) && visible(graph.ObjectiveID) {
			graphs = append(graphs, graph.archiveEntry())
		}
	}
	for id, entry := range store.archived {
		if _, live := store.graphs[id]; !live && sameRepository(entry.Repository, repository) && visible(entry.ObjectiveID) {
			graphs = append(graphs, entry)
		}
	}
	var overrides []lessonOverride
	for _, override := range store.lessonOverrides {
		if sameRepository(override.Repository, repository) {
			overrides = append(overrides, override)
		}
	}
	lessons := failureLessons(store.visibleRepositoryOutcomesLocked(access, repository))
	lessons = append(lessons, findingLessons(graphs)...)
	lessons = append(lessons, decompositionLessons(graphs)...)
	return judgeLessons(lessons, overrides, now)
}

// repositoryOutcomes returns the recorded outcomes of live and archived runs of repository. An archived outcome is
// dated by its run's creation, the time its index entry records.
func (store *agentRunStore) repositoryOutcomes(repository string) []runOutcome {
	store.mu.Lock()
	defer store.mu.Unlock()
	var outcomes []runOutcome
	for _, item := range store.items {
		if outcome, settled := outcomeOf(item); settled && sameRepository(outcome.Repository, repository) {
			outcomes = append(outcomes, outcome)
		}
	}
	for id, entry := range store.archived {
		if _, live := store.items[id]; !live && entry.Outcome != nil && sameRepository(entry.Outcome.Repository, repository) {
			outcome := *entry.Outcome
			outcome.SettledAt = entry.CreatedAt
			outcomes = append(outcomes, outcome)
		}
	}
	return outcomes
}

// writePlanningLessons adds the lessons that reach planners, active and corrected, to a planner's context.
func writePlanningLessons(context *strings.Builder, lessons []planningLesson) {
	var lines []string
	for _, lesson := range lessons {
		if lesson.Status == lessonActive || lesson.Status == lessonCorrected {
			lines = append(lines, lesson.Line)
		}
	}
	if len(lines) == 0 {
		return
	}
	context.WriteString("\nRecurring patterns recorded in this repository (counts from Zenchron's run outcomes and work " +
		"graphs; advice for the plan's shape, not new rules):\n")
	context.WriteString(strings.Join(lines, "\n") + "\n")
}
