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
// new one fails the test instead of passing silently.

// knownDivergences are the cases where the two rules differ on purpose or by an open question, keyed by what makes the
// pair special.
var knownDivergences = map[string]string{
	"unknown-provider": "Go compares provider strings, so a profile with no provider is 'different' from one with a provider; " +
		"Chronwarden treats unknown provenance as never satisfying a dimension that names it (fail closed). Unreachable today: " +
		"validAgentProvider refuses an empty provider when a profile is stored. It matters only if the Go rule is ever handed a " +
		"profile snapshot without provenance, and then Chronwarden's answer is the safe one.",
}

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
	wire := map[string]string{independenceProvider: "provider", independenceVendorFamily: "vendor-family"}
	checked, divergences := 0, map[string]int{}
	for _, producer := range profiles {
		for _, reviewer := range profiles {
			for _, subset := range subsets {
				required := make([]string, 0, len(subset))
				for _, dimension := range subset {
					required = append(required, wire[dimension])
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
				if goSays == chronwardenSays {
					continue
				}
				// Unknown provenance is the one documented difference: it only arises when exactly one side lacks a provider.
				if (producer.Provider == "") != (reviewer.Provider == "") && len(subset) != 0 && goSays && !chronwardenSays {
					divergences["unknown-provider"]++
					continue
				}
				t.Errorf("%s: Go says independent=%t, Chronwarden says %q (%+v)", name, goSays, result.Standing, result.Problems)
			}
		}
	}
	for key := range divergences {
		if _, listed := knownDivergences[key]; !listed {
			t.Errorf("divergence %q is not documented", key)
		}
	}
	t.Logf("compared %d cases; documented divergences: %v", checked, divergences)
	if checked != len(profiles)*len(profiles)*len(subsets) {
		t.Fatalf("compared %d cases", checked)
	}
}
