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
)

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
	answered := false
	end := func(outcome Outcome, detail string) Result {
		result.Outcome, result.Detail = outcome, detail
		// With no call answered, a partial account holds no observation: it is unknown, never a reported zero.
		if result.Usage.Partial && !answered {
			result.Usage = TokenUsage{}
		}
		return result
	}
	if len(specs) > 0 && executor == nil {
		return end(OutcomeFailed, "tools were offered without a host executor")
	}
	// The per-call output bound is the smaller of the binding's and the host's; a bound of zero or less would read as
	// "provider default" to many adapters, which widens it, so the provider is never called with one.
	maxOutput := min(binding.MaxOutputTokens, limits.MaxOutputTokens)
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
		// The first answered call is the account's first observation: a count it omits stays unknown, never zero. Later
		// calls add to it; a failed call before it already marked the account partial.
		reported := response.Usage.plausible()
		if answered {
			result.Usage = result.Usage.add(reported)
		} else {
			reported.Partial = reported.Partial || result.Usage.Partial
			result.Usage = reported
		}
		answered = true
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
				result.Transcript = append(result.Transcript, toolMessage(outcome))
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

// turn makes one model turn, retrying a retryable failure only while the retry allowance lasts.
func turn(ctx context.Context, provider Provider, request ProviderRequest, limits Limits, result *Result) (
	ProviderResponse, Outcome, string) {
	for attempt := 1; ; attempt++ {
		result.ProviderCalls++
		response, err := provider.Complete(ctx, request)
		if err == nil {
			return response, "", ""
		}
		// A failed call may still have used tokens the provider did not report, so what earlier calls reported stays as
		// a lower bound, marked partial (#1000).
		result.Usage.Partial = true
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
