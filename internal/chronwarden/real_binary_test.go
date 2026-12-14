//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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
	for name, review := range validReviews() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := Decide(ctx, binary, review)
		cancel()
		if err != nil {
			t.Fatalf("decide %s: %v", name, err)
		}
		data, err := os.ReadFile(filepath.Join(decideFixtureDir, name+".response"))
		if err != nil {
			t.Fatal(err)
		}
		want, err := ParseDecision(data, "req-1")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("decide %s: got %+v, fixture %+v (%v)", name, got, want, err)
		}
	}
}

// TestRealBinaryIdentity verifies the built binary against its own digest and
// the product tree CI embedded (CHRONWARDEN_PRODUCT_TREE).
func TestRealBinaryIdentity(t *testing.T) {
	binary, tree := os.Getenv("CHRONWARDEN_BIN"), os.Getenv("CHRONWARDEN_PRODUCT_TREE")
	if binary == "" || tree == "" {
		t.Fatal("CHRONWARDEN_BIN and CHRONWARDEN_PRODUCT_TREE must be set")
	}
	digest, err := fileDigest(binary)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := VerifyBinary(ctx, binary, Identity{Target: runtime.GOOS + "/" + runtime.GOARCH, ProductTree: tree, SHA256: digest}); err != nil {
		t.Fatal(err)
	}
}
