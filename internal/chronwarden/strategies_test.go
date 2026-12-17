package chronwarden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	strategiesFixtureDir = "testdata/fixtures/verification-strategies"
	strategyHead         = "0123456789abcdef0123456789abcdef01234567"
	strategyOtherHead    = "fedcba9876543210fedcba9876543210fedcba98"
	strategyPrefix       = "chronwarden/1\nrequest strategy-1\nstatus accepted\nmutation-spec 1 max-mutants 3\n"
)

// strategyCheck pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type strategyCheck struct {
	name    string
	request StrategyRequest
}

// requiredRequest is the common shape: a required guard on a classified security change with its verification passing.
func requiredRequest(sites int, evidence string, mutants ...MutantResult) StrategyRequest {
	return StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "required", ImpactStatus: "classified",
		Impact: []string{"security"}, Verification: "passed", GuardRun: "ran", GuardSites: sites, GuardEvidence: evidence, Mutants: mutants}
}

func killed(line int) MutantResult   { return MutantResult{"internal/auth/check.go", line, "killed"} }
func survived(line int) MutantResult { return MutantResult{"internal/auth/check.go", line, "survived"} }

func sharedStrategies() []strategyCheck {
	skipped := requiredRequest(0, strategyHead)
	skipped.GuardRun = "skipped"
	return []strategyCheck{
		{"security-domain-killed-passes", requiredRequest(2, strategyHead, killed(12), killed(40))},
		{"skipped-guard-under-required-is-refused", skipped},
		{"required-without-evidence-is-unable", requiredRequest(1, "")},
		{"evidence-for-another-head-is-unable", requiredRequest(1, strategyOtherHead, killed(12))},
		{"survivor-with-host-groups-is-survived", requiredRequest(1, strategyHead, survived(12))},
		{"timed-out-mutant-is-unsupported", requiredRequest(2, strategyHead, killed(12), MutantResult{"internal/auth/check.go", 40, "timed-out"})},
		{"survivor-beats-a-time-out", requiredRequest(2, strategyHead, MutantResult{"internal/auth/check.go", 12, "timed-out"}, survived(40))},
		{"unreached-mutant-budget-is-unsupported", requiredRequest(3, strategyHead, killed(12), killed(40))},
		{"missing-impact-status-selects-the-guard", StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "required",
			Verification: "passed", GuardRun: "ran", GuardSites: 1, GuardEvidence: ""}},
		{"mode-off-selects-nothing", StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "off", ImpactStatus: "classified",
			Impact: []string{"security"}, Verification: "passed", GuardRun: "ran", GuardSites: 1, GuardEvidence: strategyHead, Mutants: []MutantResult{survived(12)}}},
		{"no-risk-domain-selects-nothing", StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "required",
			ImpactStatus: "classified", Verification: "passed", GuardRun: "skipped"}},
		{"verification-failed-is-insufficient", StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "required",
			ImpactStatus: "classified", Impact: []string{"security"}, Verification: "failed", GuardRun: "skipped"}},
		{"verification-not-configured-is-unsupported", StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "required",
			ImpactStatus: "classified", Impact: []string{"security"}, Verification: "not-configured", GuardRun: "skipped"}},
		{"advisory-skipped-guard-never-blocks", StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "advisory",
			ImpactStatus: "classified", Impact: []string{"security"}, Verification: "passed", GuardRun: "skipped", GuardEvidence: strategyHead}},
	}
}

func strategyFixture(t *testing.T, name, extension string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(strategiesFixtureDir, name+extension))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// strategyResponse builds a substituted answer to strategy-1 with the given body lines.
func strategyResponse(lines ...string) []byte {
	return []byte(strategyPrefix + strings.Join(lines, "\n") + "\nend\n")
}

func TestSelectStrategiesEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedStrategies() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := strategyFixture(t, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEverySharedStrategyResponseParses(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(strategiesFixtureDir, "*.response"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("found %d responses, %v", len(paths), err)
	}
	for _, path := range paths {
		request, err := os.ReadFile(strings.TrimSuffix(path, ".response") + ".request")
		if err != nil {
			t.Fatal(err)
		}
		id := strings.TrimPrefix(strings.Split(string(request), "\n")[1], "request ")
		response, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseStrategies(response, id); err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
		}
	}
}

func TestSelectStrategiesAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedStrategies() {
		verdict, err := ParseStrategies(strategyFixture(t, shared.name, ".response"), shared.request.Request)
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if verdict.Status == "accepted" {
			if err := shared.request.admits(verdict); err != nil {
				t.Errorf("%s: not admitted: %v", shared.name, err)
			}
		}
	}
}

func TestSelectStrategiesRefusesBeforeExec(t *testing.T) {
	bad := func(edit func(*StrategyRequest)) StrategyRequest {
		request := requiredRequest(1, strategyHead, killed(12))
		edit(&request)
		return request
	}
	for name, request := range map[string]StrategyRequest{
		"short head":             bad(func(r *StrategyRequest) { r.Head = "abc" }),
		"unknown guard mode":     bad(func(r *StrategyRequest) { r.MutationGuard = "maybe" }),
		"unknown verification":   bad(func(r *StrategyRequest) { r.Verification = "ok" }),
		"unknown guard run":      bad(func(r *StrategyRequest) { r.GuardRun = "done" }),
		"too many guard sites":   bad(func(r *StrategyRequest) { r.GuardSites = 4 }),
		"ran without sites":      bad(func(r *StrategyRequest) { r.GuardSites = 0 }),
		"skipped with sites":     bad(func(r *StrategyRequest) { r.GuardRun = "skipped" }),
		"unknown impact status":  bad(func(r *StrategyRequest) { r.ImpactStatus = "maybe" }),
		"domains without status": bad(func(r *StrategyRequest) { r.ImpactStatus = ""; r.Impact = []string{"security"} }),
		"unknown domain":         bad(func(r *StrategyRequest) { r.Impact = []string{"payments"} }),
		"repeated domain":        bad(func(r *StrategyRequest) { r.Impact = []string{"security", "security"} }),
		"short evidence":         bad(func(r *StrategyRequest) { r.GuardEvidence = "abc" }),
		"absolute mutant path":   bad(func(r *StrategyRequest) { r.Mutants = []MutantResult{{"/etc/passwd", 1, "killed"}} }),
		"unknown mutant result":  bad(func(r *StrategyRequest) { r.Mutants = []MutantResult{{"a.go", 1, "maybe"}} }),
		"mutants beyond sites":   bad(func(r *StrategyRequest) { r.Mutants = []MutantResult{killed(1), killed(2)} }),
		"mutants without a run":  bad(func(r *StrategyRequest) { r.GuardRun = "skipped"; r.GuardSites = 0 }),
	} {
		if _, err := request.Encode(); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
}

func TestSelectStrategiesDoesNotAdmitAVerdictTheRequestDoesNotSupport(t *testing.T) {
	skipped := sharedStrategies()[1].request
	for name, c := range map[string]struct {
		request  StrategyRequest
		response []byte
	}{
		"a sufficient survivor under required": {requiredRequest(1, strategyHead, survived(12)),
			strategyResponse("strategy mutation domain-risk", "guard survived", "verdict sufficient", "reason killed")},
		"a killed guard with no mutants behind it": {requiredRequest(1, strategyHead),
			strategyResponse("strategy mutation domain-risk", "guard killed", "verdict sufficient", "reason killed")},
		"a skipped guard accepted as a verdict": {skipped,
			strategyResponse("strategy mutation domain-risk", "guard none", "verdict sufficient", "reason killed")},
		"unknown impact that selects nothing": {StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "required",
			Verification: "passed", GuardRun: "ran", GuardSites: 1, GuardEvidence: strategyHead, Mutants: []MutantResult{killed(12)}},
			strategyResponse("strategy none no-risk-domain", "verdict sufficient", "reason no-risk-domain")},
		"an advisory guard that blocks": {StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "advisory",
			ImpactStatus: "classified", Impact: []string{"security"}, Verification: "passed", GuardRun: "skipped"},
			strategyResponse("strategy mutation domain-risk", "guard none", "verdict insufficient", "reason survived")},
		"mode off that selects the guard": {StrategyRequest{Request: "strategy-1", Head: strategyHead, MutationGuard: "off",
			ImpactStatus: "classified", Impact: []string{"security"}, Verification: "passed", GuardRun: "skipped"},
			strategyResponse("strategy mutation domain-risk", "guard none", "verdict sufficient", "reason mode-not-gating")},
		"a verdict of unable for a killed guard on this head": {requiredRequest(1, strategyHead, killed(12)),
			strategyResponse("strategy mutation domain-risk", "guard killed", "verdict unable", "reason no-evidence-for-head")},
	} {
		verdict, err := ParseStrategies(c.response, c.request.Request)
		if err == nil && verdict.Status == "accepted" {
			err = c.request.admits(verdict)
		}
		if err == nil {
			t.Errorf("%s: admitted %+v", name, verdict)
		}
	}
}

func TestSelectStrategiesRefusesMalformedAnswers(t *testing.T) {
	for name, response := range map[string][]byte{
		"a missing mutation spec": []byte("chronwarden/1\nrequest strategy-1\nstatus accepted\nstrategy none mode-off\nverdict sufficient\nreason mode-off\nend\n"),
		"an unknown basis":        strategyResponse("strategy mutation whatever", "guard none", "verdict sufficient", "reason x"),
		"an unknown guard":        strategyResponse("strategy mutation domain-risk", "guard green", "verdict sufficient", "reason x"),
		"an unknown verdict":      strategyResponse("strategy none mode-off", "verdict maybe", "reason mode-off"),
		"a guard on no strategy":  strategyResponse("strategy none mode-off", "guard killed", "verdict sufficient", "reason mode-off"),
		"an extra line":           strategyResponse("strategy none mode-off", "verdict sufficient", "reason mode-off", "guard killed"),
		"a wrong echo":            []byte("chronwarden/1\nrequest strategy-2\nstatus accepted\nend\n"),
	} {
		if _, err := ParseStrategies(response, "strategy-1"); err == nil {
			t.Errorf("%s parsed", name)
		}
	}
}
