package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"sync"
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
	// contextWindow, when set, refuses a task prompt that cannot fit before any model call.
	contextWindow int64
	// toolCalling is the operator's declaration that the endpoint supports function calling; without it no tools are
	// offered, whatever the profile asks for.
	toolCalling bool
	// probe, when set, is the endpoint's readiness check; a provider without one (tests) is ready.
	probe func(ctx context.Context) error

	readinessMu sync.RWMutex
	probed      bool
	probeError  string
}

func (provider *kernelProvider) versionLabel() string { return provider.version }

func (provider *kernelProvider) readyForRuns() bool {
	if provider.unavailableHold(time.Now()) != "" {
		return false
	}
	provider.readinessMu.RLock()
	defer provider.readinessMu.RUnlock()
	return provider.probe == nil || provider.probed && provider.probeError == ""
}

// status probes the endpoint, so readiness follows the endpoint's own model list on every heartbeat.
func (provider *kernelProvider) status(ctx context.Context) workerapi.ProviderStatus {
	if provider.probe != nil {
		// Short, so unreachable endpoints cannot hold the worker's heartbeat past its liveness window.
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := provider.probe(probeCtx)
		cancel()
		provider.readinessMu.Lock()
		provider.probed, provider.probeError = true, ""
		if err != nil {
			provider.probeError = truncateText(err.Error(), 100)
		}
		provider.readinessMu.Unlock()
	}
	// File edits need both the operator's tool-calling declaration and the host sandbox the tools run in (#256 K6).
	launcher, sandboxErr := verificationLauncher(runtime.GOOS, exec.LookPath)
	status := workerapi.ProviderStatus{ID: provider.id, Version: provider.version, Ready: provider.readyForRuns(),
		NoFileEdits: !(provider.toolCalling || provider.probe == nil) || launcher == "" || sandboxErr != nil}
	provider.readinessMu.RLock()
	status.Reason = provider.probeError
	provider.readinessMu.RUnlock()
	if hold := provider.unavailableHold(time.Now()); hold != "" {
		status.Ready, status.Reason = false, hold
	}
	return status
}

func (provider *kernelProvider) execute(ctx context.Context, command workerapi.AgentRunCommand, workspace runWorkspace,
	_ runLimits, emit func(kind, message string)) (executionResult, error) {
	emit("status", provider.id+" "+provider.version+" started")
	prompt := cliPrompt(command)
	// ponytail: about four bytes a token; a tokenizer-exact count needs the model's tokenizer, which the endpoint owns.
	if estimate := int64(len(prompt)/4) + provider.binding.MaxOutputTokens; provider.contextWindow > 0 &&
		estimate > provider.contextWindow {
		// Reported as the run's error, without a readiness hold: the endpoint is fine, the task does not fit it.
		return executionResult{reason: workerapi.TerminationWorkerError}, providerFailure{message: fmt.Sprintf(
			"the task needs about %d tokens with its output, more than the %d-token context window of %s", estimate,
			provider.contextWindow, provider.id)}
	}
	// Tools run only in the host sandbox (#256 K4); without it a run that needs tools is refused, never unconfined.
	// A model the operator did not declare tool-capable is offered none.
	var specs []agentkernel.ToolSpec
	if provider.toolCalling || provider.probe == nil {
		specs = nativeToolSpecs(command.Profile.Tools)
	}
	var tools agentkernel.ToolExecutor
	if len(specs) > 0 {
		confined, err := newConfinedTools(workspace)
		if err != nil {
			return executionResult{reason: workerapi.TerminationWorkerError}, err
		}
		tools = confined
	}
	result := agentkernel.Run(ctx, provider.model, provider.binding,
		[]agentkernel.Message{{Role: agentkernel.RoleUser, Content: prompt}}, specs, tools, provider.limits,
		func(event agentkernel.Event) { emitNativeEvent(event, emit) })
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

// workerUsage carries the harness's account onto the wire. The wire's input and output counts cannot say unknown, so
// an account that knows only one of them reports it marked partial, the other as a lower bound of zero (#1000); an
// account that knows neither is no usage.
func workerUsage(usage agentkernel.TokenUsage) *workerapi.Usage {
	if usage.Input == nil && usage.Output == nil {
		return nil
	}
	reported := &workerapi.Usage{InputTokens: knownOrZero(usage.Input), OutputTokens: knownOrZero(usage.Output),
		CachedInputTokens: usage.CachedInput, CacheWriteInputTokens: usage.CacheWriteInput,
		Partial: usage.Partial || usage.Input == nil || usage.Output == nil}
	// Cached and cache-write input are parts of the input; beyond a lower-bound input they are unknown, never refused.
	if !reported.ValidUsage() {
		reported.CachedInputTokens, reported.CacheWriteInputTokens = nil, nil
	}
	return reported
}

func knownOrZero(count *int64) int64 {
	if count == nil {
		return 0
	}
	return *count
}

// emitNativeEvent reports a native harness event through the run's progress feed, in the kinds a CLI run uses
// (#256 K8): model text as a message, its usage, and each tool call by name. The run's reporter redacts and bounds them.
func emitNativeEvent(event agentkernel.Event, emit func(kind, message string)) {
	switch event.Kind {
	case agentkernel.EventTurn:
		emit("message", event.Text)
		if event.Usage.Input != nil && event.Usage.Output != nil {
			emit("usage", fmt.Sprintf("%d input tokens, %d output tokens", *event.Usage.Input, *event.Usage.Output))
		}
	case agentkernel.EventTool:
		emit("tool", event.Tool)
	}
}
