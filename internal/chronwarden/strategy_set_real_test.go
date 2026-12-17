//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinarySelectStrategySet runs every shared strategy-set request through the built binary and compares the answer with the golden response.
func TestRealBinarySelectStrategySet(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedStrategySets() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := SelectStrategySet(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseStrategySet(goldenFixture(t, strategySetFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
