//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryDiscoverVerification runs every shared discovery request through the built binary and compares the answer with the golden response.
func TestRealBinaryDiscoverVerification(t *testing.T) {
	binary := openReal(t)
	for _, shared := range sharedDiscoveries() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := DiscoverVerification(ctx, binary, shared.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		want, err := ParseDiscovery(goldenFixture(t, discoverFixtureDir, shared.name, ".response"), shared.request.Request)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, fixture %+v (%v)", shared.name, got, want, err)
		}
	}
}
