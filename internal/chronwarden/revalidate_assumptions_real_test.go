//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryRevalidateAssumptions runs every shared revalidation through the built binary: a blocking applicability and
// contradiction, an expiry on the as-of day, an empty list, a refused as-of date and a downgrade that keeps blocking.
func TestRealBinaryRevalidateAssumptions(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedRevalidations() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := RevalidateAssumptions(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseAssumptions(goldenFixture(t, revalidateFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
