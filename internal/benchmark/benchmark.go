// Package benchmark defines the versioned engineering-leverage benchmark (#815 capability 9, #25, #39, #56): a
// corpus of case classes, a result schema whose unrecorded measurements stay unknown, and a comparison that refuses
// results that are not comparable.
package benchmark

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SchemaVersion is the version of Result and Corpus; readers refuse others.
const SchemaVersion = 1

// Modes compared by the benchmark.
const (
	ModeDirectAgent      = "direct_agent"
	ModeZenchronSingle   = "zenchron_single"
	ModeZenchronAdaptive = "zenchron_adaptive"
	ModeZenchronParallel = "zenchron_parallel"
)

// Stages: the first independently verified publishable candidate, or delivery through publication and merge. Results of
// different stages are never compared, so coding time is not set against delivery time.
const (
	StageCandidate = "candidate"
	StageDelivery  = "delivery"
)

// Case is one benchmark task class with its protocol.
type Case struct {
	ID           string   `json:"id"`
	Class        string   `json:"class"`
	Title        string   `json:"title"`
	Protocol     string   `json:"protocol"`
	Acceptance   []string `json:"acceptance"`
	Verification []string `json:"verification"`
}

// Corpus is a versioned set of cases. A changed case needs a new version.
type Corpus struct {
	SchemaVersion int    `json:"schema_version"`
	Version       string `json:"version"`
	Cases         []Case `json:"cases"`
}

// Provider identifies an agent configuration used by a result.
type Provider struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	Model   string `json:"model,omitempty"`
}

// Measurements are raw values. A nil value was not recorded and is unknown, never zero.
type Measurements struct {
	WallClockSeconds     *float64 `json:"wall_clock_seconds"`
	ActiveSeconds        *float64 `json:"active_seconds"`
	WaitingSeconds       *float64 `json:"waiting_seconds"`
	OutageSeconds        *float64 `json:"outage_seconds"`
	InputTokens          *int64   `json:"input_tokens"`
	CachedInputTokens    *int64   `json:"cached_input_tokens"`
	OutputTokens         *int64   `json:"output_tokens"`
	TotalTokens          *int64   `json:"total_tokens"`
	CostUSD              *float64 `json:"cost_usd"`
	RunsWithCost         *int     `json:"runs_with_cost"`
	AgentRuns            *int     `json:"agent_runs"`
	Attempts             *int     `json:"attempts"`
	MaxConcurrency       *int     `json:"max_concurrency"`
	ReviewRounds         *int     `json:"review_rounds"`
	Findings             *int     `json:"findings"`
	RemediationPasses    *int     `json:"remediation_passes"`
	FullGraphRestarts    *int     `json:"full_graph_restarts"`
	ReusedCandidates     *int     `json:"reused_candidates"`
	IntegrationConflicts *int     `json:"integration_conflicts"`
	FinalReviewFindings  *int     `json:"final_review_findings"`
	EscapedDefects       *int     `json:"escaped_defects"`
	HumanActions         *int     `json:"human_actions"`
	DelegatedActions     *int     `json:"delegated_actions"`
	WorkerRelays         *int     `json:"worker_relays"`
	SupervisionMinutes   *float64 `json:"supervision_minutes"`
	AcceptanceCriteria   *int     `json:"acceptance_criteria"`
	AcceptanceMet        *int     `json:"acceptance_met"`
}

// Result is one measured run of a case in one mode. Source points at the evidence it was read from.
type Result struct {
	SchemaVersion int          `json:"schema_version"`
	CorpusVersion string       `json:"corpus_version"`
	CaseID        string       `json:"case_id"`
	Mode          string       `json:"mode"`
	Stage         string       `json:"stage"`
	BaseCommit    string       `json:"base_commit"`
	Providers     []Provider   `json:"providers"`
	Outcome       string       `json:"outcome"`
	Source        string       `json:"source"`
	Measurements  Measurements `json:"measurements"`
	// Notes record confounds and protocol deviations, such as order effects or approximate figures left unknown.
	Notes []string `json:"notes,omitempty"`
}

// metric is one named measurement, in the order comparisons print them.
type metric struct {
	name  string
	value func(Measurements) (string, bool)
}

func floatValue(field func(Measurements) *float64) func(Measurements) (string, bool) {
	return func(m Measurements) (string, bool) {
		value := field(m)
		if value == nil {
			return "", false
		}
		return strconv.FormatFloat(*value, 'f', -1, 64), *value >= 0
	}
}

func intValue[T int | int64](field func(Measurements) *T) func(Measurements) (string, bool) {
	return func(m Measurements) (string, bool) {
		value := field(m)
		if value == nil {
			return "", false
		}
		return strconv.FormatInt(int64(*value), 10), *value >= 0
	}
}

var metrics = []metric{
	{"wall_clock_seconds", floatValue(func(m Measurements) *float64 { return m.WallClockSeconds })},
	{"active_seconds", floatValue(func(m Measurements) *float64 { return m.ActiveSeconds })},
	{"waiting_seconds", floatValue(func(m Measurements) *float64 { return m.WaitingSeconds })},
	{"outage_seconds", floatValue(func(m Measurements) *float64 { return m.OutageSeconds })},
	{"input_tokens", intValue(func(m Measurements) *int64 { return m.InputTokens })},
	{"cached_input_tokens", intValue(func(m Measurements) *int64 { return m.CachedInputTokens })},
	{"output_tokens", intValue(func(m Measurements) *int64 { return m.OutputTokens })},
	{"total_tokens", intValue(func(m Measurements) *int64 { return m.TotalTokens })},
	{"cost_usd", floatValue(func(m Measurements) *float64 { return m.CostUSD })},
	{"runs_with_cost", intValue(func(m Measurements) *int { return m.RunsWithCost })},
	{"agent_runs", intValue(func(m Measurements) *int { return m.AgentRuns })},
	{"attempts", intValue(func(m Measurements) *int { return m.Attempts })},
	{"max_concurrency", intValue(func(m Measurements) *int { return m.MaxConcurrency })},
	{"review_rounds", intValue(func(m Measurements) *int { return m.ReviewRounds })},
	{"findings", intValue(func(m Measurements) *int { return m.Findings })},
	{"remediation_passes", intValue(func(m Measurements) *int { return m.RemediationPasses })},
	{"full_graph_restarts", intValue(func(m Measurements) *int { return m.FullGraphRestarts })},
	{"reused_candidates", intValue(func(m Measurements) *int { return m.ReusedCandidates })},
	{"integration_conflicts", intValue(func(m Measurements) *int { return m.IntegrationConflicts })},
	{"final_review_findings", intValue(func(m Measurements) *int { return m.FinalReviewFindings })},
	{"escaped_defects", intValue(func(m Measurements) *int { return m.EscapedDefects })},
	{"human_actions", intValue(func(m Measurements) *int { return m.HumanActions })},
	{"delegated_actions", intValue(func(m Measurements) *int { return m.DelegatedActions })},
	{"worker_relays", intValue(func(m Measurements) *int { return m.WorkerRelays })},
	{"supervision_minutes", floatValue(func(m Measurements) *float64 { return m.SupervisionMinutes })},
	{"acceptance_criteria", intValue(func(m Measurements) *int { return m.AcceptanceCriteria })},
	{"acceptance_met", intValue(func(m Measurements) *int { return m.AcceptanceMet })},
}

var (
	modes  = []string{ModeDirectAgent, ModeZenchronSingle, ModeZenchronAdaptive, ModeZenchronParallel}
	stages = []string{StageCandidate, StageDelivery}
)

// Validate reports every reason a result is not a usable record.
func (result Result) Validate() []string {
	var problems []string
	add := func(format string, arguments ...any) { problems = append(problems, fmt.Sprintf(format, arguments...)) }
	if result.SchemaVersion != SchemaVersion {
		add("schema_version must be %d", SchemaVersion)
	}
	if strings.TrimSpace(result.CorpusVersion) == "" || strings.TrimSpace(result.CaseID) == "" {
		add("corpus_version and case_id are required")
	}
	if !slices.Contains(modes, result.Mode) {
		add("mode %q is not one of %s", result.Mode, strings.Join(modes, ", "))
	}
	if !slices.Contains(stages, result.Stage) {
		add("stage %q is not one of %s", result.Stage, strings.Join(stages, ", "))
	}
	if _, err := hex.DecodeString(result.BaseCommit); err != nil || len(result.BaseCommit) < 7 || len(result.BaseCommit) > 40 {
		add("base_commit must be 7 to 40 hexadecimal characters")
	}
	if len(result.Providers) == 0 || slices.ContainsFunc(result.Providers, func(provider Provider) bool { return provider.ID == "" }) {
		add("providers must name at least one provider id")
	}
	if strings.TrimSpace(result.Outcome) == "" || strings.TrimSpace(result.Source) == "" {
		add("outcome and source are required")
	}
	for _, item := range metrics {
		if text, valid := item.value(result.Measurements); text != "" && !valid {
			add("%s is negative", item.name)
		}
	}
	measured := result.Measurements
	if measured.AcceptanceMet != nil && (measured.AcceptanceCriteria == nil || *measured.AcceptanceMet > *measured.AcceptanceCriteria) {
		add("acceptance_met needs acceptance_criteria and cannot exceed it")
	}
	if measured.CachedInputTokens != nil && (measured.InputTokens == nil || *measured.CachedInputTokens > *measured.InputTokens) {
		add("cached_input_tokens needs input_tokens and cannot exceed it")
	}
	return problems
}

// Row is one metric of a comparison; an empty value is unknown.
type Row struct {
	Metric string `json:"metric"`
	A      string `json:"a"`
	B      string `json:"b"`
}

// Comparison sets two results of the same case, corpus, base and stage side by side. It draws no conclusion.
type Comparison struct {
	CorpusVersion string   `json:"corpus_version"`
	CaseID        string   `json:"case_id"`
	Stage         string   `json:"stage"`
	BaseCommit    string   `json:"base_commit"`
	ModeA         string   `json:"mode_a"`
	ModeB         string   `json:"mode_b"`
	Rows          []Row    `json:"rows"`
	Unknown       []string `json:"unknown"`
	Notes         []string `json:"notes,omitempty"`
}

// Compare refuses invalid results and results that differ in corpus version, case, base commit or stage.
func Compare(a, b Result) (Comparison, error) {
	for label, result := range map[string]Result{"a": a, "b": b} {
		if problems := result.Validate(); len(problems) > 0 {
			return Comparison{}, fmt.Errorf("result %s is invalid: %s", label, strings.Join(problems, "; "))
		}
	}
	var mismatches []string
	for _, field := range [][3]string{{"corpus_version", a.CorpusVersion, b.CorpusVersion}, {"case_id", a.CaseID, b.CaseID},
		{"base_commit", a.BaseCommit, b.BaseCommit}, {"stage", a.Stage, b.Stage}} {
		if field[1] != field[2] {
			mismatches = append(mismatches, fmt.Sprintf("%s %q vs %q", field[0], field[1], field[2]))
		}
	}
	if len(mismatches) > 0 {
		return Comparison{}, fmt.Errorf("results are not comparable: %s", strings.Join(mismatches, "; "))
	}
	comparison := Comparison{CorpusVersion: a.CorpusVersion, CaseID: a.CaseID, Stage: a.Stage, BaseCommit: a.BaseCommit,
		ModeA: a.Mode, ModeB: b.Mode, Unknown: []string{}}
	for _, item := range metrics {
		valueA, _ := item.value(a.Measurements)
		valueB, _ := item.value(b.Measurements)
		comparison.Rows = append(comparison.Rows, Row{Metric: item.name, A: valueA, B: valueB})
		if valueA == "" || valueB == "" {
			comparison.Unknown = append(comparison.Unknown, item.name)
		}
	}
	for _, note := range a.Notes {
		comparison.Notes = append(comparison.Notes, "a: "+note)
	}
	for _, note := range b.Notes {
		comparison.Notes = append(comparison.Notes, "b: "+note)
	}
	return comparison, nil
}

// Validate reports every reason a corpus is not usable.
func (corpus Corpus) Validate() []string {
	var problems []string
	if corpus.SchemaVersion != SchemaVersion || strings.TrimSpace(corpus.Version) == "" {
		problems = append(problems, fmt.Sprintf("a corpus needs schema_version %d and a version", SchemaVersion))
	}
	seen := map[string]bool{}
	for _, item := range corpus.Cases {
		if item.ID == "" || seen[item.ID] || item.Class == "" || item.Protocol == "" || len(item.Acceptance) == 0 ||
			len(item.Verification) == 0 {
			problems = append(problems, fmt.Sprintf("case %q needs a unique id, a class, a protocol, acceptance and verification", item.ID))
		}
		seen[item.ID] = true
	}
	return problems
}
