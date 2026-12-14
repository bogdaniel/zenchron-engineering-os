package agentkernel

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// Limits bound one execution. The host sets them from the run's budget; the loop never widens them.
type Limits struct {
	MaxIterations   int   // model turns
	MaxRetries      int   // retries of retryable provider failures, across the execution
	MaxOutputTokens int64 // per-call output bound sent to the provider
}

// Outcome is how an execution ended.
type Outcome string

const (
	OutcomeCompleted Outcome = "completed"
	OutcomeFailed    Outcome = "failed"
	// OutcomeBlocked: the provider is rate limited or unavailable. The loop never waits for capacity; the host
	// classifies it (#73) and decides when to try again.
	OutcomeBlocked   Outcome = "blocked"
	OutcomeExhausted Outcome = "exhausted"
	OutcomeCancelled Outcome = "cancelled"
	// OutcomeNoProgress: the model repeated one tool call NoProgressRepeats times in a row and got the same answer
	// each time (#1001). Detail names the call and the count.
	OutcomeNoProgress Outcome = "no_progress"
)

// NoProgressRepeats is how many consecutive equivalent tool calls (same name, arguments and result) end an execution.
// ponytail: consecutive repeats only; a cycle of several calls with unchanging results still runs to MaxIterations.
// Track a window of recent call signatures if real models are seen cycling.
const NoProgressRepeats = 5

// EventKind is what an execution reports while it runs (#256 K8).
type EventKind string

const (
	// EventTurn is a model turn: its text and the usage the provider reported for it.
	EventTurn EventKind = "turn"
	// EventTool is a proposed tool call about to be handled; Tool names it. Arguments are not carried, so progress never
	// repeats repository content a tool would read or write.
	EventTool EventKind = "tool"
)

// Event is one progress observation. The host turns it into its own progress events; it is never authority.
type Event struct {
	Kind  EventKind
	Text  string
	Tool  string
	Usage TokenUsage
}

// Result is what one execution did. Usage is what providers reported, summed per dimension; unknown stays unknown.
type Result struct {
	Outcome       Outcome
	Detail        string
	FinalText     string
	Transcript    []Message
	Usage         TokenUsage
	Iterations    int
	ProviderCalls int
	ToolCalls     int
	Retries       int
}

// Run alternates provider turns and tool rounds until the provider stops proposing tools, or a bound, a failure or a
// cancellation ends it. Only tools in specs are executed, through the host's executor; any other proposal is refused
// back to the model. Offering tools requires an executor. A cancellation during a tool round leaves the remaining calls
// of that turn without results; the outcome is cancelled, so the transcript is not resumed.
func Run(ctx context.Context, provider Provider, binding Binding, messages []Message, specs []ToolSpec,
	executor ToolExecutor, limits Limits, observe func(Event)) Result {
	if observe == nil {
		observe = func(Event) {}
	}
	result := Result{Transcript: slices.Clone(messages), Usage: TokenUsage{Input: Count(0), Output: Count(0),
		CachedInput: Count(0), CacheWriteInput: Count(0)}}
	end := func(outcome Outcome, detail string) Result {
		result.Outcome, result.Detail = outcome, detail
		return result
	}
	if len(specs) > 0 && executor == nil {
		return end(OutcomeFailed, "tools were offered without a host executor")
	}
	// The per-call output bound is the smaller of the binding's and the host's; a bound of zero or less would read as
	// "provider default" to many adapters, which widens it, so the provider is never called with one.
	maxOutput := min(binding.MaxOutputTokens, limits.MaxOutputTokens)
	var previous callSignature
	repeats := 0
	for {
		if ctx.Err() != nil {
			return end(OutcomeCancelled, "the host cancelled the execution")
		}
		if result.Iterations >= limits.MaxIterations {
			return end(OutcomeExhausted, "no model turns remain")
		}
		if maxOutput <= 0 {
			return end(OutcomeExhausted, "no output tokens remain")
		}
		result.Iterations++
		response, outcome, detail := turn(ctx, provider, ProviderRequest{Binding: binding, Messages: result.Transcript,
			Tools: specs, MaxOutputTokens: maxOutput}, limits, &result)
		if outcome != "" {
			return end(outcome, detail)
		}
		result.Transcript = append(result.Transcript, Message{Role: RoleAssistant, Content: response.Text,
			ToolCalls: response.ToolCalls, Replay: response.Replay})
		observe(Event{Kind: EventTurn, Text: response.Text, Usage: response.Usage})
		switch {
		case response.Stop == StopRefused:
			return end(OutcomeFailed, "the provider refused")
		case len(response.ToolCalls) > 0:
			for _, call := range response.ToolCalls {
				if ctx.Err() != nil {
					return end(OutcomeCancelled, "the host cancelled the execution")
				}
				result.ToolCalls++
				observe(Event{Kind: EventTool, Tool: call.Name})
				outcome := ToolResult{Status: ToolRefused, Error: "tool " + call.Name + " was not offered"}
				if slices.ContainsFunc(specs, func(spec ToolSpec) bool { return spec.Name == call.Name }) {
					outcome = executor.Execute(ctx, call)
				}
				// The result answers the call that was made, whatever the executor reported.
				outcome.CallID = call.ID
				message := toolMessage(outcome)
				result.Transcript = append(result.Transcript, message)
				// A call whose name, arguments or result differs from the last one is progress, so polling and
				// edits interleaved with reads continue; only an unchanged answer to an unchanged call counts.
				current := callSignature{name: call.Name, arguments: string(call.Arguments), result: message.Content,
					isError: message.IsError}
				repeats++
				if current != previous {
					previous, repeats = current, 1
				}
				if repeats >= NoProgressRepeats {
					return end(OutcomeNoProgress, fmt.Sprintf("tool %s was called %d times in a row with the same "+
						"arguments and the same result", call.Name, repeats))
				}
			}
		case response.Stop == StopMaxTokens:
			return end(OutcomeExhausted, "the provider stopped at the output-token bound")
		case response.Stop != StopEnd:
			// An incomplete or unrecognized stop is not a finished loop; reporting it as completed would overstate it.
			return end(OutcomeFailed, "the provider stopped without completing: "+string(response.Stop))
		default:
			result.FinalText = response.Text
			return end(OutcomeCompleted, "the provider stopped proposing tools")
		}
	}
}

// callSignature is what makes two tool calls equivalent for progress: the call as proposed and the answer it got.
type callSignature struct {
	name, arguments, result string
	isError                 bool
}

// turn makes one model turn, retrying a retryable failure only while the retry allowance lasts.
func turn(ctx context.Context, provider Provider, request ProviderRequest, limits Limits, result *Result) (
	ProviderResponse, Outcome, string) {
	for attempt := 1; ; attempt++ {
		result.ProviderCalls++
		response, err := provider.Complete(ctx, request)
		if err == nil {
			result.Usage = result.Usage.add(response.Usage.plausible())
			return response, "", ""
		}
		// A failed call may still have used tokens the provider did not report, so the account becomes unknown.
		result.Usage = result.Usage.add(TokenUsage{})
		var failure *ProviderError
		if !errors.As(err, &failure) {
			return ProviderResponse{}, OutcomeFailed, "the provider returned an untyped error: " + err.Error()
		}
		// Only the host's own cancellation is a cancelled execution; a provider-side deadline or cancellation while the
		// host still wants the run is a provider failure, retried like any other when it is retryable.
		if ctx.Err() != nil {
			return ProviderResponse{}, OutcomeCancelled, "the host cancelled the execution"
		}
		if failure.Retryable && result.Retries < limits.MaxRetries {
			result.Retries++
			continue
		}
		detail := fmt.Sprintf("%s after %d attempt(s): %s", failure.Class, attempt, failure.Detail)
		if failure.Class == ProviderRateLimited || failure.Class == ProviderUnavailable {
			return ProviderResponse{}, OutcomeBlocked, detail
		}
		return ProviderResponse{}, OutcomeFailed, detail
	}
}

// toolMessage renders a tool result for the model: errors replace output, and truncation is always marked.
func toolMessage(outcome ToolResult) Message {
	content := outcome.Output
	if outcome.Error != "" {
		content = outcome.Error
	}
	if outcome.Truncated {
		content += "\n[output truncated]"
	}
	return Message{Role: RoleTool, ToolCallID: outcome.CallID, Content: content, IsError: outcome.Status != ToolOK}
}
