package main

import (
	"fmt"
	"slices"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Execution strategies (docs/architecture/adaptive-execution.md), derived mechanically from a valid plan's
// produce units so the shape an approver sees is the shape that runs, not what the planner says it is.
const (
	strategySingle     = "single"
	strategySequential = "sequential"
	strategyParallel   = "parallel"
	strategyMultiStage = "multi_stage"
)

// strategy classifies the plan's producers: one; a chain where every pair is ordered by depends_on; all unordered;
// or a mix of ordered and concurrent stages. It also says why, in terms an approver can check against the units.
func (proposal planProposal) strategy() (string, string) {
	units := make(map[string]planUnit, len(proposal.Units))
	var producers []planUnit
	for _, unit := range proposal.Units {
		units[unit.Key] = unit
		if unit.Kind == unitProduce {
			producers = append(producers, unit)
		}
	}
	if len(producers) <= 1 {
		return strategySingle, "one produce unit with independent review of its candidate and of the integrated candidate"
	}
	ordered, concurrent := 0, 0
	for first, a := range producers {
		for _, b := range producers[first+1:] {
			if reaches(units, a.Key, b.Key) || reaches(units, b.Key, a.Key) {
				ordered++
				continue
			}
			concurrent++
		}
	}
	switch {
	case concurrent == 0:
		return strategySequential, fmt.Sprintf("%d produce units, each pair ordered by depends_on", len(producers))
	case ordered == 0:
		return strategyParallel, fmt.Sprintf("%d produce units, none depending on another", len(producers))
	}
	return strategyMultiStage, fmt.Sprintf("%d produce units: %d ordered and %d concurrent pairs", len(producers),
		ordered, concurrent)
}

// strategyOrder lists the shapes from smallest to largest, the rows of the decision table.
var strategyOrder = []string{strategySingle, strategySequential, strategyParallel, strategyMultiStage}

// maxParallelRequirements is the most confirmed requirements a recommended parallel team covers; more suggest stages.
const maxParallelRequirements = 3

// recommendStrategy chooses the largest shape the facts known before planning justify (#817): the objective's
// confirmed requirements, and whether merge conflicts recur in the repository. It is given to the planner, and a
// planner or operator plan larger than it must state why in shape_reason.
// ponytail: counts requirement revisions, not their acceptance items, and ignores worker capacity (one provider runs
// several units); weigh those in when recommendations prove too coarse.
func recommendStrategy(requirements int, outcomes []runOutcome) (string, string) {
	conflicts := 0
	for _, outcome := range outcomes {
		if outcome.TerminationReason == workerapi.TerminationMergeConflict {
			conflicts++
		}
	}
	switch {
	case requirements <= 1:
		return strategySingle, fmt.Sprintf("%d confirmed requirement(s): one producer with independent review", requirements)
	case conflicts >= minFailureRecurrence:
		return strategySequential, fmt.Sprintf("%d confirmed requirements, but %d recorded runs in this repository ended "+
			"in merge conflicts: order producers with depends_on", requirements, conflicts)
	case requirements <= maxParallelRequirements:
		return strategyParallel, fmt.Sprintf("%d confirmed requirements: producers with disjoint owns may run in parallel",
			requirements)
	}
	return strategyMultiStage, fmt.Sprintf("%d confirmed requirements: stages joined by depends_on, concurrent within "+
		"a stage", requirements)
}

// shapeProblem refuses a plan whose shape is larger than recommended without a stated reason.
func (plan objectivePlan) shapeProblem() string {
	proposed, _ := plan.strategy()
	if plan.ShapeReason != "" || slices.Index(strategyOrder, proposed) <= slices.Index(strategyOrder, plan.RecommendedStrategy) {
		return ""
	}
	return fmt.Sprintf("the plan runs as %s, larger than the recommended %s (%s); state in shape_reason which "+
		"responsibilities are independent and why, or use the recommended shape", proposed, plan.RecommendedStrategy,
		plan.RecommendedStrategyReason)
}
