//go:build chronwarden_integration

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// This test compares the Go reviewer-independence rule (policyObligations.independent) with the built Chronwarden
// binary's "review independence" over every producer, reviewer and dimension subset of a small profile matrix. It is
// observation only: no production code calls Chronwarden, and the Go rule stays the source of its own behaviour until an
// accepted Chronwarden release can replace it (#1038). Every disagreement must be listed below with its reason, so a
// any disagreement fails the test.

// chronwardenDimensionNames maps the policy dimensions to the wire names Chronwarden's request uses.
var chronwardenDimensionNames = map[string]string{independenceProvider: "provider", independenceVendorFamily: "vendor-family"}

func openCandidateBinary(t *testing.T) *chronwarden.Binary {
	t.Helper()
	path, tree := os.Getenv("CHRONWARDEN_BIN"), os.Getenv("CHRONWARDEN_PRODUCT_TREE")
	if path == "" || tree == "" {
		t.Skip("CHRONWARDEN_BIN and CHRONWARDEN_PRODUCT_TREE are not set")
	}
	target := map[string]string{"darwin/arm64": "aarch64-apple-darwin", "linux/amd64": "x86_64-unknown-linux-gnu"}[runtime.GOOS+"/"+runtime.GOARCH]
	if target == "" {
		t.Skipf("no Chronwarden release target for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The digest is computed from the supplied file: this proves compatibility, not provenance.
	binary, err := chronwarden.Open(ctx, path, chronwarden.Identity{Target: target, ProductTree: tree, SHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

func participantOf(profile agentProfile) chronwarden.Participant {
	return chronwarden.Participant{
		Actor:        chronwarden.Actor{ID: profile.ID, Kind: "agent"},
		Profile:      profile.ID,
		Provider:     profile.Provider,
		VendorFamily: vendorFamily(profile.Provider),
	}
}

// specIndependent is the independence rule written from the policy text: different actors, and for every named dimension
// both providers known and different (vendor family: both families known and different). Unknown provenance never
// satisfies a named dimension.
func specIndependent(producer, reviewer agentProfile, dimensions []string) bool {
	if producer.ID == reviewer.ID {
		return false
	}
	for _, dimension := range dimensions {
		switch dimension {
		case independenceProvider:
			if producer.Provider == "" || reviewer.Provider == "" || producer.Provider == reviewer.Provider {
				return false
			}
		case independenceVendorFamily:
			if producer.Provider == "" || reviewer.Provider == "" || vendorFamily(producer.Provider) == vendorFamily(reviewer.Provider) {
				return false
			}
		}
	}
	return true
}

func TestGoReviewerIndependenceAgreesWithTheCandidateBinary(t *testing.T) {
	binary := openCandidateBinary(t)
	profiles := []agentProfile{
		{ID: "codex-a", Provider: "codex-cli"},
		{ID: "codex-b", Provider: "codex-cli"},
		{ID: "claude-a", Provider: "claude-code"},
		{ID: "gemini-a", Provider: "gemini-cli"},
		{ID: "gemini-b", Provider: "gemini-cli"},
		{ID: "nameless-a"},
		{ID: "nameless-b"},
	}
	subsets := [][]string{nil, {independenceProvider}, {independenceVendorFamily}, {independenceProvider, independenceVendorFamily}}
	checked := 0
	for _, producer := range profiles {
		for _, reviewer := range profiles {
			for _, subset := range subsets {
				required := make([]string, 0, len(subset))
				for _, dimension := range subset {
					required = append(required, chronwardenDimensionNames[dimension])
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				result, err := chronwarden.EvaluateIndependence(ctx, binary, chronwarden.Independence{
					Request: "parity-1", RequiredDimensions: required, Reviewer: participantOf(reviewer),
					Authors: []chronwarden.LineageAuthor{{LineageID: "run-1", Participant: participantOf(producer)}},
				})
				cancel()
				name := fmt.Sprintf("producer %s reviewer %s dimensions %v", producer.ID, reviewer.ID, subset)
				if err != nil || result.Status != "accepted" {
					t.Fatalf("%s: %+v, %v", name, result, err)
				}
				checked++
				chronwardenSays := result.Standing == "independent"
				// The fail-closed invariant, stated from the policy and never from either implementation: a reviewer
				// who is the producer, or whose provenance for a named dimension is unknown or equal to the producer's,
				// is never independent. This holds even where Go and Chronwarden agree, so a regression that both make
				// cannot pass.
				if want := specIndependent(producer, reviewer, subset); chronwardenSays != want {
					t.Errorf("%s: Chronwarden says independent=%t, the policy requires %t (%q)", name, chronwardenSays, want, result.Standing)
				}
				goSays := policyObligations{MinReviews: 1, Independence: subset}.independent(producer, reviewer)
				if goSays != chronwardenSays {
					t.Errorf("%s: Go says independent=%t, Chronwarden says %q (%+v)", name, goSays, result.Standing, result.Problems)
				}
			}
		}
	}
	t.Logf("compared %d cases", checked)
	if checked != len(profiles)*len(profiles)*len(subsets) {
		t.Fatalf("compared %d cases", checked)
	}
}

// hostileIndependence is a reviewer and its producers that the rule must refuse, except the control row, which the rule
// must accept so the candidate binary is shown to answer at all. delegatedBy names a producer the reviewer was delegated
// by; agentProfile has no delegation, so such a row is asserted on Chronwarden alone.
type hostileIndependence struct {
	name        string
	dimensions  []string
	reviewer    agentProfile
	producers   []agentProfile
	delegatedBy string
	independent bool
}

// TestHostileIndependenceInputsAreNeverIndependent checks the fail-closed rule directly from the policy text, not from the
// other implementation: a hostile pair must not be independent in the Go rule or in Chronwarden. Missing identities are
// refused by the request encoder before the binary runs, which also counts as not independent.
func TestHostileIndependenceInputsAreNeverIndependent(t *testing.T) {
	binary := openCandidateBinary(t)
	codex := agentProfile{ID: "codex-a", Provider: "codex-cli"}
	claude := agentProfile{ID: "claude-a", Provider: "claude-code"}
	cases := []hostileIndependence{
		{name: "control: distinct providers", dimensions: []string{independenceProvider, independenceVendorFamily},
			reviewer: claude, producers: []agentProfile{codex}, independent: true},
		{name: "unknown provenance on the producer", dimensions: []string{independenceProvider},
			reviewer: claude, producers: []agentProfile{{ID: "nameless-a"}}},
		{name: "unknown provenance on the reviewer", dimensions: []string{independenceVendorFamily},
			reviewer: agentProfile{ID: "nameless-b"}, producers: []agentProfile{codex}},
		{name: "missing producer identity", dimensions: []string{independenceProvider},
			reviewer: claude, producers: []agentProfile{{ID: "", Provider: "codex-cli"}}},
		{name: "producer equal to reviewer ignoring case", dimensions: []string{independenceProvider},
			reviewer: agentProfile{ID: "Codex-A", Provider: "codex-cli"}, producers: []agentProfile{codex}},
		{name: "producer equal to reviewer ignoring case, no dimensions", reviewer: agentProfile{ID: "Codex-A"}, producers: []agentProfile{{ID: "codex-a"}}},
		{name: "one of several producers conflicts", dimensions: []string{independenceProvider},
			reviewer: claude, producers: []agentProfile{{ID: "gemini-a", Provider: "gemini-cli"}, {ID: "claude-a", Provider: "claude-code"}}},
		{name: "reviewer delegated by the producer", dimensions: []string{independenceProvider},
			reviewer: claude, producers: []agentProfile{codex}, delegatedBy: codex.ID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.delegatedBy == "" {
				goSays := true
				for _, producer := range tc.producers {
					goSays = goSays && policyObligations{MinReviews: 1, Independence: tc.dimensions}.independent(producer, tc.reviewer)
				}
				if goSays != tc.independent {
					t.Errorf("Go rule independent=%t, want %t", goSays, tc.independent)
				}
			}
			reviewer := participantOf(tc.reviewer)
			reviewer.Actor.DelegatedBy = tc.delegatedBy
			authors := make([]chronwarden.LineageAuthor, 0, len(tc.producers))
			for i, producer := range tc.producers {
				authors = append(authors, chronwarden.LineageAuthor{LineageID: fmt.Sprintf("run-%d", i+1), Participant: participantOf(producer)})
			}
			required := make([]string, 0, len(tc.dimensions))
			for _, dimension := range tc.dimensions {
				required = append(required, chronwardenDimensionNames[dimension])
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := chronwarden.EvaluateIndependence(ctx, binary, chronwarden.Independence{
				Request: "hostile-1", RequiredDimensions: required, Reviewer: reviewer, Authors: authors,
			})
			chronwardenSays := err == nil && result.Status == "accepted" && result.Standing == "independent"
			if chronwardenSays != tc.independent {
				t.Errorf("Chronwarden independent=%t (standing %q, err %v), want %t", chronwardenSays, result.Standing, err, tc.independent)
			}
		})
	}
}
