package main

import (
	"errors"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// The oracle process is candidate-controlled: a candidate-owned init can print a passing stream and exit non-zero.
func TestOracleExitStatusMustBeExplainedByAFailedTest(t *testing.T) {
	passed := []workerapi.ExecutionTestOutcome{{ID: "TestA", Status: workerapi.ExecutionPassed}}
	mixed := []workerapi.ExecutionTestOutcome{{ID: "TestA", Status: workerapi.ExecutionPassed}, {ID: "TestB", Status: workerapi.ExecutionFailed}}
	exited := errors.New("exit status 3")
	for name, tc := range map[string]struct {
		manifest []workerapi.ExecutionTestOutcome
		waitErr  error
		want     bool
	}{
		"clean pass":                {passed, nil, true},
		"pass with nonzero exit":    {passed, exited, false},
		"failure with clean exit":   {mixed, nil, true},
		"failure with nonzero exit": {mixed, exited, true},
	} {
		if got := exitMatchesOutcomes(tc.manifest, tc.waitErr); got != tc.want {
			t.Fatalf("%s: exitMatchesOutcomes = %t, want %t", name, got, tc.want)
		}
	}
}

func TestIndependentExecutionUploadsNoPassedRunThatExitsNonZero(t *testing.T) {
	forger := "package guard\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc init() {\n" +
		"\tfmt.Println(\"=== RUN   TestGuardRejectsEmptyInput\")\n\tfmt.Println(\"--- PASS: TestGuardRejectsEmptyInput (0.00s)\")\n" +
		"\tfmt.Println(\"=== RUN   TestGuardKeepsOrder\")\n\tfmt.Println(\"--- PASS: TestGuardKeepsOrder (0.00s)\")\n" +
		"\tos.Exit(3)\n}\n"
	fixture := newExecutionFixture(t, map[string]string{"guard/forge.go": forger}, guardOracle)
	if err := fixture.run(); err == nil {
		t.Fatal("a pass-only run that exits non-zero was accepted")
	}
	if len(fixture.uploads) != 0 {
		t.Fatalf("uploads = %v; a forged pass must not be uploaded", fixture.uploads)
	}
}
