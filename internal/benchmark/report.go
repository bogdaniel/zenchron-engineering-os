package benchmark

import (
	"encoding/json"
	"fmt"
)

// deliveryReport is the part of GET /api/v1/work-graphs/{id}/report a result is built from.
type deliveryReport struct {
	GraphID        string `json:"graph_id"`
	Status         string `json:"status"`
	PullRequestURL string `json:"pull_request_url"`
	Measurements   struct {
		RunCount          int      `json:"run_count"`
		AttemptCount      int      `json:"attempt_count"`
		ReviewRounds      int      `json:"review_rounds"`
		Findings          int      `json:"findings"`
		RemediationPasses int      `json:"remediation_passes"`
		HumanActions      int      `json:"human_actions"`
		MaxConcurrency    int      `json:"max_concurrency"`
		WallClockSeconds  *float64 `json:"wall_clock_seconds"`
		InputTokens       *int64   `json:"input_tokens"`
		CachedInputTokens *int64   `json:"cached_input_tokens"`
		OutputTokens      *int64   `json:"output_tokens"`
		CostUSD           *float64 `json:"cost_usd"`
		RunsWithUsage     int      `json:"runs_with_usage"`
		RunsWithCost      int      `json:"runs_with_cost"`
		Unknown           []string `json:"unknown"`
	} `json:"measurements"`
}

// FromDeliveryReport builds a Zenchron result from a WorkGraph delivery report. header supplies what the report does
// not know: corpus, case, mode, stage, base commit and providers. Partial token or cost sums stay attached to their
// coverage note; measurements the report does not record (outages, supervision, escaped defects) stay unknown.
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
	result.Measurements = Measurements{WallClockSeconds: measured.WallClockSeconds, InputTokens: measured.InputTokens,
		CachedInputTokens: measured.CachedInputTokens, OutputTokens: measured.OutputTokens, CostUSD: measured.CostUSD,
		RunsWithCost: &measured.RunsWithCost, AgentRuns: &measured.RunCount, Attempts: &measured.AttemptCount,
		MaxConcurrency: &measured.MaxConcurrency, ReviewRounds: &measured.ReviewRounds, Findings: &measured.Findings,
		RemediationPasses: &measured.RemediationPasses, HumanActions: &measured.HumanActions}
	for _, unknown := range measured.Unknown {
		result.Notes = append(result.Notes, "report lists as unknown: "+unknown)
	}
	if problems := result.Validate(); len(problems) > 0 {
		return Result{}, fmt.Errorf("result from report is invalid: %v", problems)
	}
	return result, nil
}
