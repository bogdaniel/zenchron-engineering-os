package workerapi

import (
	"slices"
	"strings"
	"testing"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

func TestClassifyChangeDomains(t *testing.T) {
	for _, test := range []struct {
		name    string
		files   []string
		goLines map[string][]string
		want    []RiskDomain
	}{
		{"documentation only", []string{"README.md", "docs/features/x.md", "docs/screenshots/a.png"}, nil, nil},
		{"delegated merge gate", []string{"cmd/zenchron/delegated_merge.go"}, nil,
			[]RiskDomain{{RiskSecurity, "cmd/zenchron/delegated_merge.go"}}},
		{"publication", []string{"cmd/zenchron/agent_run_publication.go"}, nil,
			[]RiskDomain{{RiskSecurity, "cmd/zenchron/agent_run_publication.go"}}},
		{"migration and state", []string{"db/migrations/001_init.sql", "cmd/zenchron/state.go"}, nil,
			[]RiskDomain{{RiskPersistence, "cmd/zenchron/state.go"}}},
		{"concurrency by changed line", []string{"cmd/zenchron/runs.go"},
			map[string][]string{"cmd/zenchron/runs.go": {"\tgo func() {"}},
			[]RiskDomain{{RiskConcurrency, "cmd/zenchron/runs.go"}}},
		{"ci and policy files", []string{".github/workflows/ci.yml", "AGENTS.md"}, nil,
			[]RiskDomain{{RiskCIPolicy, ".github/workflows/ci.yml"}}},
		{"unclassified code is unknown", []string{"README.md", "cmd/zenchron/layout.go"}, nil,
			[]RiskDomain{{RiskUnknown, "cmd/zenchron/layout.go"}}},
		{"a comment saying go is not concurrency", []string{"cmd/zenchron/oauth.go"},
			map[string][]string{"cmd/zenchron/oauth.go": {"// we go on", "x := category"}},
			[]RiskDomain{{RiskSecurity, "cmd/zenchron/oauth.go"}}},
	} {
		if got := ClassifyChange(test.files, test.goLines); !slices.Equal(got, test.want) {
			t.Errorf("%s: ClassifyChange() = %v, want %v", test.name, got, test.want)
		}
	}
}

// #1024: a changed path the record cannot carry (over-long, or with a backslash) still classifies the change, but is
// left out of the evidence, so the record stays valid and the worker's result is never refused for it.
func TestClassifyChangeKeepsUnrepresentablePathsOutOfEvidence(t *testing.T) {
	long := "src/auth/" + strings.Repeat("deep/", 60) + "Login.java"
	for name, file := range map[string]string{"300-byte path": long, "backslash": "cmd/auth\\login.go"} {
		domains := ClassifyChange([]string{file}, nil)
		risk := RiskVerification{Commit: testCommit, Domains: domains, Guard: GuardNotSelected, Reason: "off"}
		if !slices.Equal(domains, []RiskDomain{{Name: RiskSecurity}}) || !risk.Valid() {
			t.Errorf("%s: ClassifyChange() = %v, Valid() = %v; want security without a path, valid", name, domains,
				risk.Valid())
		}
	}
}

func TestRiskVerificationValid(t *testing.T) {
	valid := RiskVerification{Commit: testCommit, Domains: []RiskDomain{{RiskSecurity, "a/auth.go"}}, Guard: GuardKilled,
		Reason: "killed 1 of 1", Mutants: []GuardMutant{{File: "a/auth.go", Line: 3, Killed: true}}}
	if !valid.Valid() {
		t.Fatal("a consistent record is invalid")
	}
	mutate := func(change func(*RiskVerification)) RiskVerification {
		next := valid
		next.Domains, next.Mutants = slices.Clone(valid.Domains), slices.Clone(valid.Mutants)
		change(&next)
		return next
	}
	for name, risk := range map[string]RiskVerification{
		"unknown domain":   mutate(func(r *RiskVerification) { r.Domains[0].Name = "style" }),
		"duplicate domain": mutate(func(r *RiskVerification) { r.Domains = append(r.Domains, r.Domains[0]) }),
		"escaping path":    mutate(func(r *RiskVerification) { r.Domains[0].Path = "../secret" }),
		"absolute mutant":  mutate(func(r *RiskVerification) { r.Mutants[0].File = "/etc/passwd" }),
		"no commit":        mutate(func(r *RiskVerification) { r.Commit = "" }),
		"empty reason":     mutate(func(r *RiskVerification) { r.Reason = "" }),
		"long reason":      mutate(func(r *RiskVerification) { r.Reason = strings.Repeat("x", 301) }),
		"unknown outcome":  mutate(func(r *RiskVerification) { r.Guard = "maybe" }),
		"too many mutants": mutate(func(r *RiskVerification) {
			r.Mutants = slices.Repeat(r.Mutants, MaxGuardMutants+1)
		}),
		"killed with a survivor": mutate(func(r *RiskVerification) { r.Mutants[0].Killed = false }),
		"survived without one":   mutate(func(r *RiskVerification) { r.Guard = GuardSurvived }),
		"not selected but ran":   mutate(func(r *RiskVerification) { r.Guard = GuardNotSelected }),
		"killed and timed out":   mutate(func(r *RiskVerification) { r.Mutants[0].TimedOut = true }),
		"line before the file":   mutate(func(r *RiskVerification) { r.Mutants[0].Line = 0 }),
		"survived by a time-out": mutate(func(r *RiskVerification) {
			r.Guard, r.Mutants[0] = GuardSurvived, GuardMutant{File: "a.go", Line: 1, TimedOut: true}
		}),
	} {
		if risk.Valid() {
			t.Errorf("%s: Valid() = true", name)
		}
	}
	if !ValidAttemptPhases([]AttemptPhase{{Name: PhaseVerification}, {Name: PhaseMutationGuard, Seconds: 2}}) {
		t.Error("the mutation guard phase is rejected")
	}
}
