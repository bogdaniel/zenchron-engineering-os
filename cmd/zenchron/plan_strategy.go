package main

import "fmt"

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
		return strategyParallel, fmt.Sprintf("%d produce units with disjoint declared owns, none depending on another",
			len(producers))
	}
	return strategyMultiStage, fmt.Sprintf("%d produce units: %d ordered and %d concurrent pairs", len(producers),
		ordered, concurrent)
}
