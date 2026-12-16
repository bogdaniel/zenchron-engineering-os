//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryPlanReview drives the built binary through every shared plan fixture the Go encoder can produce and
// requires the same answer the fixture records, admitted by the host.
func TestRealBinaryPlanReview(t *testing.T) {
	binary := openReal(t)
	ran := 0
	for _, fixture := range planFixtures(t) {
		if fixture.plan == nil {
			continue
		}
		if _, err := fixture.plan.Encode(); err != nil {
			continue // refused by the host-side encoder before the core
		}
		want, err := ParsePlan([]byte(fixture.response), fixture.plan.Request)
		if err != nil {
			t.Fatalf("%s: %v", fixture.name, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := PlanReview(ctx, binary, *fixture.plan)
		cancel()
		if err != nil {
			t.Errorf("%s: %v", fixture.name, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, fixture %+v", fixture.name, got, want)
		}
		ran++
	}
	if ran < 15 {
		t.Fatalf("only %d plan fixtures reached the real binary", ran)
	}
}
