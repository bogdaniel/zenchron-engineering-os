//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryCompareShadow runs every shared shadow comparison through the built binary and compares the answer with the golden response.
func TestRealBinaryCompareShadow(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedShadows() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := CompareShadow(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseComparison(goldenFixture(t, shadowFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
