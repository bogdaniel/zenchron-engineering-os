package agentkernel_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	kernel "github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel/scripted"
)

var (
	binding  = kernel.Binding{Provider: "scripted", Model: "test", MaxOutputTokens: 1000}
	limits   = kernel.Limits{MaxIterations: 4, MaxRetries: 1, MaxOutputTokens: 500}
	readTool = kernel.ToolSpec{Name: "read_file", Description: "Read a file.",
		InputSchema: json.RawMessage(`{"type":"object"}`)}
	tools  = []kernel.ToolSpec{readTool}
	prompt = []kernel.Message{{Role: kernel.RoleUser, Content: "Fix the bug."}}
	read   = kernel.ToolCall{ID: "1", Name: "read_file", Arguments: json.RawMessage(`{"path":"a.go"}`)}
)

// executor records calls and answers each with result; onCall, when set, runs first.
type executor struct {
	calls  []kernel.ToolCall
	result kernel.ToolResult
	onCall func()
}

func (e *executor) Execute(_ context.Context, call kernel.ToolCall) kernel.ToolResult {
	e.calls = append(e.calls, call)
	if e.onCall != nil {
		e.onCall()
	}
	return e.result
}

func ok() *executor {
	return &executor{result: kernel.ToolResult{Status: kernel.ToolOK, Output: "package main"}}
}

func usage(input, cached, output int64) kernel.TokenUsage {
	return kernel.TokenUsage{Input: kernel.Count(input), Output: kernel.Count(output),
		CachedInput: kernel.Count(cached), CacheWriteInput: kernel.Count(0)}
}

func reply(text string, stop kernel.StopReason, calls ...kernel.ToolCall) scripted.Step {
	return scripted.Step{Response: kernel.ProviderResponse{Text: text, Stop: stop, ToolCalls: calls,
		Usage: usage(100, 40, 10)}}
}

func failure(class kernel.ProviderErrorClass, retryable bool) scripted.Step {
	return scripted.Step{Err: &kernel.ProviderError{Class: class, Retryable: retryable}}
}

func run(ctx context.Context, e kernel.ToolExecutor, steps ...scripted.Step) (kernel.Result, *scripted.Provider) {
	provider := scripted.New(steps...)
	return kernel.Run(ctx, provider, binding, prompt, tools, e, limits, nil), provider
}

func TestRunCompletesAToolRoundThroughTheHostExecutor(t *testing.T) {
	e := ok()
	result, provider := run(context.Background(), e, reply("", kernel.StopToolUse, read), reply("Done.", kernel.StopEnd))
	if result.Outcome != kernel.OutcomeCompleted || result.FinalText != "Done." || len(e.calls) != 1 ||
		result.Iterations != 2 || result.ProviderCalls != 2 || result.ToolCalls != 1 {
		t.Fatalf("result = %+v, executed %d", result, len(e.calls))
	}
	if *result.Usage.Input != 200 || *result.Usage.Output != 20 || *result.Usage.CachedInput != 80 {
		t.Fatalf("usage = %+v", result.Usage)
	}
	requests := provider.Requests()
	last := requests[1].Messages[len(requests[1].Messages)-1]
	if last.Role != kernel.RoleTool || last.Content != "package main" || last.ToolCallID != "1" {
		t.Fatalf("second request did not carry the tool result: %+v", requests[1].Messages)
	}
}

// The per-call output bound is the smaller of the binding's and the host's, and never zero or less.
func TestRunNeverWidensTheOutputBound(t *testing.T) {
	_, provider := run(context.Background(), ok(), reply("Ok.", kernel.StopEnd))
	if got := provider.Requests()[0].MaxOutputTokens; got != 500 {
		t.Fatalf("bound with a smaller host limit = %d, want 500", got)
	}
	small := kernel.Binding{Provider: "scripted", Model: "test", MaxOutputTokens: 200}
	provider = scripted.New(reply("Ok.", kernel.StopEnd))
	kernel.Run(context.Background(), provider, small, prompt, nil, nil, limits, nil)
	if got := provider.Requests()[0].MaxOutputTokens; got != 200 {
		t.Fatalf("bound with a smaller binding limit = %d, want 200", got)
	}
	provider = scripted.New(reply("Ok.", kernel.StopEnd))
	result := kernel.Run(context.Background(), provider, binding, prompt, nil, nil, kernel.Limits{MaxIterations: 4}, nil)
	if result.Outcome != kernel.OutcomeExhausted || len(provider.Requests()) != 0 {
		t.Fatalf("a zero output bound called the provider: %+v", result)
	}
}

func TestRunRefusesToolsItDidNotOfferAndAnswersTheCallMade(t *testing.T) {
	shell := kernel.ToolCall{ID: "2", Name: "run_shell"}
	e := &executor{result: kernel.ToolResult{CallID: "forged", Status: kernel.ToolOK, Output: "big", Truncated: true}}
	result, provider := run(context.Background(), e, reply("", kernel.StopToolUse, shell, read),
		reply("Ok.", kernel.StopEnd))
	if len(e.calls) != 1 || e.calls[0].Name != "read_file" || result.Outcome != kernel.OutcomeCompleted {
		t.Fatalf("executed %+v", e.calls)
	}
	messages := provider.Requests()[1].Messages
	refused, answered := messages[2], messages[3]
	if !refused.IsError || refused.ToolCallID != "2" || !strings.Contains(refused.Content, "was not offered") {
		t.Fatalf("the refusal was not reported for the call made: %+v", refused)
	}
	if answered.ToolCallID != "1" || !strings.HasSuffix(answered.Content, "[output truncated]") {
		t.Fatalf("the result was not bound to its call or lost its truncation mark: %+v", answered)
	}
}

func TestRunRequiresAnExecutorWhenToolsAreOffered(t *testing.T) {
	provider := scripted.New(reply("Ok.", kernel.StopEnd))
	result := kernel.Run(context.Background(), provider, binding, prompt, tools, nil, limits, nil)
	if result.Outcome != kernel.OutcomeFailed || len(provider.Requests()) != 0 {
		t.Fatalf("offering tools without an executor = %+v", result)
	}
}

func TestRunEndsAtItsBoundsAndClassifiesFailures(t *testing.T) {
	outcome := func(steps ...scripted.Step) kernel.Result {
		result, _ := run(context.Background(), ok(), steps...)
		return result
	}
	tool := reply("", kernel.StopToolUse, read)
	retryable := failure(kernel.ProviderServer, true)
	cases := []struct {
		name   string
		result kernel.Result
		want   kernel.Outcome
	}{
		{"iteration bound", outcome(tool, tool, tool, tool), kernel.OutcomeExhausted},
		{"output bound", outcome(reply("partial", kernel.StopMaxTokens)), kernel.OutcomeExhausted},
		{"refused", outcome(reply("", kernel.StopRefused)), kernel.OutcomeFailed},
		{"unknown stop", outcome(reply("", kernel.StopOther)), kernel.OutcomeFailed},
		{"rate limited", outcome(failure(kernel.ProviderRateLimited, false)), kernel.OutcomeBlocked},
		{"unavailable", outcome(failure(kernel.ProviderUnavailable, false)), kernel.OutcomeBlocked},
		{"auth", outcome(failure(kernel.ProviderAuth, false)), kernel.OutcomeFailed},
		{"provider deadline with the host alive", outcome(failure(kernel.ProviderDeadline, false)), kernel.OutcomeFailed},
		{"retry once then succeed", outcome(retryable, reply("Ok.", kernel.StopEnd)), kernel.OutcomeCompleted},
		{"retry allowance spent", outcome(retryable, retryable), kernel.OutcomeFailed},
	}
	for _, c := range cases {
		if c.result.Outcome != c.want {
			t.Errorf("%s: outcome %s (%s), want %s", c.name, c.result.Outcome, c.result.Detail, c.want)
		}
	}
	if spent := cases[9].result; spent.Retries != 1 || spent.ProviderCalls != 2 {
		t.Errorf("retry allowance: %d retries over %d calls, want 1 over 2", spent.Retries, spent.ProviderCalls)
	}
}

// Usage never reports a wrong known number: a failed call makes the account a partial lower bound (#1000), and
// impossible counts make it unknown.
func TestRunNeverReportsAPartialOrImpossibleUsageAsKnown(t *testing.T) {
	result, _ := run(context.Background(), ok(), failure(kernel.ProviderServer, true), reply("Ok.", kernel.StopEnd))
	want := usage(100, 40, 10)
	want.Partial = true
	if result.Outcome != kernel.OutcomeCompleted || !sameUsage(result.Usage, want) {
		t.Fatalf("usage after an unreported failed call = %s, want %s", describe(result.Usage), describe(want))
	}
	for name, reported := range map[string]kernel.TokenUsage{
		"negative input":       usage(-5, 0, 10),
		"cached beyond input":  usage(10, 40, 10),
		"negative output only": {Input: kernel.Count(10), Output: kernel.Count(-1), CachedInput: kernel.Count(0)},
	} {
		step := scripted.Step{Response: kernel.ProviderResponse{Text: "Ok.", Stop: kernel.StopEnd, Usage: reported}}
		result, _ := run(context.Background(), ok(), step)
		if name == "negative output only" {
			if result.Usage.Output != nil || result.Usage.Input == nil || *result.Usage.Input != 10 {
				t.Errorf("%s: usage = %+v", name, result.Usage)
			}
			continue
		}
		if result.Usage.Input != nil || result.Usage.CachedInput != nil {
			t.Errorf("%s: usage = %+v, want input unknown", name, result.Usage)
		}
	}
}

func TestRunStopsWhenTheHostCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	go func() { <-entered; cancel() }()
	result, _ := run(ctx, ok(), scripted.Step{Block: true, Entered: entered})
	if result.Outcome != kernel.OutcomeCancelled {
		t.Fatalf("outcome after host cancellation = %s (%s)", result.Outcome, result.Detail)
	}
	// A cancellation during a tool round stops before the next tool runs.
	ctx, cancel = context.WithCancel(context.Background())
	e := &executor{result: kernel.ToolResult{Status: kernel.ToolOK}, onCall: cancel}
	result, _ = run(ctx, e, reply("", kernel.StopToolUse, read, kernel.ToolCall{ID: "3", Name: "read_file"}))
	if result.Outcome != kernel.OutcomeCancelled || len(e.calls) != 1 {
		t.Fatalf("cancelled tool round = %s after %d tools", result.Outcome, len(e.calls))
	}
}

// #256 K8: the loop reports each model turn and each tool call as it happens, without tool arguments.
func TestRunReportsTurnsAndToolCalls(t *testing.T) {
	var events []kernel.Event
	provider := scripted.New(reply("Reading.", kernel.StopToolUse, read), reply("Done.", kernel.StopEnd))
	kernel.Run(context.Background(), provider, binding, prompt, tools, ok(), limits,
		func(event kernel.Event) { events = append(events, event) })
	if len(events) != 3 || events[0].Kind != kernel.EventTurn || events[0].Text != "Reading." ||
		*events[0].Usage.Input != 100 || events[1].Kind != kernel.EventTool || events[1].Tool != "read_file" ||
		events[2].Kind != kernel.EventTurn || events[2].Text != "Done." {
		t.Fatalf("events = %+v", events)
	}
}

// #1000: a cancellation or failure after streamed turns keeps what those turns reported as a lower bound, marked
// partial, instead of dropping it; an execution that never had a call answered reports no usage at all.
func TestRunKeepsReportedUsageOfAnInterruptedExecutionAsPartial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	go func() { <-entered; cancel() }()
	result, _ := run(ctx, ok(), reply("Reading.", kernel.StopToolUse, read), reply("Again.", kernel.StopToolUse, read),
		scripted.Step{Block: true, Entered: entered})
	want := usage(200, 80, 20)
	want.Partial = true
	if result.Outcome != kernel.OutcomeCancelled || !sameUsage(result.Usage, want) {
		t.Fatalf("cancelled after two turns: outcome %s usage %s, want %s", result.Outcome, describe(result.Usage),
			describe(want))
	}
	result, _ = run(context.Background(), ok(), reply("Reading.", kernel.StopToolUse, read),
		failure(kernel.ProviderServer, false))
	want = usage(100, 40, 10)
	want.Partial = true
	if result.Outcome != kernel.OutcomeFailed || !sameUsage(result.Usage, want) {
		t.Fatalf("failed after one turn: outcome %s usage %s, want %s", result.Outcome, describe(result.Usage), describe(want))
	}
	// A measured zero is complete, not partial.
	zero := scripted.Step{Response: kernel.ProviderResponse{Text: "Ok.", Stop: kernel.StopEnd, Usage: usage(0, 0, 0)}}
	if result, _ = run(context.Background(), ok(), zero); !sameUsage(result.Usage, usage(0, 0, 0)) {
		t.Fatalf("measured zero = %s, want a complete zero", describe(result.Usage))
	}
	result, _ = run(context.Background(), ok(), failure(kernel.ProviderAuth, false))
	if result.Usage.Input != nil || result.Usage.Output != nil {
		t.Fatalf("no call answered, usage = %s, want unknown", describe(result.Usage))
	}
}

// #1000: an answered call that omits a count keeps what earlier calls observed for it as a partial lower bound instead
// of dropping it, and a count never observed stays unknown rather than becoming zero. A cancellation after such a call
// keeps the same lower bound.
func TestRunKeepsObservedCountsWhenAnAnsweredCallOmitsThem(t *testing.T) {
	missing := scripted.Step{Response: kernel.ProviderResponse{Text: "Again.", Stop: kernel.StopToolUse,
		ToolCalls: []kernel.ToolCall{read}}}
	inputOnly := scripted.Step{Response: kernel.ProviderResponse{Text: "Done.", Stop: kernel.StopEnd,
		Usage: kernel.TokenUsage{Input: kernel.Count(50)}}}
	result, _ := run(context.Background(), ok(), reply("Reading.", kernel.StopToolUse, read), missing, inputOnly)
	want := usage(150, 40, 10)
	want.Partial = true
	if result.Outcome != kernel.OutcomeCompleted || !sameUsage(result.Usage, want) {
		t.Fatalf("usage with omitted counts = %s, want %s", describe(result.Usage), describe(want))
	}
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	go func() { <-entered; cancel() }()
	result, _ = run(ctx, ok(), reply("Reading.", kernel.StopToolUse, read), missing,
		scripted.Step{Block: true, Entered: entered})
	want = usage(100, 40, 10)
	want.Partial = true
	if result.Outcome != kernel.OutcomeCancelled || !sameUsage(result.Usage, want) {
		t.Fatalf("cancelled after an omitted count: outcome %s usage %s, want %s", result.Outcome,
			describe(result.Usage), describe(want))
	}
	first := scripted.Step{Response: kernel.ProviderResponse{Text: "Done.", Stop: kernel.StopEnd,
		Usage: kernel.TokenUsage{Input: kernel.Count(10)}}}
	if result, _ = run(context.Background(), ok(), first); result.Usage.Input == nil || *result.Usage.Input != 10 ||
		result.Usage.Output != nil || result.Usage.CachedInput != nil {
		t.Fatalf("first call without output = %s, want input 10 and the rest unknown", describe(result.Usage))
	}
}

func sameUsage(got, want kernel.TokenUsage) bool {
	return describe(got) == describe(want)
}

func describe(usage kernel.TokenUsage) string {
	count := func(n *int64) string {
		if n == nil {
			return "unknown"
		}
		return strconv.FormatInt(*n, 10)
	}
	return fmt.Sprintf("input %s cached %s written %s output %s partial %t", count(usage.Input), count(usage.CachedInput),
		count(usage.CacheWriteInput), count(usage.Output), usage.Partial)
}
