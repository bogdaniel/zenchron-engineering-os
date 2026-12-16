//go:build chronwarden_integration

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// TestAdmittedReceiptsAreClassifiedByTheRealBinary runs the host's mapping through a built Chronwarden
// (CHRONWARDEN_BIN, CHRONWARDEN_PRODUCT_TREE). It proves the two sides agree on the contract, not provenance: the digest
// comes from the supplied file until a pinned release exists.
func TestAdmittedReceiptsAreClassifiedByTheRealBinary(t *testing.T) {
	path, tree := os.Getenv("CHRONWARDEN_BIN"), os.Getenv("CHRONWARDEN_PRODUCT_TREE")
	if path == "" || tree == "" {
		t.Fatal("CHRONWARDEN_BIN and CHRONWARDEN_PRODUCT_TREE must be set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	target := map[string]string{"darwin/arm64": "aarch64-apple-darwin", "linux/amd64": "x86_64-unknown-linux-gnu"}[runtime.GOOS+"/"+runtime.GOARCH]
	if target == "" {
		t.Skip("no Chronwarden release target for this host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	binary, err := chronwarden.Open(ctx, path, chronwarden.Identity{Target: target, ProductTree: tree, SHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		discovered, executed, failed, skipped int
		want                                  string
	}{
		"a full pass disproves":          {3, 3, 0, 0, "disproven"},
		"a failure confirms":             {3, 3, 1, 0, "confirmed"},
		"a failure with a skip confirms": {3, 2, 1, 1, "confirmed"},
		"a partial pass is not tested":   {3, 2, 0, 1, "not-tested"},
		"nothing executed is not tested": {3, 0, 0, 3, "not-tested"},
		"an empty suite is not tested":   {0, 0, 0, 0, "not-tested"},
	} {
		receipt, run := admittedFor(t, test.discovered, test.executed, test.failed, test.skipped, executorClassProtectedWorker)
		result, err := evaluateAdmittedReceipt(ctx, binary, receipt, run)
		if err != nil || result.Status != "accepted" || result.Result != test.want {
			t.Errorf("%s: %+v, %v", name, result, err)
		}
	}
	// A receipt for another candidate than the one the host's run record names is Chronwarden's refusal (stale: the claimed subject is no longer the observed one), not the host's.
	receipt, run := admittedFor(t, 3, 3, 0, 0, executorClassProtectedWorker)
	run.CommitSHA = strings.Repeat("9", 40)
	if result, err := evaluateAdmittedReceipt(ctx, binary, receipt, run); err != nil || result.Status != "rejected" || result.Code != "stale" {
		t.Errorf("a receipt for another head: %+v, %v", result, err)
	}
}
