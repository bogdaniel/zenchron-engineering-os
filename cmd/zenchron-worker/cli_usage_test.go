package main

import (
	"fmt"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #1000: a CLI attempt cut off after a usage event reports that usage as a lower bound, not a complete figure.
func TestCLIRunCancellationReportsObservedUsageAsPartial(t *testing.T) {
	harness := newRunHarness(t, "echo '{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":120,\"output_tokens\":30}}'\n"+
		"while true; do echo '{\"type\":\"turn.started\"}'; sleep 0.2; done\n", nil)
	harness.cancelOnCall = 2
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.result()
	if result.TerminationReason != workerapi.TerminationCancelled || result.Usage == nil ||
		*result.Usage.InputTokens != 120 || !result.Usage.Partial {
		t.Fatalf("cancelled run usage = %#v, want partial 120 input tokens", result.Usage)
	}
}

// #1000: a CLI stream whose final report was not observed reports its usage as a lower bound, whatever ended it: a
// nonzero exit or a provider failure after a Codex usage event. Claude Code's result event is its final report, so a
// failure it reports, or an exit after it, leaves that usage complete.
func TestCLIUsageIsPartialUnlessTheFinalReportWasObserved(t *testing.T) {
	codexUsage := "echo '{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":120,\"output_tokens\":30}}'\n"
	claudeResult := func(subtype string, isError bool) string {
		return fmt.Sprintf("echo '{\"type\":\"result\",\"subtype\":%q,\"is_error\":%t,\"result\":\"done\","+
			"\"total_cost_usd\":0.5,\"usage\":{\"input_tokens\":120,\"output_tokens\":30}}'\n", subtype, isError)
	}
	for name, test := range map[string]struct {
		parse   func(line []byte) []cliEvent
		script  string
		partial bool
	}{
		"codex nonzero exit":       {nil, codexUsage + "exit 3\n", true},
		"codex turn failed":        {nil, codexUsage + "echo '{\"type\":\"turn.failed\",\"error\":{\"message\":\"boom\"}}'\nexit 1\n", true},
		"codex provider error":     {nil, codexUsage + "echo '{\"type\":\"error\",\"message\":\"stream lost\"}'\n", true},
		"claude error result":      {parseClaudeEvent, claudeResult("error_max_turns", true) + "exit 1\n", false},
		"claude exit after result": {parseClaudeEvent, claudeResult("success", false) + "exit 2\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			harness := newRunHarness(t, test.script, nil)
			if test.parse != nil {
				harness.runner.providers[workerapi.ProviderCodex].(*cliProvider).parse = test.parse
			}
			if err := harness.process(); err != nil {
				t.Fatalf("process run: %v", err)
			}
			result := harness.result()
			if result.TerminationReason == workerapi.TerminationCompleted || result.Usage == nil ||
				*result.Usage.InputTokens != 120 || *result.Usage.OutputTokens != 30 || result.Usage.Partial != test.partial {
				t.Fatalf("%s: reason %q usage %+v, want 120/30 tokens with partial %t", name, result.TerminationReason,
					result.Usage, test.partial)
			}
		})
	}
}
