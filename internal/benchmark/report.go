package benchmark

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// deliveryReport is the part of GET /api/v1/work-graphs/{id}/report a result is built from. Every field is a pointer,
// so a key the report does not carry stays unknown instead of becoming zero.
type deliveryReport struct {
	GraphID        string `json:"graph_id"`
	Status         string `json:"status"`
	PullRequestURL string `json:"pull_request_url"`
	Measurements   struct {
		RunCount             *int     `json:"run_count"`
		AttemptCount         *int     `json:"attempt_count"`
		ReviewRounds         *int     `json:"review_rounds"`
		Findings             *int     `json:"findings"`
		RemediationPasses    *int     `json:"remediation_passes"`
		HumanActions         *int     `json:"human_actions"`
		HumanActionsComplete bool     `json:"human_actions_complete"`
		MaxConcurrency       *int     `json:"max_concurrency"`
		WallClockSeconds     *float64 `json:"wall_clock_seconds"`
		InputTokens          *int64   `json:"input_tokens"`
		CachedInputTokens    *int64   `json:"cached_input_tokens"`
		OutputTokens         *int64   `json:"output_tokens"`
		CostUSD              *float64 `json:"cost_usd"`
		RunsWithUsage        *int     `json:"runs_with_usage"`
		ModelRuns            *int     `json:"model_runs"`
		RunsWithCachedInput  *int     `json:"runs_with_cached_input"`
		RunsWithCost         *int     `json:"runs_with_cost"`
		Unknown              []string `json:"unknown"`
	} `json:"measurements"`
}

// GovernedHeader is the zenchron_single candidate-stage header of a case's delivery report, with the providers of its
// runs, and the integrated candidate commit ("" when the graph produced none). base is the graph's base commit.
func GovernedHeader(data []byte, item CaseFile, base string) (Result, string, error) {
	var report struct {
		Units []struct {
			Kind      string   `json:"kind"`
			Candidate string   `json:"candidate"`
			Providers []string `json:"providers"`
		} `json:"units"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return Result{}, "", fmt.Errorf("read delivery report: %w", err)
	}
	header := Result{CorpusVersion: item.CorpusVersion, CaseID: item.CaseID, Mode: ModeZenchronSingle,
		Stage: StageCandidate, BaseCommit: base}
	candidate := ""
	var seen []string
	for _, unit := range report.Units {
		if unit.Kind == "integrate" {
			candidate = unit.Candidate
		}
		for _, provider := range unit.Providers {
			if slices.Contains(seen, provider) {
				continue
			}
			seen = append(seen, provider)
			id, version, _ := strings.Cut(provider, " ")
			header.Providers = append(header.Providers, Provider{ID: id, Version: version})
		}
	}
	return header, candidate, nil
}

// covered reports whether a sum over runs covers every run of the graph.
func covered(runs, withValue *int) bool {
	return runs != nil && withValue != nil && *runs == *withValue
}

// FromDeliveryReport builds a Zenchron result from a WorkGraph delivery report. header supplies what the report does
// not know: corpus, case, mode, stage, base commit and providers. Token and cost sums are kept only when every run of
// the graph reported them; a partial sum is left unknown with its coverage in a note, as are human actions the report
// does not count completely. Outages, supervision and escaped defects stay unknown.
func FromDeliveryReport(data []byte, header Result) (Result, error) {
	var report deliveryReport
	if err := json.Unmarshal(data, &report); err != nil {
		return Result{}, fmt.Errorf("read delivery report: %w", err)
	}
	if report.GraphID == "" {
		return Result{}, fmt.Errorf("read delivery report: no graph_id")
	}
	result := header
	result.SchemaVersion = SchemaVersion
	result.Source = "work graph " + report.GraphID + " delivery report"
	result.Outcome = report.Status
	if report.PullRequestURL != "" {
		result.Outcome += " " + report.PullRequestURL
	}
	measured := report.Measurements
	// Usage covers the runs that call a model; reports without model_runs fall back to every run.
	usageRuns := measured.RunCount
	if measured.ModelRuns != nil {
		usageRuns = measured.ModelRuns
	}
	result.Measurements = Measurements{WallClockSeconds: measured.WallClockSeconds, AgentRuns: measured.RunCount,
		Attempts: measured.AttemptCount, MaxConcurrency: measured.MaxConcurrency, ReviewRounds: measured.ReviewRounds,
		Findings: measured.Findings, RemediationPasses: measured.RemediationPasses, RunsWithCost: measured.RunsWithCost}
	// #1000: a report can cover every run and still list some runs' sums as incomplete, such as a run cut off before it
	// reported everything it used; that sum is a lower bound, never a complete measurement.
	listed := func(names ...string) bool {
		return slices.ContainsFunc(measured.Unknown, func(name string) bool { return slices.Contains(names, name) })
	}
	complete := func(withValue *int, incomplete ...string) bool {
		return covered(usageRuns, withValue) && !listed(incomplete...)
	}
	partial := func(name string, withValue *int) {
		if covered(usageRuns, withValue) {
			result.Notes = append(result.Notes, name+" left unknown: the report marks some runs' sums a lower bound")
			return
		}
		runs, with := "unknown", "unknown"
		if usageRuns != nil {
			runs = fmt.Sprint(*usageRuns)
		}
		if withValue != nil {
			with = fmt.Sprint(*withValue)
		}
		result.Notes = append(result.Notes, fmt.Sprintf("%s left unknown: reported by %s of %s runs", name, with, runs))
	}
	if complete(measured.RunsWithUsage, "input_tokens_for_some_runs", "output_tokens_for_some_runs") {
		result.Measurements.InputTokens, result.Measurements.OutputTokens = measured.InputTokens, measured.OutputTokens
	} else if measured.InputTokens != nil {
		partial("input_tokens and output_tokens", measured.RunsWithUsage)
	}
	if complete(measured.RunsWithCachedInput, "cached_input_tokens_for_some_runs") && result.Measurements.InputTokens != nil {
		result.Measurements.CachedInputTokens = measured.CachedInputTokens
	} else if measured.CachedInputTokens != nil {
		partial("cached_input_tokens", measured.RunsWithCachedInput)
	}
	if complete(measured.RunsWithCost, "cost_usd_for_some_runs") {
		result.Measurements.CostUSD = measured.CostUSD
	} else if measured.CostUSD != nil {
		partial("cost_usd", measured.RunsWithCost)
	}
	if measured.HumanActionsComplete {
		result.Measurements.HumanActions = measured.HumanActions
	} else if measured.HumanActions != nil {
		result.Notes = append(result.Notes, fmt.Sprintf("human_actions left unknown: %d recorded, the report marks the count incomplete",
			*measured.HumanActions))
	}
	for _, unknown := range measured.Unknown {
		result.Notes = append(result.Notes, "report lists as unknown: "+unknown)
	}
	if problems := result.Validate(); len(problems) > 0 {
		return Result{}, fmt.Errorf("result from report is invalid: %v", problems)
	}
	return result, nil
}
