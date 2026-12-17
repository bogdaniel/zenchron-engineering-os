//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryValidateDisposition runs every shared disposition through the built binary: a promotion on valid evidence, a
// not-tested artifact, a duplicate with its equivalence fact, and a promotion refused after promotion.
func TestRealBinaryValidateDisposition(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedDispositions() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := ValidateDisposition(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseDisposition(goldenFixture(t, dispositionFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
