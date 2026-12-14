package benchmark

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseCodexUsageSumsTurnCompleted(t *testing.T) {
	jsonl := `{"type":"thread.started","thread_id":"t"}
not json from a diagnostic
{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":40,"output_tokens":7}}
{"type":"item.completed","item":{"type":"agent_message","text":"done"}}
{"type":"turn.completed","usage":{"input_tokens":50,"cached_input_tokens":10,"output_tokens":3}}
`
	got := ParseCodexUsage([]byte(jsonl))
	if got != (Usage{InputTokens: 150, CachedInputTokens: 50, OutputTokens: 10, Turns: 2}) {
		t.Fatalf("usage = %+v", got)
	}
	if ParseCodexUsage([]byte("{}\n")).Turns != 0 {
		t.Fatal("an output without turn.completed reported usage")
	}
}

func TestReadCaseFileProtocols(t *testing.T) {
	for name, want := range map[string][]DirectStep{
		"small-fix.json":          {{Fresh: true, Measured: true}},
		"requirement-change.json": {{Fresh: true, Measured: true}, {Fresh: false, Measured: true}},
		"knowledge-reuse.json":    {{Fresh: true, Measured: false}, {Fresh: true, Measured: true}},
	} {
		item, err := ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", name))
		if err != nil {
			t.Fatal(err)
		}
		steps := item.DirectSteps()
		for index := range steps {
			if steps[index].Task == "" {
				t.Fatalf("%s step %d has no task", name, index)
			}
			steps[index].Task = ""
		}
		if !slices.Equal(steps, want) {
			t.Fatalf("%s steps = %+v", name, steps)
		}
	}
	requirement, _ := ReadCaseFile(filepath.Join("..", "..", "benchmarks", "cases-v1", "requirement-change.json"))
	steps := requirement.DirectSteps()
	if steps[0].Task != requirement.InitialTask || steps[1].Task != requirement.ChangedTask {
		t.Fatal("requirement change does not run the initial then the changed task")
	}
}

func TestReadCaseFileRefusesEscapingHiddenTest(t *testing.T) {
	name := filepath.Join(t.TempDir(), "case.json")
	data := `{"case_id":"c","corpus_version":"v","task":"t","hidden_acceptance_tests":{"../x_test.go":"package x"}}`
	if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCaseFile(name); err == nil || !strings.Contains(err.Error(), "repository-relative") {
		t.Fatalf("err = %v", err)
	}
}

func TestWriteHiddenTestsAndOwnedPaths(t *testing.T) {
	item := CaseFile{HiddenTests: map[string]string{"pricing/a_test.go": "package pricing\n",
		"orders/b_test.go": "package orders\n", "pricing/c_test.go": "package pricing\n"}}
	dir := t.TempDir()
	if err := item.WriteHiddenTests(dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "orders", "b_test.go"))
	if err != nil || string(data) != "package orders\n" {
		t.Fatalf("hidden test = %q, %v", data, err)
	}
	if owned := item.OwnedPaths(); !slices.Equal(owned, []string{"orders/", "pricing/"}) {
		t.Fatalf("owned = %v", owned)
	}
}

func TestSingleProducerPlanShape(t *testing.T) {
	item := CaseFile{CaseID: "small-fix", Task: "Fix it.", HiddenTests: map[string]string{"pricing/x_test.go": ""}}
	data, err := json.Marshal(item.SingleProducerPlan("p1", "r1"))
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		MaxParallel int `json:"max_parallel"`
		Units       []struct {
			Key, Kind, Instructions string
			AgentID                 string   `json:"agent_id"`
			DependsOn               []string `json:"depends_on"`
			Owns                    []string
		}
	}
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	var shape []string
	for _, unit := range plan.Units {
		shape = append(shape, unit.Key+":"+unit.Kind+":"+unit.AgentID+":"+strings.Join(unit.DependsOn, ","))
	}
	want := []string{"produce:produce:p1:", "review:review:r1:produce", "integrate:integrate::review",
		"review-integrated:review:r1:integrate"}
	if plan.MaxParallel != 1 || !slices.Equal(shape, want) || !slices.Equal(plan.Units[0].Owns, []string{"pricing/"}) ||
		plan.Units[0].Instructions != "Fix it." {
		t.Fatalf("plan = %s", data)
	}
}

func TestDirectResultAndAcceptance(t *testing.T) {
	item := CaseFile{CaseID: "small-fix", CorpusVersion: "2026-12-09.1"}
	provider := Provider{ID: "codex-cli", Version: "0.173.0"}
	base := strings.Repeat("a", 40)
	runs := []Usage{{InputTokens: 10, CachedInputTokens: 4, OutputTokens: 2, Turns: 1}, {InputTokens: 5, Turns: 1}}
	result := DirectResult(item, base, provider, 12.5, runs, "c0ffee")
	Acceptance{Output: "FAIL pricing"}.Record(&result)
	if problems := result.Validate(); len(problems) > 0 {
		t.Fatal(problems)
	}
	m := result.Measurements
	if *m.InputTokens != 15 || *m.CachedInputTokens != 4 || *m.OutputTokens != 2 || *m.AgentRuns != 2 ||
		*m.AcceptanceMet != 0 || *m.AcceptanceCriteria != 1 ||
		!strings.HasSuffix(result.Outcome, "hidden acceptance fail") {
		t.Fatalf("result = %+v", result)
	}
	unknown := DirectResult(item, base, provider, 1, []Usage{{InputTokens: 3, Turns: 1}, {}}, "c0ffee")
	if unknown.Measurements.InputTokens != nil {
		t.Fatal("a run without usage left a partial token sum")
	}
}

func TestGovernedHeaderReadsCandidateAndProviders(t *testing.T) {
	report := `{"graph_id":"g","status":"completed","units":[
	{"kind":"produce","candidate":"p","providers":["codex 0.173.0"]},
	{"kind":"review","providers":["claude 2.1.330"]},
	{"kind":"integrate","candidate":"integrated","providers":[]},
	{"kind":"review","providers":["claude 2.1.330"]}]}`
	item := CaseFile{CaseID: "small-fix", CorpusVersion: "v"}
	header, candidate, err := GovernedHeader([]byte(report), item, strings.Repeat("b", 40))
	if err != nil {
		t.Fatal(err)
	}
	want := []Provider{{ID: "codex", Version: "0.173.0"}, {ID: "claude", Version: "2.1.330"}}
	if candidate != "integrated" || !slices.Equal(header.Providers, want) || header.Mode != ModeZenchronSingle ||
		header.Stage != StageCandidate {
		t.Fatalf("header = %+v, candidate %q", header, candidate)
	}
	if _, err := FromDeliveryReport([]byte(report), header); err != nil {
		t.Fatal(err)
	}
}

// A candidate that turns a hidden-test directory into a symbolic link cannot make the tests land outside the checkout.
func TestWriteHiddenTestsStaysInsideTheCheckout(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "pricing")); err != nil {
		t.Fatal(err)
	}
	item := CaseFile{HiddenTests: map[string]string{"pricing/hidden_test.go": "package pricing\n"}}
	if err := item.WriteHiddenTests(dir); err == nil {
		t.Fatal("hidden tests were written through a symbolic link")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("files escaped the checkout: %v", entries)
	}
}

// #970: a hidden test the Go toolchain would ignore is refused before any provider work.
func TestReadCaseFileRefusesHiddenTestsGoWouldIgnore(t *testing.T) {
	body := "package pricing\n\nimport \"testing\"\n\nfunc TestHidden(t *testing.T) {}\n"
	for name, test := range map[string]struct {
		file, content string
		valid         bool
	}{
		"normal":            {"pricing/hidden_acceptance_test.go", body, true},
		"underscore prefix": {"pricing/_hidden_acceptance_test.go", body, false},
		"dot prefix":        {"pricing/.hidden_acceptance_test.go", body, false},
		"not a test file":   {"pricing/hidden_acceptance.go", body, false},
		"other GOOS":        {"pricing/hidden_plan9_test.go", body, false},
		"build constraint":  {"pricing/hidden_acceptance_test.go", "//go:build ignore\n\n" + body, false},
		"underscore dir":    {"_pricing/hidden_acceptance_test.go", body, false},
		"testdata dir":      {"pricing/testdata/hidden_acceptance_test.go", body, false},
		"no test function":  {"pricing/hidden_acceptance_test.go", "package pricing\n\nfunc helper() {}\n", false},
		"lower-case name":   {"pricing/hidden_acceptance_test.go", strings.Replace(body, "TestHidden", "Testhidden", 1), false},
		"own TestMain": {"pricing/hidden_acceptance_test.go",
			body + "\nfunc TestMain(m *testing.M) {\n\tm.Run()\n}\n", false},
	} {
		data, err := json.Marshal(map[string]any{"case_id": "c", "corpus_version": "v1", "task": "t",
			"hidden_acceptance_tests": map[string]string{test.file: test.content}})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "case.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadCaseFile(path); (err == nil) != test.valid {
			t.Errorf("%s: err = %v, want valid %v", name, err, test.valid)
		}
	}
}
