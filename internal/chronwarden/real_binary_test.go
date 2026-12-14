//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestRealBinary drives the built chronwarden binary (CHRONWARDEN_BIN) through
// every shared fixture the Go encoder can produce. CI builds the binary and
// runs this with -tags chronwarden_integration.
func TestRealBinary(t *testing.T) {
	binary := os.Getenv("CHRONWARDEN_BIN")
	if binary == "" {
		t.Fatal("CHRONWARDEN_BIN must name the built chronwarden binary")
	}
	for name, subject := range validFixtures() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := CheckSubject(ctx, binary, subject)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want, err := ParseResponse(readFixture(t, name+".response"), "req-1")
		if err != nil || got != want {
			t.Errorf("%s: got %+v, fixture %+v (%v)", name, got, want, err)
		}
	}
}
