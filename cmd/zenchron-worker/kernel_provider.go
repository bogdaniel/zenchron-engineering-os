package main

import (
	"context"
	"errors"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// kernelProvider executes an attempt through the native harness (#256 K3): the bounded agentkernel loop against a
// model Provider. It shares the CLI provider's run lifecycle, prompt, readiness hold and result handling; only one
// attempt's execution differs. No worker registers it yet: the default backend stays the CLIs, and no metered API
// provider exists until K6/K9 are approved. Its tools run in the host sandbox (native_tools.go).
type kernelProvider struct {
	providerHold
	id      string
	version string
	model   agentkernel.Provider
	binding agentkernel.Binding
	limits  agentkernel.Limits
}

func (provider *kernelProvider) versionLabel() string { return provider.version }

func (provider *kernelProvider) readyForRuns() bool {
	return provider.unavailableHold(time.Now()) == ""
}

func (provider *kernelProvider) status(context.Context) workerapi.ProviderStatus {
	status := workerapi.ProviderStatus{ID: provider.id, Version: provider.version, Ready: true}
	if hold := provider.unavailableHold(time.Now()); hold != "" {
		status.Ready, status.Reason = false, hold
	}
	return status
}

func (provider *kernelProvider) execute(ctx context.Context, command workerapi.AgentRunCommand, workspace runWorkspace,
	_ runLimits, emit func(kind, message string)) (executionResult, error) {
	emit("status", provider.id+" "+provider.version+" started")
	// Tools run only in the host sandbox (#256 K4); without it a run that needs tools is refused, never unconfined.
	specs := nativeToolSpecs(command.Profile.Tools)
	var tools agentkernel.ToolExecutor
	if len(specs) > 0 {
		confined, err := newConfinedTools(workspace)
		if err != nil {
			return executionResult{reason: workerapi.TerminationWorkerError}, err
		}
		tools = confined
	}
	result := agentkernel.Run(ctx, provider.model, provider.binding,
		[]agentkernel.Message{{Role: agentkernel.RoleUser, Content: cliPrompt(command)}}, specs, tools, provider.limits)
	execution := executionResult{output: result.FinalText, usage: workerUsage(result.Usage)}
	switch result.Outcome {
	case agentkernel.OutcomeCompleted:
		execution.reason = workerapi.TerminationCompleted
		return execution, nil
	case agentkernel.OutcomeBlocked:
		// The same #73 path as a CLI's usage-limit refusal: the attempt is not charged and the provider is held.
		execution.reason = workerapi.TerminationProviderUnavailable
		until := time.Now().Add(providerUnavailableBackoff)
		return execution, providerFailure{message: result.Detail, unavailableUntil: until}
	case agentkernel.OutcomeCancelled:
		execution.reason = workerapi.TerminationCancelled
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			execution.reason = workerapi.TerminationWallClock
		}
		return execution, errors.New("native harness: " + result.Detail)
	default:
		execution.reason = workerapi.TerminationProviderExit
		return execution, providerFailure{message: result.Detail}
	}
}

// workerUsage carries the harness's account onto the wire. The wire's input and output counts cannot say unknown yet
// (K0 widens them), so an account with either unknown is reported as no usage rather than as a wrong number.
func workerUsage(usage agentkernel.TokenUsage) *workerapi.Usage {
	if usage.Input == nil || usage.Output == nil {
		return nil
	}
	return &workerapi.Usage{InputTokens: *usage.Input, OutputTokens: *usage.Output, CachedInputTokens: usage.CachedInput,
		CacheWriteInputTokens: usage.CacheWriteInput}
}
