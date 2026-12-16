//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryIndependence drives the built binary through every shared independence fixture the Go encoder can produce
// and requires the answer the fixture records, admitted by the host.
func TestRealBinaryIndependence(t *testing.T) {
	binary := openReal(t)
	ran := 0
	for _, fixture := range riskFixtures(t, "review-independence", 25) {
		independence, err := parseIndependenceRequest(fixture.request)
		if err != nil {
			continue
		}
		if _, err := independence.Encode(); err != nil {
			continue
		}
		want, err := ParseIndependence([]byte(fixture.response), independence.Request)
		if err != nil {
			t.Fatalf("%s: %v", fixture.name, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := EvaluateIndependence(ctx, binary, independence)
		cancel()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v (%v), fixture %+v", fixture.name, got, err, want)
		}
		ran++
	}
	if ran < 19 {
		t.Fatalf("only %d independence fixtures reached the real binary", ran)
	}
}
