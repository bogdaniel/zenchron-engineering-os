package agentkernel_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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

// Usage never reports a wrong known number: a failed call makes it unknown, and so do impossible counts.
func TestRunNeverReportsAPartialOrImpossibleUsageAsKnown(t *testing.T) {
	result, _ := run(context.Background(), ok(), failure(kernel.ProviderServer, true), reply("Ok.", kernel.StopEnd))
	if result.Outcome != kernel.OutcomeCompleted || result.Usage.Input != nil || result.Usage.Output != nil {
		t.Fatalf("usage after an unreported failed call = %+v, want unknown", result.Usage)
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

// unchanged is the host's observation that a call changed nothing and answered with the full result named by digest.
func unchanged(digest string) *kernel.Unchanged {
	return &kernel.Unchanged{Digest: sha256.Sum256([]byte(digest))}
}

// repeated runs calls of the same tool call, each in its own turn, then a final turn.
func repeated(e *executor, call kernel.ToolCall, calls int) kernel.Result {
	steps := make([]scripted.Step, 0, calls+1)
	for range calls {
		steps = append(steps, reply("Working.", kernel.StopToolUse, call))
	}
	steps = append(steps, reply("Done.", kernel.StopEnd))
	spec := kernel.ToolSpec{Name: call.Name, Description: "A tool.", InputSchema: json.RawMessage(`{"type":"object"}`)}
	return kernel.Run(context.Background(), scripted.New(steps...), binding, prompt, []kernel.ToolSpec{spec}, e,
		kernel.Limits{MaxIterations: 3 * kernel.NoProgressRepeats, MaxRetries: 1, MaxOutputTokens: 500}, nil)
}

var write = kernel.ToolCall{ID: "w", Name: "write_file", Arguments: json.RawMessage(`{"path":"a.go","content":"x"}`)}

// #1001: a model that repeats a call the host observes as changing nothing, with the same full answer, is not
// progressing; the loop ends it with evidence instead of spending every remaining turn.
func TestRunEndsARepetitionWithoutProgress(t *testing.T) {
	e := &executor{result: kernel.ToolResult{Status: kernel.ToolOK, Unchanged: unchanged("a.go already holds x")}}
	result := repeated(e, write, kernel.NoProgressRepeats+1)
	if result.Outcome != kernel.OutcomeNoProgress || result.ToolCalls != kernel.NoProgressRepeats ||
		len(e.calls) != kernel.NoProgressRepeats || !strings.Contains(result.Detail, "write_file") ||
		!strings.Contains(result.Detail, fmt.Sprint(kernel.NoProgressRepeats)) {
		t.Fatalf("result = %+v, executed %d", result, len(e.calls))
	}
	// The partial work stays: usage of every turn and the whole transcript, the last tool result included.
	last := result.Transcript[len(result.Transcript)-1]
	if *result.Usage.Input != int64(100*kernel.NoProgressRepeats) || last.Role != kernel.RoleTool || last.ToolCallID != "w" {
		t.Fatalf("usage %+v, transcript %+v", result.Usage, result.Transcript)
	}
}

// The original #1001 run: the first write changes the file, so only the identical writes after it count.
func TestRunCountsOnlyCallsTheHostObservedAsUnchanged(t *testing.T) {
	e := &executor{result: kernel.ToolResult{Status: kernel.ToolOK}}
	e.onCall = func() {
		if len(e.calls) > 1 {
			e.result.Unchanged = unchanged("a.go already holds x")
		}
	}
	result := repeated(e, write, 3*kernel.NoProgressRepeats)
	if result.Outcome != kernel.OutcomeNoProgress || len(e.calls) != kernel.NoProgressRepeats+1 {
		t.Fatalf("result = %+v, executed %d", result, len(e.calls))
	}
}

// The same displayed answer is not proof of no progress: without the host's observation a call is progress or
// unknown, and only MaxIterations bounds it.
func TestRunContinuesARepetitionTheHostDidNotObserveAsUnchanged(t *testing.T) {
	for name, scenario := range map[string]struct {
		call   kernel.ToolCall
		result kernel.ToolResult
		effect func(*[]string)
	}{
		// A write that changes the workspace on every call while answering with a constant success.
		"constant success with workspace changes": {call: kernel.ToolCall{ID: "a", Name: "append_line",
			Arguments: json.RawMessage(`{"path":"log.txt","line":"x"}`)}, result: kernel.ToolResult{Status: kernel.ToolOK,
			Output: "ok"}, effect: func(workspace *[]string) { *workspace = append(*workspace, "x") }},
		// Polling a job that is still pending is a legitimate wait, not a repetition.
		"polling a pending job": {call: kernel.ToolCall{ID: "p", Name: "job_status",
			Arguments: json.RawMessage(`{"job":"build-7"}`)}, result: kernel.ToolResult{Status: kernel.ToolOK,
			Output: "pending"}},
	} {
		t.Run(name, func(t *testing.T) {
			workspace := []string{}
			e := &executor{result: scenario.result}
			if scenario.effect != nil {
				e.onCall = func() { scenario.effect(&workspace) }
			}
			result := repeated(e, scenario.call, 2*kernel.NoProgressRepeats)
			if result.Outcome != kernel.OutcomeCompleted || len(e.calls) != 2*kernel.NoProgressRepeats {
				t.Fatalf("result = %+v, executed %d", result, len(e.calls))
			}
			if scenario.effect != nil && len(workspace) != 2*kernel.NoProgressRepeats {
				t.Fatalf("workspace = %v", workspace)
			}
		})
	}
}

// A read whose displayed answer is cut at the output bound is the same text each time, but the data past the cut
// changes; the full-result digest tells them apart.
func TestRunContinuesTruncatedResultsWithDifferentUnseenData(t *testing.T) {
	e := &executor{result: kernel.ToolResult{Status: kernel.ToolOK, Output: strings.Repeat("=== RUN\n", 100),
		Truncated: true}}
	e.onCall = func() { e.result.Unchanged = unchanged(fmt.Sprintf("unseen tail %d", len(e.calls))) }
	result := repeated(e, read, 2*kernel.NoProgressRepeats)
	if result.Outcome != kernel.OutcomeCompleted || len(e.calls) != 2*kernel.NoProgressRepeats {
		t.Fatalf("result = %+v, executed %d", result, len(e.calls))
	}
}

// Reads interleaved with edits are not a repetition, even when each answer is the same as last time.
func TestRunContinuesInterleavedCalls(t *testing.T) {
	other := kernel.ToolCall{ID: "2", Name: "read_file", Arguments: json.RawMessage(`{"path":"b.go"}`)}
	calls := []kernel.ToolCall{}
	for range 2 * kernel.NoProgressRepeats {
		calls = append(calls, read, other)
	}
	e := ok()
	e.result.Unchanged = unchanged("package main")
	result := kernel.Run(context.Background(), scripted.New(reply("", kernel.StopToolUse, calls...),
		reply("Done.", kernel.StopEnd)), binding, prompt, tools, e, limits, nil)
	if result.Outcome != kernel.OutcomeCompleted || result.ToolCalls != len(calls) {
		t.Fatalf("result = %+v", result)
	}
}

// A host cancellation during the call that would reach the threshold is a cancellation, not no progress.
func TestRunCancellationDuringTheLastRepeatIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := &executor{result: kernel.ToolResult{Status: kernel.ToolOK, Unchanged: unchanged("same")}}
	e.onCall = func() {
		if len(e.calls) == kernel.NoProgressRepeats {
			cancel()
		}
	}
	steps := []scripted.Step{}
	for range kernel.NoProgressRepeats {
		steps = append(steps, reply("", kernel.StopToolUse, read))
	}
	result := kernel.Run(ctx, scripted.New(steps...), binding, prompt, tools, e,
		kernel.Limits{MaxIterations: 20, MaxRetries: 1, MaxOutputTokens: 500}, nil)
	if result.Outcome != kernel.OutcomeCancelled || len(e.calls) != kernel.NoProgressRepeats {
		t.Fatalf("result = %+v, executed %d", result, len(e.calls))
	}
}
