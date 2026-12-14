package benchmark

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validResult(mode string) Result {
	wall := 10.0
	runs := 1
	return Result{SchemaVersion: SchemaVersion, CorpusVersion: "v1", CaseID: "small-fix", Mode: mode, Stage: StageCandidate,
		BaseCommit: "0fb9e6f9", Providers: []Provider{{ID: "codex"}}, Outcome: "accepted", Source: "test",
		Measurements: Measurements{WallClockSeconds: &wall, AgentRuns: &runs}}
}

func TestResultValidationRefusesImpossibleRecords(t *testing.T) {
	negative, cached, input := -1.0, int64(5), int64(4)
	for name, change := range map[string]func(*Result){
		"negative":      func(r *Result) { r.Measurements.WallClockSeconds = &negative },
		"cached":        func(r *Result) { r.Measurements.CachedInputTokens, r.Measurements.InputTokens = &cached, &input },
		"mode":          func(r *Result) { r.Mode = "zenchron_best" },
		"base":          func(r *Result) { r.BaseCommit = "main" },
		"no source":     func(r *Result) { r.Source = "" },
		"no provider":   func(r *Result) { r.Providers = nil },
		"acceptance":    func(r *Result) { met := 2; r.Measurements.AcceptanceMet = &met },
		"wrong version": func(r *Result) { r.SchemaVersion = 2 },
	} {
		result := validResult(ModeDirectAgent)
		change(&result)
		if len(result.Validate()) == 0 {
			t.Errorf("%s: invalid result accepted", name)
		}
	}
}

// #971: a Git abbreviation may end at any hex digit, so odd lengths are valid.
func TestBaseCommitAcceptsAnyHexAbbreviationOf7To40(t *testing.T) {
	for _, length := range []int{6, 7, 8, 9, 39, 40, 41} {
		result := validResult(ModeDirectAgent)
		result.BaseCommit = strings.Repeat("a", length)
		valid := len(result.Validate()) == 0
		if valid != (length >= 7 && length <= 40) {
			t.Errorf("length %d: valid = %v", length, valid)
		}
	}
	for _, base := range []string{"abc123g", "abc 123", "-abc1234"} {
		result := validResult(ModeDirectAgent)
		result.BaseCommit = base
		if len(result.Validate()) == 0 {
			t.Errorf("%q accepted", base)
		}
	}
}

// Results of different stages, cases, bases or corpus versions are not compared, and unknown stays unknown.
func TestCompareRefusesNonComparableResultsAndKeepsUnknowns(t *testing.T) {
	a, b := validResult(ModeDirectAgent), validResult(ModeZenchronSingle)
	comparison, err := Compare(a, b)
	if err != nil || comparison.Rows[0].A != "10" || !strings.Contains(strings.Join(comparison.Unknown, ","), "input_tokens") {
		t.Fatalf("comparison = %+v, %v", comparison, err)
	}
	for name, change := range map[string]func(*Result){
		"stage":  func(r *Result) { r.Stage = StageDelivery },
		"case":   func(r *Result) { r.CaseID = "coupled-change" },
		"base":   func(r *Result) { r.BaseCommit = "abcdef12" },
		"corpus": func(r *Result) { r.CorpusVersion = "v2" },
	} {
		other := validResult(ModeZenchronSingle)
		change(&other)
		if _, err := Compare(a, other); err == nil || !strings.Contains(err.Error(), "not comparable") {
			t.Errorf("%s: compared, err %v", name, err)
		}
	}
}

func TestFromDeliveryReportKeepsReportUnknowns(t *testing.T) {
	header := validResult(ModeZenchronParallel)
	// Partial coverage: 3 of 9 runs reported usage, 0 reported cost, and human actions are incomplete.
	partial := []byte(`{"graph_id":"d979c325","status":"completed","pull_request_url":"https://github.com/acme/api/pull/1",
		"measurements":{"run_count":9,"attempt_count":12,"review_rounds":5,"findings":2,"max_concurrency":3,
		"input_tokens":100,"output_tokens":10,"runs_with_usage":3,"runs_with_cost":0,"human_actions":1,
		"human_actions_complete":false,"unknown":["cost_usd","supervision_minutes"]}}`)
	result, err := FromDeliveryReport(partial, header)
	notes := strings.Join(result.Notes, ",")
	if err != nil || *result.Measurements.AgentRuns != 9 || *result.Measurements.MaxConcurrency != 3 ||
		result.Measurements.InputTokens != nil || result.Measurements.HumanActions != nil || result.Measurements.CostUSD != nil ||
		result.Measurements.RemediationPasses != nil || !strings.Contains(notes, "reported by 3 of 9 runs") ||
		!strings.Contains(notes, "supervision_minutes") || !strings.Contains(result.Source, "d979c325") {
		t.Fatalf("partial report result = %+v, %v", result, err)
	}
	// Full coverage keeps the sums and the complete human-action count.
	full := []byte(`{"graph_id":"d979c325","status":"completed","measurements":{"run_count":2,"input_tokens":100,
		"output_tokens":10,"cached_input_tokens":60,"runs_with_usage":2,"runs_with_cached_input":2,"cost_usd":0.5,
		"runs_with_cost":2,"human_actions":1,"human_actions_complete":true}}`)
	result, err = FromDeliveryReport(full, header)
	if err != nil || *result.Measurements.InputTokens != 100 || *result.Measurements.CachedInputTokens != 60 ||
		*result.Measurements.CostUSD != 0.5 || *result.Measurements.HumanActions != 1 {
		t.Fatalf("full report result = %+v, %v", result, err)
	}
}

// The recorded #279 results are historical evidence: they stay valid and byte-identical. A correction is a new file
// with a note, never an edit (#815).
func TestHistoricalResultsAreValidAndUnchanged(t *testing.T) {
	for name, digest := range map[string]string{
		"279-direct-agent.json":          "fb16bde21834fb414b851a690ea711cafc7364f5529f042906d7416737e65944",
		"279-zenchron-all-attempts.json": "62f08382e8c70627b0e503e887f63a469a7fb11b9bde1fbd9569ddfea2145a0b",
		"279-zenchron-attempt-7.json":    "18be42859ed4e65f1bf47fd966cfab6dc333dd5e02ab7cdeba11e8260fca03fc",
	} {
		data, err := os.ReadFile(filepath.Join("..", "..", "benchmarks", "results", name))
		if err != nil {
			t.Fatal(err)
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
			t.Errorf("%s changed; historical results are immutable", name)
		}
		var result Result
		if err := json.Unmarshal(data, &result); err != nil || len(result.Validate()) > 0 {
			t.Errorf("%s: %v %v", name, err, result.Validate())
		}
	}
	var corpus Corpus
	data, err := os.ReadFile(filepath.Join("..", "..", "benchmarks", "corpus-v1.json"))
	if err != nil || json.Unmarshal(data, &corpus) != nil || len(corpus.Validate()) > 0 || len(corpus.Cases) != 8 {
		t.Fatalf("corpus: %v %v", err, corpus.Validate())
	}
}

// Usage coverage is judged over the runs that call a model when the report says how many there are.
func TestFromDeliveryReportJudgesUsageOverModelRuns(t *testing.T) {
	report := []byte(`{"graph_id":"g","status":"completed","measurements":{"run_count":4,"model_runs":3,
		"input_tokens":100,"output_tokens":10,"runs_with_usage":3}}`)
	result, err := FromDeliveryReport(report, validResult(ModeZenchronSingle))
	if err != nil || result.Measurements.InputTokens == nil || *result.Measurements.InputTokens != 100 {
		t.Fatalf("result = %+v, %v", result.Measurements, err)
	}
}
