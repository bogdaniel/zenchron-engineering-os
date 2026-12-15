package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	maxCLILineSize       = 1 << 20
	cliDetectionTimeout  = 15 * time.Second
	cliTerminationGrace  = 10 * time.Second
	cliWatchdogInterval  = time.Second
	maxProviderVersion   = 100
	cliOperatingContract = "Work only inside the current directory. Do not commit, push, or switch branches; " +
		"Zenchron commits and publishes the result. Keep tool caches in the system temporary directory, and remove " +
		"caches, build outputs, and temporary files you created; " +
		"only intended source changes may remain. Finish with a short summary of what changed and how it was checked."
)

// cliProvider adapts one installed coding CLI to the run lifecycle. The adapters differ only in the
// arguments they need and the event lines they print; process ownership and limits are shared.
// ponytail: process groups are POSIX-only; add a Windows job-object variant if Windows workers are needed.
type cliProvider struct {
	id          string
	binary      string
	versionArgs []string
	readyArgs   []string
	isReady     func(output []byte, err error) bool
	args        func(command workerapi.AgentRunCommand, workspace runWorkspace) []string
	parse       func(line []byte) []cliEvent
	// confinement, when set, proves at detection time that the CLI's sandbox enforces the worker's
	// filesystem rules on this machine. A provider that fails it is not ready.
	confinement func(ctx context.Context, binary string) error
	// commandSandbox reports whether the provider's sandbox for repository commands exists on this
	// machine. Nil means the provider sandboxes every command and is ready only when that is proven.
	commandSandbox func() bool
	// commandSandboxTest, when set, proves at detection time that the sandbox for repository commands
	// confines them; until it has passed, the provider gets no shell.
	commandSandboxTest func(ctx context.Context, binary string) error

	path        string
	version     string
	readinessMu sync.RWMutex
	ready       bool
	// reason says why an installed provider is not ready.
	reason               string
	sandboxVerified      bool
	commandSandboxProven bool
	providerHold
}

// cliEvent is one provider output line normalized to what the run lifecycle understands.
type cliEvent struct {
	kind         string
	message      string
	toolStarted  string
	toolFinished string
	output       string
	failure      string
	usage        *workerapi.Usage
	// finalUsage says usage is the provider's final account of the whole stream (Claude Code's result event), so it is
	// complete however the process ends afterwards (#1000).
	finalUsage bool
}

// runWorkspace is where one attempt executes and what its processes may see beyond it.
type runWorkspace struct {
	path        string
	environment []string
	// readPaths are extra locations a sandboxed provider may read but not write, even inside the writable
	// temporary directory: the agent's Git directory, the project's npm cache, and whatever the operator
	// listed, such as a dependency cache.
	readPaths []string
	// denyPaths are locations a sandboxed provider must not read. The read paths may lie inside them and
	// stay readable because the more specific rule wins in both provider sandboxes.
	denyPaths []string
	// denyPatterns cover everything in the worktrees root except the run's own location. Unlike denyPaths,
	// a pattern wins over every allow rule, so none may match the worktree or its ancestors.
	denyPatterns []string
	// agentEnvironment is added to the provider's environment only: the agent's own Git directory, its
	// temporary directory, and the offline npm cache. The worker's Git and verification do not use it.
	agentEnvironment []string
	// tempDir is the run's own temporary directory, writable in the sandbox; the shared temporary
	// directory is not. Empty means the shared one.
	tempDir string
	// repositoryEnvironment is the operator's worker.json environment for the repository: the only environment a
	// verification guest may receive (#869), never the worker's own.
	repositoryEnvironment map[string]string
	// owner holds the attempt's exclusive claim on the worktree and starts every process in it.
	owner *worktreeOwner
	// commandSandbox is set by the provider: its sandbox for repository commands exists on this machine.
	commandSandbox bool
}

type executionResult struct {
	output string
	reason string
	usage  *workerapi.Usage
}

func (provider *cliProvider) detect(ctx context.Context) {
	provider.path, provider.version = "", ""
	provider.setReadiness(false, provider.confinement == nil, "")
	path, err := exec.LookPath(provider.binary)
	if err != nil {
		return
	}
	provider.path = path
	if output, err := provider.probe(ctx, provider.versionArgs); err == nil {
		line, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
		provider.version = truncateText(strings.TrimSpace(line), maxProviderVersion)
	}
	output, err := provider.probe(ctx, provider.readyArgs)
	if !provider.isReady(output, err) {
		provider.setReadiness(false, provider.confinement == nil, authReadinessReason(provider.id, output, err))
		return
	}
	if provider.confinement != nil {
		confinementCtx, cancel := context.WithTimeout(ctx, workerHeartbeatInterval)
		err := provider.confinement(confinementCtx, provider.path)
		unfinished := confinementCtx.Err() != nil
		cancel()
		if reason := confinementFailureReason(err, unfinished); reason != "" {
			if err != nil && !unfinished {
				log.Printf("%s is not ready: %v", provider.id, err)
			}
			provider.setReadiness(false, false, reason)
			return
		}
	}
	provider.setReadiness(true, true, "")
}

func (provider *cliProvider) probe(ctx context.Context, args []string) ([]byte, error) {
	probeCtx, cancel := context.WithTimeout(ctx, cliDetectionTimeout)
	defer cancel()
	command := exec.CommandContext(probeCtx, provider.path, args...)
	command.Env = providerEnvironment(os.Environ())
	ownProcessGroup(command)
	command.WaitDelay = workerHeartbeatInterval
	output, err := command.CombinedOutput()
	if command.Process != nil {
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	return output, err
}

func (provider *cliProvider) refreshReadiness(ctx context.Context) {
	if provider.path == "" {
		return
	}
	provider.readinessMu.RLock()
	sandboxFailed := !provider.sandboxVerified && provider.reason == "sandbox self-test failed"
	provider.readinessMu.RUnlock()
	if sandboxFailed {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, workerHeartbeatInterval)
	defer cancel()
	output, err := provider.probe(probeCtx, provider.readyArgs)
	if !provider.isReady(output, err) {
		provider.readinessMu.Lock()
		provider.ready = false
		provider.reason = authReadinessReason(provider.id, output, err)
		provider.readinessMu.Unlock()
		return
	}
	provider.readinessMu.RLock()
	sandboxVerified, reason := provider.sandboxVerified, provider.reason
	provider.readinessMu.RUnlock()
	if !sandboxVerified && reason != "sandbox self-test failed" && provider.confinement != nil {
		confinementCtx, cancel := context.WithTimeout(ctx, workerHeartbeatInterval)
		err := provider.confinement(confinementCtx, provider.path)
		unfinished := confinementCtx.Err() != nil
		cancel()
		if reason := confinementFailureReason(err, unfinished); reason != "" {
			if err != nil && !unfinished {
				log.Printf("%s is not ready: %v", provider.id, err)
			}
			provider.setReadiness(false, false, reason)
			return
		}
		sandboxVerified = true
	}
	if !sandboxVerified {
		return
	}
	provider.readinessMu.Lock()
	provider.ready, provider.sandboxVerified, provider.reason = true, sandboxVerified, ""
	provider.readinessMu.Unlock()
}

// confinementFailureReason says why a provider whose sandbox self-test did not pass is not ready, or
// nothing when it passed. Only a proven escape is final; a test that did not finish is retried.
func confinementFailureReason(err error, unfinished bool) string {
	switch {
	case errors.Is(err, errConfinementViolation):
		return "sandbox self-test failed"
	case errors.Is(err, errSandboxUnusable):
		return "sandbox self-test could not run Git in a run location"
	case unfinished || err != nil:
		return "sandbox verification pending"
	}
	return ""
}

func authReadinessReason(providerID string, output []byte, err error) string {
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) && exitError.ExitCode() == 1 {
			switch providerID {
			case workerapi.ProviderCodex:
				if strings.Contains(strings.ToLower(string(output)), "not logged in") {
					return "not signed in"
				}
			case workerapi.ProviderClaude:
				var status struct {
					LoggedIn *bool `json:"loggedIn"`
				}
				if json.Unmarshal(output, &status) == nil && status.LoggedIn != nil && !*status.LoggedIn {
					return "not signed in"
				}
			}
		}
		return "auth status unavailable"
	}
	return "auth status unavailable"
}

func (provider *cliProvider) setReadiness(ready, sandboxVerified bool, reason string) {
	provider.readinessMu.Lock()
	provider.ready, provider.sandboxVerified, provider.reason = ready, sandboxVerified, reason
	provider.readinessMu.Unlock()
}

func (provider *cliProvider) readyForRuns() bool {
	if provider.unavailableHold(time.Now()) != "" {
		return false
	}
	provider.readinessMu.RLock()
	defer provider.readinessMu.RUnlock()
	return provider.ready
}

func (provider *cliProvider) status(ctx context.Context) workerapi.ProviderStatus {
	provider.refreshReadiness(ctx)
	provider.readinessMu.RLock()
	ready, reason := provider.ready, provider.reason
	provider.readinessMu.RUnlock()
	if hold := provider.unavailableHold(time.Now()); hold != "" {
		ready, reason = false, hold
	}
	return workerapi.ProviderStatus{ID: provider.id, Version: provider.version, Ready: ready,
		Reason: reason, SandboxedCommands: ready && provider.sandboxesCommands()}
}

func (provider *cliProvider) sandboxesCommands() bool {
	if provider.commandSandbox == nil {
		return true
	}
	if !provider.commandSandbox() {
		return false
	}
	provider.readinessMu.RLock()
	defer provider.readinessMu.RUnlock()
	return provider.commandSandboxTest == nil || provider.commandSandboxProven
}

// proveCommandSandbox runs the command sandbox's self-test once; the shell is offered only if it passed.
// ponytail: not retried until the worker restarts, because the test costs a model call.
func (provider *cliProvider) proveCommandSandbox(ctx context.Context) {
	if provider.commandSandboxTest == nil || provider.commandSandbox == nil || !provider.commandSandbox() {
		return
	}
	err := provider.commandSandboxTest(ctx, provider.path)
	if err != nil {
		log.Printf("%s gets no shell: its sandbox self-test did not pass: %v", provider.id, err)
	}
	provider.readinessMu.Lock()
	provider.commandSandboxProven = err == nil
	provider.readinessMu.Unlock()
}

// inheritedEnvironment names the only worker variables that provider and verification processes
// inherit: what a CLI and a build tool need to find programs, the user's directories, certificates and
// proxies. Everything else in the worker's environment, such as tokens and connection strings of the
// developer's shell, never reaches an agent, so it cannot end up in an event or a pull request.
// Operators add what a repository needs under `environment` in the worker configuration.
var inheritedEnvironment = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "TMPDIR", "TZ", "LANG", "LANGUAGE", "__CF_USER_TEXT_ENCODING",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"CODEX_HOME", "CLAUDE_CONFIG_DIR",
}

// providerEnvironment reduces the worker's environment to the inherited names. The worker's own Git
// push does not use this environment.
func providerEnvironment(environment []string) []string {
	return slices.DeleteFunc(slices.Clone(environment), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return !slices.Contains(inheritedEnvironment, name) && !strings.HasPrefix(name, "LC_")
	})
}

// reservedEnvironmentName reports names an operator may not set for a repository: worker and GitHub
// credentials, and provider API keys, which would silently switch a subscription-authenticated CLI to
// paid API billing.
func reservedEnvironmentName(name string) bool {
	reserved := []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN",
		"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "CODEX_API_KEY", "SSH_AUTH_SOCK"}
	return strings.HasPrefix(name, "ZENCHRON_") || slices.Contains(reserved, name)
}

func cliPrompt(command workerapi.AgentRunCommand) string {
	var prompt strings.Builder
	if persona := command.Profile.Persona; persona != nil {
		fmt.Fprintf(&prompt, "Persona: %s (version %d)\nRole: %s\n", persona.Name, persona.Version, persona.Role)
		for _, responsibility := range persona.Responsibilities {
			prompt.WriteString("Responsibility: " + responsibility + "\n")
		}
		if instructions := strings.TrimSpace(persona.Instructions); instructions != "" {
			prompt.WriteString("Persona instructions: " + instructions + "\n")
		}
		if behavior := strings.TrimSpace(persona.Behavior); behavior != "" {
			prompt.WriteString("Behavior: " + behavior + "\n")
		}
		if review := strings.TrimSpace(persona.ReviewSpecialization); review != "" {
			prompt.WriteString("Review specialization: " + review + "\n")
		}
		prompt.WriteString("\n")
	}
	if system := strings.TrimSpace(command.Profile.SystemPrompt); system != "" {
		prompt.WriteString(system + "\n\n")
	}
	if goal := strings.TrimSpace(command.Profile.GoalPrompt); goal != "" {
		prompt.WriteString("Goal: " + goal + "\n\n")
	}
	prompt.WriteString(command.Prompt + "\n\n" + cliOperatingContract + "\n")
	return prompt.String()
}

func (provider *cliProvider) execute(
	ctx context.Context, command workerapi.AgentRunCommand, workspace runWorkspace, limits runLimits,
	emit func(kind, message string),
) (executionResult, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	workspace.commandSandbox = provider.sandboxesCommands()
	process := workspace.owner.command(runCtx, append([]string{provider.path}, provider.args(command, workspace)...))
	process.Dir = workspace.path
	// The agent must not depend on, or be able to read, the user's personal Git configuration.
	process.Env = append(append([]string{"GIT_CONFIG_GLOBAL=" + os.DevNull}, workspace.environment...), workspace.agentEnvironment...)
	process.Stdin = strings.NewReader(cliPrompt(command))
	session := &cliSession{parse: provider.parse, emit: emit, lastActivity: time.Now(), openTools: map[string]bool{}}
	stderr := &tailBuffer{limit: 2048}
	process.Stdout, process.Stderr = &lineWriter{handle: session.handle}, stderr
	sweep, err := workspace.owner.start(process)
	if err != nil {
		return executionResult{reason: workerapi.TerminationWorkerError}, fmt.Errorf("start %s: %w", provider.id, err)
	}
	emit("status", fmt.Sprintf("%s %s started", provider.id, provider.version))
	stopWatchdog := session.watch(runCtx, limits, cancel)
	waitErr := process.Wait()
	stopWatchdog()
	sweep()
	if errors.Is(waitErr, exec.ErrWaitDelay) && process.ProcessState.Success() {
		// The provider exited cleanly but something it started kept its output open; the sweep stopped it.
		waitErr = nil
	}
	return session.result(ctx, waitErr, stderr.String())
}

// cliSession tracks one provider process: its normalized result and how recently it showed activity.
type cliSession struct {
	parse func(line []byte) []cliEvent
	emit  func(kind, message string)

	mu           sync.Mutex
	lastActivity time.Time
	openTools    map[string]bool
	output       string
	failure      string
	usage        *workerapi.Usage
	finalUsage   bool
	timeout      string
}

func (session *cliSession) handle(line []byte) {
	// One provider line can carry several events, for example a message followed by the tool it starts.
	events := session.parse(line)
	session.mu.Lock()
	session.lastActivity = time.Now()
	for _, event := range events {
		if event.toolStarted != "" {
			session.openTools[event.toolStarted] = true
		}
		delete(session.openTools, event.toolFinished)
		if event.output != "" {
			session.output = event.output
		}
		if event.failure != "" {
			session.failure = event.failure
		}
		if event.usage != nil {
			session.usage, session.finalUsage = event.usage, event.finalUsage
		}
	}
	session.mu.Unlock()
	for _, event := range events {
		if event.kind != "" && event.message != "" {
			session.emit(event.kind, event.message)
		}
	}
}

// watch stops a silent provider. A provider waiting on its own running tool gets the longer tool limit:
// a long test run is activity, not idleness.
func (session *cliSession) watch(ctx context.Context, limits runLimits, cancel context.CancelFunc) func() {
	watchCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(cliWatchdogInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
			}
			session.mu.Lock()
			limit, reason := limits.inactivity, workerapi.TerminationInactivity
			if len(session.openTools) > 0 {
				limit, reason = limits.toolActivity, workerapi.TerminationToolTimeout
			}
			expired := time.Since(session.lastActivity) > limit
			if expired {
				session.timeout = reason
			}
			session.mu.Unlock()
			if expired {
				cancel()
				return
			}
		}
	}()
	return func() {
		stop()
		<-done
	}
}

func (session *cliSession) result(ctx context.Context, waitErr error, stderr string) (executionResult, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	reason, err := session.termination(ctx, waitErr, stderr)
	result := executionResult{output: session.output, usage: session.usage, reason: reason}
	// #1000: only a stream that finished, or whose final account was observed, reports complete usage. Any other end (a
	// timeout, a cancellation, a provider failure, a nonzero exit) may follow usage the provider never reported.
	if err != nil && !session.finalUsage {
		result.usage = lowerBound(session.usage)
	}
	return result, err
}

// termination classifies how the provider stream ended; a nil error is a finished run.
func (session *cliSession) termination(ctx context.Context, waitErr error, stderr string) (string, error) {
	switch {
	case session.timeout != "":
		return session.timeout, fmt.Errorf("provider stopped after %s", session.timeout)
	case ctx.Err() != nil:
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return workerapi.TerminationWallClock, ctx.Err()
		}
		return workerapi.TerminationCancelled, ctx.Err()
	case session.failure != "":
		failure := providerFailure{message: session.failure}
		if until, unavailable := providerUnavailableUntil(session.failure, time.Now()); unavailable {
			failure.unavailableUntil = until
			return workerapi.TerminationProviderUnavailable, failure
		}
		return workerapi.TerminationProviderExit, failure
	case waitErr != nil:
		return workerapi.TerminationProviderExit, fmt.Errorf("provider exited: %w: %s", waitErr, stderr)
	case strings.TrimSpace(session.output) == "":
		return workerapi.TerminationProviderExit, errors.New("provider finished without a final message")
	}
	return workerapi.TerminationCompleted, nil
}

// lowerBound marks observed usage as a lower bound (#1000): the provider may have used more after its last usage event.
func lowerBound(usage *workerapi.Usage) *workerapi.Usage {
	if usage == nil {
		return nil
	}
	partial := *usage
	partial.Partial = true
	return &partial
}

// lineWriter hands complete output lines to handle. Oversized lines are dropped, not buffered.
type lineWriter struct {
	handle   func(line []byte)
	buffer   []byte
	overflow bool
}

func (writer *lineWriter) Write(data []byte) (int, error) {
	written := len(data)
	for len(data) > 0 {
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			writer.append(data)
			break
		}
		writer.append(data[:end])
		if !writer.overflow && len(bytes.TrimSpace(writer.buffer)) > 0 {
			writer.handle(writer.buffer)
		}
		writer.buffer, writer.overflow = writer.buffer[:0], false
		data = data[end+1:]
	}
	return written, nil
}

func (writer *lineWriter) append(data []byte) {
	if writer.overflow || len(writer.buffer)+len(data) > maxCLILineSize {
		writer.buffer, writer.overflow = writer.buffer[:0], true
		return
	}
	writer.buffer = append(writer.buffer, data...)
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	limit int
	data  []byte
}

func (buffer *tailBuffer) Write(data []byte) (int, error) {
	buffer.data = append(buffer.data, data...)
	if len(buffer.data) > buffer.limit {
		buffer.data = buffer.data[len(buffer.data)-buffer.limit:]
	}
	return len(data), nil
}

func (buffer *tailBuffer) String() string { return strings.ToValidUTF8(string(buffer.data), "") }

func truncateText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return strings.ToValidUTF8(value[:limit], "")
}

// providerFailure is a failure the provider itself reported, such as an exhausted usage limit; its message is what the
// operator needs to see on the run, not only in the event log.
type providerFailure struct {
	message string
	// unavailableUntil is set when the provider refused for its own readiness rather than the task.
	unavailableUntil time.Time
}

func (failure providerFailure) Error() string { return "provider reported failure: " + failure.message }
