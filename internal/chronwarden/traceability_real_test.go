//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryCheckTraceability runs every shared traceability request through the built binary and compares the answer with the
// shared golden response.
func TestRealBinaryCheckTraceability(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedTraces() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := CheckTraceability(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseTraceability(goldenFixture(t, traceFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
