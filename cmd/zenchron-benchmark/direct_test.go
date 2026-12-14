package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/benchmark"
)

// The unfixed fixture fails the small-fix hidden test, so acceptance must report it with the failing output.
func TestAcceptanceRunsHiddenTestsOnACommit(t *testing.T) {
	item, err := benchmark.ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", "small-fix.json"))
	if err != nil {
		t.Fatal(err)
	}
	repository := filepath.Join(t.TempDir(), "repo")
	base, err := freshRepository(filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1"), repository)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := acceptance(repository, base, item)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Passed || !strings.Contains(outcome.Output, "go test") || !strings.Contains(outcome.Output, "FAIL") {
		t.Fatalf("outcome = %+v", outcome)
	}
}

// The same fixture always gives the same base commit, so separate runs are comparable.
func TestFreshRepositoryBaseIsReproducible(t *testing.T) {
	fixture := filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1")
	first, err := freshRepository(fixture, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second, err := freshRepository(fixture, t.TempDir())
	if err != nil || first != second || len(first) != 40 {
		t.Fatalf("bases %q and %q, %v", first, second, err)
	}
}

// #970: acceptance confirms with the toolchain that every hidden test file is part of the run, so a case that
// bypasses ReadCaseFile cannot pass on an ignored test.
func TestAcceptanceRefusesHiddenTestsTheToolchainIgnores(t *testing.T) {
	item, err := benchmark.ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", "small-fix.json"))
	if err != nil {
		t.Fatal(err)
	}
	ignored := map[string]string{}
	for file, content := range item.HiddenTests {
		ignored[filepath.Join(filepath.Dir(file), "_"+filepath.Base(file))] = content
	}
	item.HiddenTests = ignored
	repository := filepath.Join(t.TempDir(), "repo")
	base, err := freshRepository(filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1"), repository)
	if err != nil {
		t.Fatal(err)
	}
	if outcome, err := acceptance(repository, base, item); err == nil {
		t.Fatalf("acceptance = %+v, want an error naming the ignored test", outcome)
	}
}

// A candidate whose packages do not load fails acceptance; it does not abort the benchmark run.
func TestAcceptanceRecordsABrokenCandidateAsFailed(t *testing.T) {
	item, err := benchmark.ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", "small-fix.json"))
	if err != nil {
		t.Fatal(err)
	}
	repository := filepath.Join(t.TempDir(), "repo")
	if _, err := freshRepository(filepath.Join("..", "..", "benchmarks", "fixtures", "shop-v1"), repository); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repository, "pricing", "zz.go"), []byte("package other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate, err := commitAll(repository, "broken")
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := acceptance(repository, candidate, item)
	if err != nil || outcome.Passed {
		t.Fatalf("acceptance = %+v, %v; want a recorded failure", outcome, err)
	}
}
