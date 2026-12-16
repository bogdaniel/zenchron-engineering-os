//go:build chronwarden_integration

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// chronwardenPolicyDigest is the digest of the policy record the real binary's fixtures use: schema 1, high unknown and
// medium defect thresholds, three roles, no independence, mutation guard off.
const chronwardenPolicyDigest = "d4a94ce69bf13855b08688b768c6de35911b1b0debf16700a11338c58f7707d2"

// openChronwardenBinary opens the built binary CHRONWARDEN_BIN against the product tree CHRONWARDEN_PRODUCT_TREE, as the
// internal/chronwarden real-binary tests do. The digest is the file's own, so this proves compatibility, not provenance.
func openChronwardenBinary(t *testing.T) *chronwarden.Binary {
	t.Helper()
	path, tree := os.Getenv("CHRONWARDEN_BIN"), os.Getenv("CHRONWARDEN_PRODUCT_TREE")
	if path == "" || tree == "" {
		t.Fatal("CHRONWARDEN_BIN and CHRONWARDEN_PRODUCT_TREE must be set")
	}
	target := map[string]string{"darwin/arm64": "aarch64-apple-darwin", "linux/amd64": "x86_64-unknown-linux-gnu"}[runtime.GOOS+"/"+runtime.GOARCH]
	if target == "" {
		t.Skipf("no Chronwarden release target for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	binary, err := chronwarden.Open(ctx, path, chronwarden.Identity{Target: target, ProductTree: tree, SHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

// TestRealChronwardenAdmitsEveryObligationOrigin runs the mapper's review through the real binary (#1087). Each origin the
// graph produces must be one the binary admits, and the decision must echo the candidate and the policy the frame pinned.
// Both obligations of the candidate block, because no cleared-obligation record names them.
func TestRealChronwardenAdmitsEveryObligationOrigin(t *testing.T) {
	binary := openChronwardenBinary(t)
	digest := sha256.Sum256([]byte("verification output"))
	graph := obligationMapGraph(
		graphMessage{ID: "carried-1", Type: messageFinding, From: "check", To: []string{"api"}, Commit: commit(4)},
		graphMessage{ID: "operator-1", Type: messageFinding, From: "operator", To: []string{"api"}, Commit: commit(5), Severity: "high"},
		graphMessage{ID: "verify-1", Type: messageFinding, From: zenchronSender, Title: verificationFindingTitle, Commit: commit(5),
			OutputDigest: hex.EncodeToString(digest[:])},
	)
	frame := obligationTestFrameFor(commit(5))
	frame.Policy = chronwarden.Policy{Schema: "1", MutationGuard: "off", SHA256: chronwardenPolicyDigest, PinnedSHA256: chronwardenPolicyDigest}
	frame.RequiredRoles = []string{"code-reviewer", "refutation", "independent-test"}
	frame.CompletedRoles = frame.RequiredRoles
	frame.UnknownBlocksAt, frame.DefectBlocksAt = "high", "medium"
	frame.Producer = &chronwarden.Actor{ID: "producer-app", Kind: "agent", DelegatedBy: "owner"}
	frame.Reviewers = []chronwarden.RoleIdentity{
		{Role: "code-reviewer", Actor: chronwarden.Actor{ID: "code-reviewer-app", Kind: "agent"}},
		{Role: "refutation", Actor: chronwarden.Actor{ID: "refutation-app", Kind: "agent"}},
		{Role: "independent-test", Actor: chronwarden.Actor{ID: "independent-test-app", Kind: "agent"}},
	}
	review := obligationReview(graph, commit(5), frame)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	decision, err := chronwarden.Decide(ctx, binary, review)
	if err != nil {
		t.Fatalf("the real binary refused the obligation origins: %v", err)
	}
	if decision.Status != "accepted" {
		t.Fatalf("decision = %+v, want accepted", decision)
	}
	for _, lineage := range []string{"carried-1", "operator-1"} {
		if !slices.Contains(decision.Blocking, lineage) {
			t.Fatalf("decision blocking = %v, want %s open", decision.Blocking, lineage)
		}
	}
}
