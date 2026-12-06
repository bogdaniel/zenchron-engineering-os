package main

import (
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// The result shape the discovery contract shows an agent must be exactly the shape admission accepts, including the
// optional objective suggestions. A real agent placed "objectives" at the top level when the contract only described
// it in prose, and the whole result was refused.
func TestDiscoveryContractExampleIsAnAcceptedResult(t *testing.T) {
	fence := "```" + workerapi.ResultFence + "\n"
	start := strings.Index(discoveryContract, fence)
	end := strings.Index(discoveryContract[start+len(fence):], "```")
	if start < 0 || end < 0 {
		t.Fatal("the discovery contract has no result example")
	}
	example := discoveryContract[start+len(fence) : start+len(fence)+end]
	result, err := parseUnitResult(strings.ReplaceAll(example, "<entry id>", "e1"))
	if err != nil || result.Discovery == nil || len(result.Discovery.Objectives) != 1 {
		t.Fatalf("the contract's example is not an accepted discovery result: %v", err)
	}
}

// #700: discovery records what the product sells or contains, not only features, so later stages keep the domain.
func TestDiscoveryContractCapturesBusinessContext(t *testing.T) {
	if !strings.Contains(discoveryContract, "what the product is, sells or contains") ||
		!strings.Contains(discoveryContract, "non_functional requirement stating the product's") {
		t.Fatal("the discovery contract does not ask for the product's domain and content as a requirement")
	}
}
