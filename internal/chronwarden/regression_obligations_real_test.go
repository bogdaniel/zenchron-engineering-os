//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryDeriveRegressionObligations runs every shared derivation through the built binary and admits its answer: a bound
// overlap, an unknown scope and an over-bound change.
func TestRealBinaryDeriveRegressionObligations(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedRegressions() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := DeriveRegressionObligations(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseRegressionObligations(goldenFixture(t, regressionFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
