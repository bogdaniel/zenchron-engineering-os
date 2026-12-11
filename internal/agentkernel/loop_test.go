package agentkernel_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel/scripted"
)

var (
	binding  = agentkernel.Binding{Provider: "scripted", Model: "test", MaxOutputTokens: 1000}
	limits   = agentkernel.Limits{MaxIterations: 4, MaxRetries: 1, MaxOutputTokens: 500}
	readTool = agentkernel.ToolSpec{Name: "read_file", Description: "Read a file.", InputSchema: json.RawMessage(`{"type":"object"}`)}
	prompt   = []agentkernel.Message{{Role: agentkernel.RoleUser, Content: "Fix the bug."}}
)

type recordingExecutor struct{ calls []agentkernel.ToolCall }

func (executor *recordingExecutor) Execute(_ context.Context, call agentkernel.ToolCall) agentkernel.ToolResult {
	executor.calls = append(executor.calls, call)
	return agentkernel.ToolResult{Status: agentkernel.ToolOK, Output: "package main"}
}

func reply(text string, stop agentkernel.StopReason, calls ...agentkernel.ToolCall) scripted.Step {
	return scripted.Step{Response: agentkernel.ProviderResponse{Text: text, Stop: stop, ToolCalls: calls,
		Usage: agentkernel.TokenUsage{Input: agentkernel.Count(100), Output: agentkernel.Count(10),
			CachedInput: agentkernel.Count(40), CacheWriteInput: agentkernel.Count(0)}}}
}

func TestRunCompletesAToolRoundThroughTheHostExecutor(t *testing.T) {
	provider := scripted.New(
		reply("", agentkernel.StopToolUse, agentkernel.ToolCall{ID: "1", Name: "read_file", Arguments: json.RawMessage(`{"path":"a.go"}`)}),
		reply("Done.", agentkernel.StopEnd))
	executor := &recordingExecutor{}
	result := agentkernel.Run(context.Background(), provider, binding, prompt, []agentkernel.ToolSpec{readTool}, executor, limits)
	if result.Outcome != agentkernel.OutcomeCompleted || result.FinalText != "Done." || len(executor.calls) != 1 ||
		result.Iterations != 2 || result.ProviderCalls != 2 || result.ToolCalls != 1 {
		t.Fatalf("result = %+v, executed %d", result, len(executor.calls))
	}
	if *result.Usage.Input != 200 || *result.Usage.Output != 20 || *result.Usage.CachedInput != 80 {
		t.Fatalf("usage = %+v", result.Usage)
	}
	// The second request carries the whole transcript, including the tool result.
	requests := provider.Requests()
	if last := requests[1].Messages[len(requests[1].Messages)-1]; last.Role != agentkernel.RoleTool || last.Content != "package main" {
		t.Fatalf("second request did not carry the tool result: %+v", requests[1].Messages)
	}
	if requests[0].MaxOutputTokens != 500 {
		t.Fatalf("the per-call output bound widened past the host limit: %d", requests[0].MaxOutputTokens)
	}
}

func TestRunRefusesToolsItDidNotOffer(t *testing.T) {
	provider := scripted.New(reply("", agentkernel.StopToolUse, agentkernel.ToolCall{ID: "1", Name: "run_shell"}),
		reply("Ok.", agentkernel.StopEnd))
	executor := &recordingExecutor{}
	result := agentkernel.Run(context.Background(), provider, binding, prompt, []agentkernel.ToolSpec{readTool}, executor, limits)
	if len(executor.calls) != 0 || result.Outcome != agentkernel.OutcomeCompleted {
		t.Fatalf("an unoffered tool reached the executor: %+v", executor.calls)
	}
	toolReply := provider.Requests()[1].Messages[2]
	if !toolReply.IsError || !strings.Contains(toolReply.Content, "was not offered") {
		t.Fatalf("the refusal was not reported to the model: %+v", toolReply)
	}
}

func TestRunEndsAtItsBoundsAndClassifiesFailures(t *testing.T) {
	loop := func(steps ...scripted.Step) agentkernel.Result {
		return agentkernel.Run(context.Background(), scripted.New(steps...), binding, prompt, []agentkernel.ToolSpec{readTool},
			&recordingExecutor{}, limits)
	}
	tool := agentkernel.ToolCall{ID: "1", Name: "read_file"}
	cases := []struct {
		name   string
		result agentkernel.Result
		want   agentkernel.Outcome
	}{
		{"iteration bound", loop(reply("", agentkernel.StopToolUse, tool), reply("", agentkernel.StopToolUse, tool),
			reply("", agentkernel.StopToolUse, tool), reply("", agentkernel.StopToolUse, tool)), agentkernel.OutcomeExhausted},
		{"output bound", loop(reply("partial", agentkernel.StopMaxTokens)), agentkernel.OutcomeExhausted},
		{"refused", loop(reply("", agentkernel.StopRefused)), agentkernel.OutcomeFailed},
		{"unknown stop", loop(reply("", agentkernel.StopOther)), agentkernel.OutcomeFailed},
		{"rate limited", loop(scripted.Step{Err: &agentkernel.ProviderError{Class: agentkernel.ProviderRateLimited}}),
			agentkernel.OutcomeBlocked},
		{"auth", loop(scripted.Step{Err: &agentkernel.ProviderError{Class: agentkernel.ProviderAuth}}), agentkernel.OutcomeFailed},
		{"retry once then succeed", loop(scripted.Step{Err: &agentkernel.ProviderError{Class: agentkernel.ProviderServer, Retryable: true}},
			reply("Ok.", agentkernel.StopEnd)), agentkernel.OutcomeCompleted},
		{"retry allowance spent", loop(scripted.Step{Err: &agentkernel.ProviderError{Class: agentkernel.ProviderServer, Retryable: true}},
			scripted.Step{Err: &agentkernel.ProviderError{Class: agentkernel.ProviderServer, Retryable: true}}), agentkernel.OutcomeFailed},
	}
	for _, testCase := range cases {
		if testCase.result.Outcome != testCase.want {
			t.Errorf("%s: outcome %s (%s), want %s", testCase.name, testCase.result.Outcome, testCase.result.Detail, testCase.want)
		}
	}
	if spent := cases[7].result; spent.Retries != 1 || spent.ProviderCalls != 2 {
		t.Errorf("retry allowance: %d retries over %d calls, want 1 over 2", spent.Retries, spent.ProviderCalls)
	}
}

// A failed call may have used tokens nobody reported, so the account turns unknown rather than undercounting.
func TestRunNeverReportsAPartialUsageSumAsATotal(t *testing.T) {
	result := agentkernel.Run(context.Background(), scripted.New(
		scripted.Step{Err: &agentkernel.ProviderError{Class: agentkernel.ProviderServer, Retryable: true}},
		reply("Ok.", agentkernel.StopEnd)), binding, prompt, nil, &recordingExecutor{}, limits)
	if result.Outcome != agentkernel.OutcomeCompleted || result.Usage.Input != nil || result.Usage.Output != nil {
		t.Fatalf("usage after an unreported failed call = %+v, want unknown", result.Usage)
	}
}

func TestRunStopsWhenTheHostCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	go func() { <-entered; cancel() }()
	result := agentkernel.Run(ctx, scripted.New(scripted.Step{Block: true, Entered: entered}), binding, prompt, nil,
		&recordingExecutor{}, limits)
	if result.Outcome != agentkernel.OutcomeCancelled {
		t.Fatalf("outcome after host cancellation = %s (%s)", result.Outcome, result.Detail)
	}
}
