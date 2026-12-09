package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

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

// minFailureRecurrence separates a recurring pattern from an isolated incident.
const minFailureRecurrence = 2

// failureLessons turns a repository's recorded run outcomes into advice for its planner: one line per failure category
// that recurred, with the counts it rests on. It is advisory planning context and changes no rule, review or gate.
// ponytail: counts every recorded outcome of the repository regardless of age; weight or window by settle time if old
// failures start crowding out what changed since.
func failureLessons(outcomes []runOutcome) []string {
	counts, reasons := map[string]int{}, map[string][]string{}
	for _, outcome := range outcomes {
		class, known := failureClasses[outcome.TerminationReason]
		if !known {
			continue
		}
		counts[class.category]++
		if !slices.Contains(reasons[class.category], outcome.TerminationReason) {
			reasons[class.category] = append(reasons[class.category], outcome.TerminationReason)
		}
	}
	var lessons []string
	for category, count := range counts {
		if count < minFailureRecurrence {
			continue
		}
		var advice string
		for _, reason := range reasons[category] {
			advice = failureClasses[reason].advice
		}
		slices.Sort(reasons[category])
		lessons = append(lessons, fmt.Sprintf("- %s: %d of %d recorded runs in this repository ended with %s; %s.",
			category, count, len(outcomes), strings.Join(reasons[category], " or "), advice))
	}
	slices.SortFunc(lessons, func(a, b string) int { return cmp.Compare(a, b) })
	return lessons
}

// repositoryOutcomes returns the recorded outcomes of live and archived runs of repository.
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
			outcomes = append(outcomes, *entry.Outcome)
		}
	}
	return outcomes
}

// writeFailureLessons adds a repository's recurring failure patterns to a planner's context.
func writeFailureLessons(context *strings.Builder, lessons []string) {
	if len(lessons) == 0 {
		return
	}
	context.WriteString("\nRecurring failures recorded in this repository (counts from Zenchron's run outcomes; advice for " +
		"the plan's shape, not new rules):\n")
	context.WriteString(strings.Join(lessons, "\n") + "\n")
}
