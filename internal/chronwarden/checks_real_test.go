//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"testing"
	"time"
)

// TestRealBinaryClassifyChecks runs every shared classify-checks request through the built binary and admits its answer: the
// pass, a failed required check, an optional failure, a failure that names a check as an instruction, and out-of-order results.
func TestRealBinaryClassifyChecks(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedChecks() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := ClassifyChecks(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseChecks(checksFixture(t, shared.name, ".response"), shared.request.Request)
		if err != nil || got.Status != want.Status || got.Aggregate != want.Aggregate || len(got.Checks) != len(want.Checks) {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
