//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// openReal opens the built chronwarden binary (CHRONWARDEN_BIN, an absolute
// path) against the product tree it was built with (CHRONWARDEN_PRODUCT_TREE).
// The digest is computed from the supplied file, so this proves compatibility,
// not provenance: a pinned release digest replaces it once one exists (#1038).
func openReal(t *testing.T) *Binary {
	t.Helper()
	binary, tree := os.Getenv("CHRONWARDEN_BIN"), os.Getenv("CHRONWARDEN_PRODUCT_TREE")
	if binary == "" || tree == "" {
		t.Fatal("CHRONWARDEN_BIN and CHRONWARDEN_PRODUCT_TREE must be set")
	}
	file, err := os.Open(binary)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	digest, err := fileDigest(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	target, ok := rustTargetForHost(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skipf("no Chronwarden release target for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	opened, err := Open(ctx, binary, Identity{Target: target, ProductTree: tree, SHA256: digest})
	if err != nil {
		t.Fatal(err)
	}
	return opened
}

// TestRealBinary drives the built chronwarden binary through every shared
// fixture the Go encoder can produce.
func TestRealBinary(t *testing.T) {
	binary := openReal(t)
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
	decided := 0
	for _, fixture := range decideFixtures(t) {
		if fixture.review == nil || !strings.Contains(fixture.response, "\nstatus accepted\n") {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := Decide(ctx, binary, *fixture.review)
		cancel()
		if err != nil {
			t.Fatalf("decide %s: %v", fixture.name, err)
		}
		want, err := ParseDecision([]byte(fixture.response), fixture.review.Request)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("decide %s: got %+v, fixture %+v (%v)", fixture.name, got, want, err)
		}
		decided++
	}
	if decided < 55 {
		t.Fatalf("only %d decisions ran against the binary", decided)
	}
}

// TestRealBinaryIdentity opens the built binary: protected path, digest and version handshake.
func TestRealBinaryIdentity(t *testing.T) {
	openReal(t)
}

// TestRealBinaryEvaluate scores the shared public run and the synthetic held-out vector through the built binary.
func TestRealBinaryEvaluate(t *testing.T) {
	binary := openReal(t)
	for dir, cases := range map[string]map[string]EvaluationRequest{
		evaluationFixtureDir: {"normal-run": normalRun()},
		heldOutFixtureDir:    {"verified-commitment-and-custody-is-measured": heldOutRun()},
	} {
		for name, run := range cases {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			got, err := Evaluate(ctx, binary, run)
			cancel()
			if err != nil {
				t.Fatalf("evaluate %s: %v", name, err)
			}
			want, err := ParseScorecard([]byte(readEvaluationFixture(t, dir, name+".response")), run.Request)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("evaluate %s: got %+v, fixture %+v (%v)", name, got, want, err)
			}
		}
	}
}

// TestRealBinaryValidateReceipt runs every receipt fixture the Go encoder can send through the built binary.
func TestRealBinaryValidateReceipt(t *testing.T) {
	binary := openReal(t)
	ran := 0
	for _, fixture := range receiptFixtures(t) {
		if fixture.parsed == nil {
			continue
		}
		if _, err := fixture.parsed.Encode(); err != nil {
			continue // refused host-side before the core
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := ValidateReceipt(ctx, binary, *fixture.parsed)
		cancel()
		if err != nil {
			t.Fatalf("validate %s: %v", fixture.name, err)
		}
		want, err := ParseReceiptResult([]byte(fixture.response), fixture.parsed.Request)
		if err != nil || got != want {
			t.Errorf("validate %s: got %+v, fixture %+v (%v)", fixture.name, got, want, err)
		}
		ran++
	}
	if ran < 20 {
		t.Fatalf("only %d receipts ran against the binary", ran)
	}
}
