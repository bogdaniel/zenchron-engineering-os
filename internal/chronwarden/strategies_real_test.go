//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"testing"
	"time"
)

// TestRealBinarySelectStrategies runs every shared select-strategies request through the built binary: mode off, a missing or
// refused impact, a verification failure, a killed, survived, timed-out or unreached guard, and a skipped guard under required.
func TestRealBinarySelectStrategies(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedStrategies() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := SelectStrategies(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseStrategies(strategyFixture(t, shared.name, ".response"), shared.request.Request)
		if err != nil || got != want {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
