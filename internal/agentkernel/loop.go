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
// back to the model.
func Run(ctx context.Context, provider Provider, binding Binding, messages []Message, specs []ToolSpec,
	executor ToolExecutor, limits Limits) Result {
	result := Result{Transcript: slices.Clone(messages), Usage: TokenUsage{Input: Count(0), Output: Count(0),
		CachedInput: Count(0), CacheWriteInput: Count(0)}}
	end := func(outcome Outcome, detail string) Result {
		result.Outcome, result.Detail = outcome, detail
		return result
	}
	for {
		if ctx.Err() != nil {
			return end(OutcomeCancelled, "the host cancelled the execution")
		}
		if result.Iterations >= limits.MaxIterations {
			return end(OutcomeExhausted, "no model turns remain")
		}
		result.Iterations++
		response, outcome, detail := turn(ctx, provider, ProviderRequest{Binding: binding, Messages: result.Transcript,
			Tools: specs, MaxOutputTokens: min(binding.MaxOutputTokens, limits.MaxOutputTokens)}, limits, &result)
		if outcome != "" {
			return end(outcome, detail)
		}
		result.Transcript = append(result.Transcript, Message{Role: RoleAssistant, Content: response.Text,
			ToolCalls: response.ToolCalls, Replay: response.Replay})
		switch {
		case response.Stop == StopRefused:
			return end(OutcomeFailed, "the provider refused")
		case len(response.ToolCalls) > 0:
			for _, call := range response.ToolCalls {
				if ctx.Err() != nil {
					return end(OutcomeCancelled, "the host cancelled the execution")
				}
				result.ToolCalls++
				outcome := ToolResult{CallID: call.ID, Status: ToolRefused, Error: "tool " + call.Name + " was not offered"}
				if slices.ContainsFunc(specs, func(spec ToolSpec) bool { return spec.Name == call.Name }) {
					outcome = executor.Execute(ctx, call)
					outcome.CallID = call.ID
				}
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
			result.Usage = result.Usage.add(response.Usage)
			return response, "", ""
		}
		// A failed call may still have used tokens the provider did not report, so the account becomes unknown.
		result.Usage = result.Usage.add(TokenUsage{})
		var failure *ProviderError
		if !errors.As(err, &failure) {
			return ProviderResponse{}, OutcomeFailed, "the provider returned an untyped error: " + err.Error()
		}
		if ctx.Err() != nil || failure.Class == ProviderCancelled || failure.Class == ProviderDeadline {
			return ProviderResponse{}, OutcomeCancelled, "the provider call was cancelled: " + failure.Detail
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
