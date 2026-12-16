//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"testing"
	"time"
)

func runPlan(t *testing.T, binary *Binary, plan Plan) PlanResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := PlanReview(ctx, binary, plan)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	return result
}

// TestRealBinaryPlan drives review plan through its states with the built binary: both roles owed, a failed attempt that
// stays owed under the same key, one completed role, and a decided plan once every role has a result.
func TestRealBinaryPlan(t *testing.T) {
	binary := openReal(t)
	plan := basePlan()
	first := runPlan(t, binary, plan)
	if !first.Pending || len(first.Invocations) != 2 {
		t.Fatalf("a fresh plan must owe both roles: %+v", first)
	}
	keys := map[string]string{}
	for _, invocation := range first.Invocations {
		keys[invocation.Role] = invocation.Key
	}

	plan.Attempts = []Attempt{{keys["code-reviewer"], "code-reviewer", "failed"}}
	retry := runPlan(t, binary, plan)
	if !retry.Pending || len(retry.Invocations) != 2 || retry.Invocations[0].Key != keys["code-reviewer"] {
		t.Fatalf("a failed attempt must stay owed under the same key: %+v", retry)
	}

	plan.Attempts = []Attempt{{keys["code-reviewer"], "code-reviewer", "completed"}}
	one := runPlan(t, binary, plan)
	if !one.Pending || len(one.Invocations) != 1 || one.Invocations[0].Role != "refutation" {
		t.Fatalf("one completed role must leave the refutation owed: %+v", one)
	}

	plan.Attempts = append(plan.Attempts, Attempt{keys["refutation"], "refutation", "completed"})
	decided := runPlan(t, binary, plan)
	if decided.Decision == nil || decided.Decision.Verdict != "approve" {
		t.Fatalf("every role completed must decide: %+v", decided)
	}

	// The host cannot approve around an owed role by reporting a replayed key as a second completion.
	plan.Attempts = append(plan.Attempts, Attempt{keys["refutation"], "refutation", "completed"})
	replay := runPlan(t, binary, plan)
	if replay.Status != "rejected" || replay.Code != "replayed-result" {
		t.Fatalf("a replayed completion must be rejected: %+v", replay)
	}
}
