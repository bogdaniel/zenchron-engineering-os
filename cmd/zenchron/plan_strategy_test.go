package main

import "testing"

// #54: the execution strategy is derived from the produce units, so a small fix, a coupled change, a disjoint
// feature and a staged feature are each labelled by the shape that actually runs.
func TestPlanStrategyFollowsTheProducers(t *testing.T) {
	produce := func(key string, dependsOn ...string) planUnit {
		return planUnit{Key: key, Kind: unitProduce, DependsOn: dependsOn}
	}
	review := planUnit{Key: "review", Kind: unitReview, DependsOn: []string{"integrate"}}
	plan := func(units ...planUnit) planProposal {
		var keys []string
		for _, unit := range units {
			keys = append(keys, unit.Key)
		}
		return planProposal{Units: append(units, planUnit{Key: "integrate", Kind: unitIntegrate, DependsOn: keys}, review)}
	}
	for name, test := range map[string]struct {
		plan planProposal
		want string
	}{
		"small fix":        {plan(produce("fix")), strategySingle},
		"coupled change":   {plan(produce("schema"), produce("api", "schema"), produce("ui", "api")), strategySequential},
		"disjoint feature": {plan(produce("api"), produce("ui")), strategyParallel},
		"staged feature":   {plan(produce("design"), produce("api", "design"), produce("ui", "design")), strategyMultiStage},
	} {
		if got, reason := test.plan.strategy(); got != test.want || reason == "" {
			t.Errorf("%s: strategy %q (%q), want %q", name, got, reason, test.want)
		}
	}
}
