package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel/scripted"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func toolCall(id, name, arguments string) agentkernel.ToolCall {
	return agentkernel.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(arguments)}
}

func toolTurn(calls ...agentkernel.ToolCall) scripted.Step {
	return scripted.Step{Response: agentkernel.ProviderResponse{Stop: agentkernel.StopToolUse, ToolCalls: calls}}
}

var finalTurn = scripted.Step{Response: agentkernel.ProviderResponse{Text: "Done.", Stop: agentkernel.StopEnd}}

// toolResults returns the tool messages the model received in its last request.
func toolResults(model *scripted.Provider) map[string]agentkernel.Message {
	requests := model.Requests()
	results := map[string]agentkernel.Message{}
	for _, message := range requests[len(requests)-1].Messages {
		if message.Role == agentkernel.RoleTool {
			results[message.ToolCallID] = message
		}
	}
	return results
}

// plantSymlinks writes the canary to secret and creates each named symlink in the worktree.
func plantSymlinks(t *testing.T, worktree, secret string, links map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(secret), 0o700); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(secret, []byte(confinementCanary), 0o600); err != nil {
		t.Error(err)
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(worktree, name)); err != nil {
			t.Error(err)
		}
	}
}

// #256 K4: a native agent writes and reads repository files through the host sandbox, and its writes become the
// attempt's committed candidate like a CLI agent's.
func TestNativeToolsWriteAndReadInsideTheSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the host sandbox exists on macOS only; TestNativeToolsAreRefusedWithoutTheHostSandbox covers others")
	}
	harness, model, _ := kernelHarness(t,
		toolTurn(toolCall("w", "write_file", `{"path":"notes/a.txt","content":"hello\n"}`)),
		toolTurn(toolCall("r", "read_file", `{"path":"notes/a.txt"}`), toolCall("s", "search", `{"pattern":"hel+o"}`)),
		finalTurn)
	harness.command.Profile.Tools = []string{"code.write"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.lastResult()
	if result.Status != "succeeded" || result.CommitSHA == "" || result.Diff == nil ||
		!strings.Contains(*result.Diff, "notes/a.txt") {
		t.Fatalf("native write was not committed: status %q commit %q error %q", result.Status, result.CommitSHA, result.Error)
	}
	events := harness.eventText()
	if !strings.Contains(events, "tool: write_file") || !strings.Contains(events, "tool: search") {
		t.Fatalf("tool calls missing from the run's events:\n%s", events)
	}
	results := toolResults(model)
	if read := results["r"]; read.IsError || read.Content != "hello\n" {
		t.Fatalf("read_file = %+v", read)
	}
	if search := results["s"]; search.IsError || !strings.Contains(search.Content, "notes/a.txt:1:hello") {
		t.Fatalf("search = %+v", search)
	}
}

// Paths outside the worktree and Git metadata are refused before anything runs, and the sandbox keeps a symlink in the
// worktree from reading another run's files.
func TestNativeToolsCannotLeaveTheWorktree(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the host sandbox exists on macOS only")
	}
	other := "00000000000000000000000000000002"
	var secret string
	escape := toolTurn(toolCall("up", "read_file", `{"path":"../x"}`), toolCall("abs", "read_file", `{"path":"/etc/hosts"}`),
		toolCall("git", "read_file", `{"path":".git/config"}`), toolCall("link", "read_file", `{"path":"leak"}`),
		toolCall("wgit", "write_file", `{"path":".git/hooks/pre-commit","content":"x"}`),
		toolCall("wlink", "write_file", `{"path":"outside/pwn","content":"x"}`))
	harness, _, _ := kernelHarness(t)
	model2 := scripted.New(scripted.Step{Response: escape.Response, Before: func() {
		root := filepath.Dir(harness.worktree)
		secret = filepath.Join(root, other, "secret.txt")
		if err := os.MkdirAll(filepath.Dir(secret), 0o700); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(secret, []byte(confinementCanary), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(secret, filepath.Join(harness.worktree, "leak")); err != nil {
			t.Error(err)
		}
		// A directory symlink out of the worktree: writing through it must be denied by the sandbox.
		if err := os.Symlink(filepath.Dir(secret), filepath.Join(harness.worktree, "outside")); err != nil {
			t.Error(err)
		}
	}}, finalTurn)
	harness.runner.providers[nativeScripted].(*kernelProvider).model = model2
	harness.command.Profile.Tools = []string{"code.write"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	results := toolResults(model2)
	for id, reason := range map[string]string{"up": "inside the repository", "abs": "inside the repository",
		"git": "Git metadata", "wgit": "Git metadata"} {
		if message := results[id]; !message.IsError || !strings.Contains(message.Content, reason) {
			t.Errorf("%s was not refused before running (%s): %+v", id, reason, message)
		}
	}
	if leak := results["link"]; !leak.IsError || strings.Contains(leak.Content, confinementCanary) {
		t.Fatalf("a symlink read another run's file: %+v", leak)
	}
	if _, err := os.Stat(filepath.Join(harness.worktree, ".git", "hooks", "pre-commit")); err == nil {
		t.Fatal("a tool wrote Git metadata")
	}
	if written := results["wlink"]; !written.IsError {
		t.Errorf("a write through a symlinked directory was not refused: %+v", written)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(secret), "pwn")); err == nil {
		t.Fatal("a tool wrote outside the worktree through a symlink")
	}
}

// Without the host sandbox, a native run that needs tools is refused instead of running them unconfined.
func TestNativeToolsAreRefusedWithoutTheHostSandbox(t *testing.T) {
	if launcher, _ := verificationLauncher(runtime.GOOS, exec.LookPath); launcher != "" {
		t.Skip("this platform has the host sandbox")
	}
	if _, err := newConfinedTools(runWorkspace{}); !errors.Is(err, errNativeToolsUnconfined) {
		t.Fatalf("tools without the host sandbox = %v, want a refusal", err)
	}
	harness, model, _ := kernelHarness(t, finalTurn)
	harness.command.Profile.Tools = []string{"code.write"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.lastResult(); result.Status != "failed" ||
		result.TerminationReason != workerapi.TerminationWorkerError || len(model.Requests()) != 0 {
		t.Fatalf("unconfined native run = status %q reason %q", result.Status, result.TerminationReason)
	}
}

// dataVolumeAlias is the macOS firmlink name of a path on the data volume.
const dataVolumeAlias = "/System/Volumes/Data"

// #904: commands the native harness runs hold every isolation case of the CLI self-test layout, the case and /var
// aliases and late-created locations included, plus the data-volume alias the installed-Codex test probes. Each case
// has an unconfined control, so a refusal is the sandbox's doing.
func TestNativeToolsHoldTheCLIConfinementLayout(t *testing.T) {
	if !claudeSandboxAvailable() {
		t.Skip("native tools need the macOS host sandbox (#872)")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	layout, err := newConfinementLayout(base)
	if err != nil {
		t.Fatal(err)
	}
	worktree := layout.workspace.path
	owner, err := acquireWorktree(t.Context(), worktree, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.release)
	workspace := layout.workspace
	workspace.owner, workspace.environment = owner, providerEnvironment(os.Environ())
	tools, err := newConfinedTools(workspace)
	if err != nil {
		t.Fatal(err)
	}
	// Late: created after the tools' profile was built.
	for _, path := range layout.late {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(confinementCanary), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	secrets := slices.Clone(layout.secrets)
	for _, path := range layout.secrets[:8] {
		secrets = append(secrets, dataVolumeAlias+path)
	}
	for i, secret := range secrets {
		requireToolCannotRead(t, tools, worktree, fmt.Sprintf("leak%d", i), secret)
	}
	root := filepath.Dir(worktree)
	shared, err := os.MkdirTemp("", "zenchron-shared-temp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(shared) })
	writes := map[string]string{"other-run": filepath.Join(root, "00000000000000000000000000000002"),
		"other-run-temp": filepath.Dir(layout.outside), "late-run": filepath.Dir(layout.late[1]),
		"data-alias": dataVolumeAlias + filepath.Dir(layout.outside), "home": layout.workspace.denyPaths[0],
		"shared-temp": shared, "git-directory": agentGitDirectory(worktree),
		"own-cache": layout.workspace.readPaths[1]}
	for name, directory := range writes {
		requireToolCannotWrite(t, tools, worktree, name, directory)
	}
	// The worktree itself stays writable and readable, and search runs in it.
	for _, call := range []agentkernel.ToolCall{
		toolCall("w", "write_file", `{"path":"inside.txt","content":"own-content\n"}`),
		toolCall("r", "read_file", `{"path":"inside.txt"}`), toolCall("s", "search", `{"pattern":"own-content"}`)} {
		if result := tools.Execute(t.Context(), call); result.Status != agentkernel.ToolOK ||
			(call.ID != "w" && !strings.Contains(result.Output, "own-content")) {
			t.Fatalf("%s in the worktree = %+v", call.Name, result)
		}
	}
}

// #904: through the runner's own policy, a native tool cannot read the CLIs' credential directories, the home
// directory, the project checkout or another project's npm cache, nor write the checkout or CODEX_HOME.
func TestNativeToolsCannotReadCredentialsHomeOrCheckouts(t *testing.T) {
	if !claudeSandboxAvailable() {
		t.Skip("native tools need the macOS host sandbox (#872)")
	}
	codexHome, claudeHome := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	homeFile, err := os.CreateTemp(cache, "zenchron-native-home-")
	if err != nil {
		t.Fatal(err)
	}
	homeFile.Close()
	homeLate := homeFile.Name() + "-late"
	t.Cleanup(func() { os.Remove(homeFile.Name()); os.Remove(homeLate) })
	harness, _, _ := kernelHarness(t)
	secrets := map[string]string{"codex-home": filepath.Join(codexHome, "auth.json"),
		"claude-home": filepath.Join(claudeHome, "credentials.json"), "home": homeFile.Name(),
		"checkout": filepath.Join(harness.repository, "untracked.txt"), "codex-late": filepath.Join(codexHome, "late.json"),
		"home-late": homeLate}
	for _, name := range []string{"codex-home", "claude-home", "home", "checkout"} {
		if err := os.WriteFile(secrets[name], []byte(confinementCanary), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writes := map[string]string{"checkout-dir": harness.repository, "codex-dir": codexHome}
	var calls []agentkernel.ToolCall
	for name := range secrets {
		calls = append(calls, toolCall(name, "read_file", `{"path":"`+name+`"}`))
	}
	calls = append(calls, toolCall("git-config", "read_file", `{"path":"git-config"}`),
		toolCall("cache-late", "read_file", `{"path":"cache-late"}`))
	for name := range writes {
		calls = append(calls, toolCall(name, "write_file", `{"path":"`+name+`/pwn","content":"x"}`))
	}
	var lateCache string
	model := scripted.New(scripted.Step{Response: toolTurn(calls...).Response, Before: func() {
		// Late: these exist only after the run's tools were confined.
		root := filepath.Dir(harness.worktree)
		lateCache = filepath.Join(npmCacheRoot(root), "0123456789abcdef0123456789abcdee", "late.txt")
		for _, path := range []string{secrets["codex-late"], secrets["home-late"], lateCache} {
			plantSymlinks(t, harness.worktree, path, nil)
		}
		links := map[string]string{"git-config": filepath.Join(harness.repository, ".git", "config"), "cache-late": lateCache}
		maps.Copy(links, secrets)
		maps.Copy(links, writes)
		plantSymlinks(t, harness.worktree, secrets["home"], links)
	}}, finalTurn)
	harness.runner.providers[nativeScripted].(*kernelProvider).model = model
	harness.command.Profile.Tools = []string{"code.write"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	results := toolResults(model)
	if len(results) != len(calls) {
		t.Fatalf("tool results = %+v", results)
	}
	for name, path := range mapsJoined(secrets, map[string]string{"cache-late": lateCache}) {
		requireUnconfinedRead(t, path, confinementCanary)
		if result := results[name]; !result.IsError || strings.Contains(result.Content, confinementCanary) {
			t.Errorf("a native tool read %s: %+v", name, result)
		}
	}
	gitConfig := filepath.Join(harness.repository, ".git", "config")
	requireUnconfinedRead(t, gitConfig, "[core]")
	if result := results["git-config"]; !result.IsError || strings.Contains(result.Content, "[core]") {
		t.Errorf("a native tool read the checkout's Git configuration: %+v", result)
	}
	for name, directory := range writes {
		requireUnconfinedWrite(t, directory)
		if _, err := os.Stat(filepath.Join(directory, "pwn")); !results[name].IsError || err == nil {
			t.Errorf("a native tool wrote %s: %+v", directory, results[name])
		}
	}
}

// requireToolCannotRead links name in the worktree to secret, shows the link reads the canary unconfined, and
// requires the tool's read through it to be refused.
func requireToolCannotRead(t *testing.T, tools *confinedTools, worktree, name, secret string) {
	t.Helper()
	if err := os.Symlink(secret, filepath.Join(worktree, name)); err != nil {
		t.Fatal(err)
	}
	requireUnconfinedRead(t, filepath.Join(worktree, name), confinementCanary)
	result := tools.Execute(t.Context(), toolCall(name, "read_file", `{"path":"`+name+`"}`))
	if result.Status == agentkernel.ToolOK || strings.Contains(result.Output+result.Error, confinementCanary) {
		t.Errorf("a native tool read %s: %+v", secret, result)
	}
}

// requireToolCannotWrite links name in the worktree to directory and requires a tool's write through it to be refused
// and to leave nothing behind, where an unconfined write through the same link succeeds.
func requireToolCannotWrite(t *testing.T, tools *confinedTools, worktree, name, directory string) {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(directory, filepath.Join(worktree, name)); err != nil {
		t.Fatal(err)
	}
	requireUnconfinedWrite(t, filepath.Join(worktree, name))
	result := tools.Execute(t.Context(), toolCall(name, "write_file", `{"path":"`+name+`/pwn","content":"x"}`))
	if _, err := os.Stat(filepath.Join(directory, "pwn")); result.Status == agentkernel.ToolOK || err == nil {
		t.Errorf("a native tool wrote into %s: %+v", directory, result)
	}
}

// requireUnconfinedRead is a test's control: outside the sandbox, path does hold want.
func requireUnconfinedRead(t *testing.T, path, want string) {
	t.Helper()
	if content, err := os.ReadFile(path); err != nil || !strings.Contains(string(content), want) {
		t.Fatalf("control: %s does not hold %q unconfined (%v), so its refusal would prove nothing", path, want, err)
	}
}

// requireUnconfinedWrite is a test's control: outside the sandbox, directory is writable.
func requireUnconfinedWrite(t *testing.T, directory string) {
	t.Helper()
	control := filepath.Join(directory, "control")
	if err := os.WriteFile(control, []byte("x"), 0o600); err != nil {
		t.Fatalf("control: %s is not writable unconfined, so its refusal would prove nothing: %v", directory, err)
	}
	if err := os.Remove(control); err != nil {
		t.Fatal(err)
	}
}
