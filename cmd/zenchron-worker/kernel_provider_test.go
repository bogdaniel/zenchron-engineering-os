package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel/scripted"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const nativeScripted = "native-scripted"

// kernelHarness runs the worker's ordinary run path with the native harness as the profile's provider (#256 K3).
func kernelHarness(t *testing.T, steps ...scripted.Step) (*runHarness, *scripted.Provider, *kernelProvider) {
	t.Helper()
	harness := newRunHarness(t, "exit 0", nil)
	model := scripted.New(steps...)
	provider := &kernelProvider{id: nativeScripted, version: "scripted 1", model: model,
		binding: agentkernel.Binding{Provider: nativeScripted, Model: defaultModel, MaxOutputTokens: 1000},
		limits:  agentkernel.Limits{MaxIterations: 4, MaxRetries: 1, MaxOutputTokens: 1000}}
	harness.runner.providers[nativeScripted] = provider
	// No tools by default, so these tests run on any platform; tool tests ask for them (native_tools_test.go).
	harness.command.Profile.Provider, harness.command.Profile.Tools = nativeScripted, nil
	return harness, model, provider
}

func TestNativeHarnessRunsAnAttemptThroughTheWorkerLifecycle(t *testing.T) {
	harness, model, _ := kernelHarness(t, scripted.Step{Response: agentkernel.ProviderResponse{Text: "Nothing to change.",
		Stop: agentkernel.StopEnd, Usage: agentkernel.TokenUsage{Input: agentkernel.Count(120), Output: agentkernel.Count(8),
			CachedInput: agentkernel.Count(20), CacheWriteInput: agentkernel.Count(0)}}})
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.lastResult()
	if result.Status != "succeeded" || result.TerminationReason != workerapi.TerminationCompleted ||
		result.ProviderVersion != "scripted 1" || !strings.Contains(result.Output, "Nothing to change.") {
		t.Fatalf("native run result = status %q reason %q version %q output %q", result.Status, result.TerminationReason,
			result.ProviderVersion, result.Output)
	}
	if result.Usage == nil || result.Usage.InputTokens != 120 || result.Usage.OutputTokens != 8 ||
		result.Usage.CachedInputTokens == nil || *result.Usage.CachedInputTokens != 20 ||
		result.Usage.CacheWriteInputTokens == nil || *result.Usage.CacheWriteInputTokens != 0 {
		t.Fatalf("usage = %+v", result.Usage)
	}
	// The model got the same task prompt a CLI agent gets: one owner of prompt construction.
	requests := model.Requests()
	if len(requests) != 1 || requests[0].Messages[0].Content != cliPrompt(harness.command) {
		t.Fatalf("the model did not receive the worker's task prompt: %+v", requests)
	}
	requireNoIsolationPolicy(t, harness, model)
}

// requireNoIsolationPolicy fails when any request the model received names the run's isolation policy (#904): the
// other-run deny globs, the worktrees root (and so the npm caches beside it), the checkout or the home directory. The
// policy belongs in the sandbox profile only. ProviderRequest is the whole model input: adapters encode only its fields.
// Tool output names paths relative to the worktree, so an absolute path under the root in a request is a leak.
func requireNoIsolationPolicy(t *testing.T, harness *runHarness, model *scripted.Provider) {
	t.Helper()
	root := filepath.Dir(harness.worktree)
	needles, err := runIsolationPatterns(root, harness.command.ProjectID, harness.command.ID)
	if err != nil {
		t.Fatal(err)
	}
	needles = append(needles, root, harness.repository)
	if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
		needles = append(needles, home)
	}
	wire, err := json.Marshal(model.Requests())
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range needles {
		encoded, _ := json.Marshal(needle)
		if bytes.Contains(wire, encoded[1:len(encoded)-1]) {
			t.Errorf("a model request carries isolation policy text %q", needle)
		}
	}
}

// #904: a native run whose tools hit the sandbox still sends the model only the task prompt and tool results.
func TestNativeHarnessSendsNoIsolationPolicyToTheModel(t *testing.T) {
	if !claudeSandboxAvailable() {
		t.Skip("native tools need the macOS host sandbox (#872)")
	}
	harness, _, _ := kernelHarness(t)
	calls := toolTurn(toolCall("link", "read_file", `{"path":"leak"}`),
		toolCall("wlink", "write_file", `{"path":"outside/pwn","content":"x"}`),
		toolCall("s", "search", `{"pattern":"canary"}`), toolCall("up", "read_file", `{"path":"../x"}`))
	model := scripted.New(scripted.Step{Response: calls.Response, Before: func() {
		secret := filepath.Join(filepath.Dir(harness.worktree), "00000000000000000000000000000002", "secret.txt")
		plantSymlinks(t, harness.worktree, secret, map[string]string{"leak": secret, "outside": filepath.Dir(secret)})
	}}, finalTurn)
	harness.runner.providers[nativeScripted].(*kernelProvider).model = model
	harness.command.Profile.Tools = []string{"code.write"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	requests := model.Requests()
	if len(requests) != 2 || len(toolResults(model)) != 4 {
		t.Fatalf("the tool round did not reach the model: %d requests, results %+v", len(requests), toolResults(model))
	}
	if leak := toolResults(model)["link"]; !leak.IsError {
		t.Fatalf("the sandbox denial was not exercised: %+v", leak)
	}
	requireNoIsolationPolicy(t, harness, model)
}

// A rate-limited native provider takes the same #73 path as a CLI usage limit: the attempt is not charged and the
// provider is held unready.
func TestNativeHarnessRateLimitIsAProviderInterruption(t *testing.T) {
	harness, _, provider := kernelHarness(t, scripted.Step{Err: &agentkernel.ProviderError{
		Class: agentkernel.ProviderRateLimited, Detail: "429 too many requests"}})
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.lastResult()
	if result.Status != "failed" || result.TerminationReason != workerapi.TerminationProviderUnavailable ||
		!strings.Contains(result.Error, "rate_limited") {
		t.Fatalf("rate-limited run = status %q reason %q error %q", result.Status, result.TerminationReason, result.Error)
	}
	if provider.readyForRuns() || provider.status(t.Context()).Ready {
		t.Fatal("the native provider is still offered runs after a rate limit")
	}
}

func TestNativeHarnessFailureEndsTheAttemptWithoutUsageItCannotKnow(t *testing.T) {
	harness, _, provider := kernelHarness(t, scripted.Step{Err: &agentkernel.ProviderError{Class: agentkernel.ProviderAuth,
		Detail: "invalid key"}})
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.lastResult()
	if result.Status != "failed" || result.TerminationReason != workerapi.TerminationProviderExit ||
		!strings.Contains(result.Error, "auth") || result.Usage != nil {
		t.Fatalf("failed run = status %q reason %q error %q usage %+v", result.Status, result.TerminationReason,
			result.Error, result.Usage)
	}
	if !provider.readyForRuns() {
		t.Fatal("a task failure held the provider unready")
	}
}

// A native attempt stopped by the wall-clock limit is reported as such, not as a cancellation nobody asked for.
func TestNativeHarnessWallClockLimitIsATimeout(t *testing.T) {
	harness, _, provider := kernelHarness(t, scripted.Step{Block: true})
	harness.runner.limits.wallClock = 200 * time.Millisecond
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.lastResult()
	if result.Status != "failed" || result.TerminationReason != workerapi.TerminationWallClock {
		t.Fatalf("timed-out run = status %q reason %q error %q", result.Status, result.TerminationReason, result.Error)
	}
	if !provider.readyForRuns() {
		t.Fatal("a timeout held the provider unready")
	}
}

// #256 K8: a native attempt streams its progress through the run's ordinary event feed, as a CLI attempt does.
func TestNativeHarnessStreamsProgressEvents(t *testing.T) {
	harness, _, _ := kernelHarness(t, scripted.Step{Response: agentkernel.ProviderResponse{Text: "Checked the parser.",
		Stop: agentkernel.StopEnd, Usage: agentkernel.TokenUsage{Input: agentkernel.Count(40), Output: agentkernel.Count(6),
			CachedInput: agentkernel.Count(0), CacheWriteInput: agentkernel.Count(0)}}})
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	events := harness.eventText()
	for _, want := range []string{"message: Checked the parser.", "usage: 40 input tokens, 6 output tokens"} {
		if !strings.Contains(events, want) {
			t.Fatalf("events lack %q:\n%s", want, events)
		}
	}
}

// #256 K5: a native attempt's typed result travels the one result channel every run uses: the fenced block its final
// message ends with, extracted by the run path, not by the harness.
func TestNativeHarnessFinalMessageCarriesTheTypedResult(t *testing.T) {
	final := "Reviewed.\n```" + workerapi.ResultFence + "\n{\"verdict\":\"accept\"}\n```"
	harness, _, _ := kernelHarness(t, scripted.Step{Response: agentkernel.ProviderResponse{Text: final,
		Stop: agentkernel.StopEnd}})
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.lastResult(); result.Result != `{"verdict":"accept"}` {
		t.Fatalf("native typed result = %q (status %q, error %q)", result.Result, result.Status, result.Error)
	}
}
