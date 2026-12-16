package workerapi

import (
	"slices"
	"strings"
	"testing"
)

func lines(events ...string) []byte { return []byte(strings.Join(events, "\n") + "\n") }

const pkgOne = "example.com/m/guard"

func event(action, test string) string {
	if test == "" {
		return `{"Action":"` + action + `","Package":"` + pkgOne + `"}`
	}
	return `{"Action":"` + action + `","Package":"` + pkgOne + `","Test":"` + test + `"}`
}

func TestGoTestOutcomesReadsOnlyTheRequiredTopLevelTests(t *testing.T) {
	required := []string{"TestOne", "TestTwo", "TestThree"}
	output := lines(event("run", "TestOne"), event("output", "TestOne"), event("pass", "TestOne"),
		event("run", "TestTwo"), event("run", "TestTwo/sub"), event("fail", "TestTwo/sub"), event("fail", "TestTwo"),
		event("run", "TestThree"), event("skip", "TestThree"), event("fail", ""))
	got, err := GoTestOutcomes(output, required)
	if err != nil {
		t.Fatal(err)
	}
	want := []ExecutionTestOutcome{{ID: "TestOne", Status: ExecutionPassed}, {ID: "TestTwo", Status: ExecutionFailed},
		{ID: "TestThree", Status: ExecutionSkipped}}
	if !slices.Equal(got, want) {
		t.Fatalf("outcomes = %v, want %v", got, want)
	}
}

func TestGoTestOutcomesTreatsATestThatNeverFinishedAsFailedOnlyUnderAFailedPackage(t *testing.T) {
	required := []string{"TestOne", "TestTwo"}
	// A panic mid-test: TestTwo started and the package failed. A build failure: nothing started, only an import-path event.
	for name, output := range map[string][]byte{
		"panic": lines(event("run", "TestOne"), event("pass", "TestOne"), event("run", "TestTwo"), event("fail", "")),
		"build failure": lines(`{"ImportPath":"example.com/m/guard [example.com/m/guard.test]","Action":"build-fail"}`,
			event("fail", "")),
	} {
		got, err := GoTestOutcomes(output, required)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got[1].Status != ExecutionFailed {
			t.Errorf("%s: a test that never finished under a failed package = %v, want failed", name, got[1])
		}
	}
	// Under a passing package the same silence means the oracle was bypassed, for example by os.Exit(0) in a TestMain.
	if _, err := GoTestOutcomes(lines(event("run", "TestOne"), event("pass", "TestOne"), event("pass", "")), required); err == nil {
		t.Error("a passing package with a required test missing was accepted")
	}
	if _, err := GoTestOutcomes(lines(event("pass", "")), required); err == nil {
		t.Error("a passing package with no test events was accepted")
	}
}

func TestGoTestOutcomesRefusesIncompleteOrInconsistentOutput(t *testing.T) {
	required := []string{"TestOne"}
	ok := []string{event("run", "TestOne"), event("pass", "TestOne")}
	cases := map[string][]byte{
		"empty":              nil,
		"no package result":  lines(ok...),
		"not json":           []byte("=== RUN TestOne\n--- PASS: TestOne\nPASS\n"),
		"truncated":          []byte(`{"Action":"run","Package":"x","Test":"TestOne"`),
		"unrequested test":   lines(append(ok, event("run", "TestOther"), event("pass", "TestOther"), event("pass", ""))...),
		"repeated result":    lines(append(ok, event("pass", "TestOne"), event("pass", ""))...),
		"repeated package":   lines(append(ok, event("pass", ""), event("pass", ""))...),
		"result without run": lines(event("pass", "TestOne"), event("pass", "")),
		"second package":     lines(append(ok, `{"Action":"pass","Package":"example.com/m/other"}`)...),
	}
	for name, output := range cases {
		if got, err := GoTestOutcomes(output, required); err == nil {
			t.Errorf("%s: accepted as %v", name, got)
		}
	}
}

func TestOracleDigestCoversEveryField(t *testing.T) {
	base := ExecutionOracle{Repository: "github.com/a/b", CheckID: "c", FindingLineage: "l", Runner: "go-test",
		Path: "x_test.go", Intent: "i", Tests: []string{"TestA"}, Content: []byte("func TestA(")}
	digest := OracleDigest(base)
	if len(digest) != 64 || digest != OracleDigest(base) {
		t.Fatalf("digest %q is not a stable SHA-256", digest)
	}
	for name, change := range map[string]func(*ExecutionOracle){
		"repository": func(o *ExecutionOracle) { o.Repository = "github.com/a/c" }, "check": func(o *ExecutionOracle) { o.CheckID = "d" },
		"lineage": func(o *ExecutionOracle) { o.FindingLineage = "m" }, "runner": func(o *ExecutionOracle) { o.Runner = "r" },
		"path": func(o *ExecutionOracle) { o.Path = "y_test.go" }, "intent": func(o *ExecutionOracle) { o.Intent = "j" },
		"tests": func(o *ExecutionOracle) { o.Tests = []string{"TestB"} }, "content": func(o *ExecutionOracle) { o.Content = []byte("func TestB(") },
	} {
		changed := base
		changed.Tests = slices.Clone(base.Tests)
		change(&changed)
		if OracleDigest(changed) == digest {
			t.Errorf("changing %s did not change the digest", name)
		}
	}
}

// The host keys a captured artifact by the digest of its output, so a run that executed nothing must not print the
// same bytes for every receipt: the second one would be refused for good.
func TestNotTestedOutputDiffersPerReceiptAndStillMeansEverythingSkipped(t *testing.T) {
	tests := []string{"TestOne", "TestTwo"}
	first, second := NotTestedOutput("receipt-a", tests), NotTestedOutput("receipt-b", tests)
	if string(first) == string(second) {
		t.Fatal("two receipts produced the same NOT_TESTED output")
	}
	for _, output := range [][]byte{first, second} {
		outcomes, err := GoTestOutcomes(output, tests)
		if err != nil || len(outcomes) != len(tests) {
			t.Fatalf("not a whole run: %v %v", outcomes, err)
		}
		for _, outcome := range outcomes {
			if outcome.Status != ExecutionSkipped {
				t.Fatalf("%s is %s, want skipped", outcome.ID, outcome.Status)
			}
		}
	}
}
