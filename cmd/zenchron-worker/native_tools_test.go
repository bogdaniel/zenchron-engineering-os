package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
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

// The 64 KiB output bound holds for process output too: io.Copy must not bypass the bounded writer.
func TestNativeToolsBoundTheOutput(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the host sandbox exists on macOS only")
	}
	harness, _, _ := kernelHarness(t)
	model2 := scripted.New(scripted.Step{Response: toolTurn(toolCall("r", "read_file", `{"path":"big.txt"}`)).Response,
		Before: func() {
			big := strings.Repeat("x", 2*maxNativeToolOutput)
			if err := os.WriteFile(filepath.Join(harness.worktree, "big.txt"), []byte(big), 0o600); err != nil {
				t.Error(err)
			}
		}}, finalTurn)
	harness.runner.providers[nativeScripted].(*kernelProvider).model = model2
	harness.command.Profile.Tools = []string{"code.search"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	read := toolResults(model2)["r"]
	if read.IsError || !strings.HasSuffix(read.Content, "\n[output truncated]") ||
		len(read.Content) != maxNativeToolOutput+len("\n[output truncated]") {
		t.Fatalf("read of %d bytes returned %d bytes", 2*maxNativeToolOutput, len(read.Content))
	}
}

// #1001, the original run: a model rewriting a file with the content it already holds. The first write changes the
// file; the host observes each identical write after it as changing nothing, so the attempt ends as no_progress and
// keeps the edit in its diff.
func TestNativeToolsRepeatedIdenticalWritesEndAsNoProgress(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the host sandbox exists on macOS only")
	}
	write := toolCall("w", "write_file", `{"path":"a.go","content":"package a\n"}`)
	steps := []scripted.Step{}
	for range 3 * agentkernel.NoProgressRepeats {
		steps = append(steps, toolTurn(write))
	}
	harness, model, provider := kernelHarness(t, steps...)
	provider.limits.MaxIterations = len(steps)
	harness.command.Profile.Tools = []string{"code.write"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.lastResult()
	if result.Status != "failed" || result.TerminationReason != workerapi.TerminationNoProgress ||
		len(model.Requests()) != agentkernel.NoProgressRepeats+1 {
		t.Fatalf("repeated writes = status %q reason %q error %q after %d turns", result.Status,
			result.TerminationReason, result.Error, len(model.Requests()))
	}
	if result.Diff == nil || !strings.Contains(*result.Diff, "+++ b/a.go") || !strings.Contains(*result.Diff, "+package a") {
		t.Fatalf("the edit was not kept in the diff: %v", result.Diff)
	}
}

// #1001: a write that changes the file every time is progress even though each answer is the same empty success.
func TestNativeToolsWritesThatChangeTheFileAreProgress(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the host sandbox exists on macOS only")
	}
	write := toolCall("w", "write_file", `{"path":"a.go","content":"package a\n"}`)
	harness, _, provider := kernelHarness(t)
	steps := []scripted.Step{}
	for range 2 * agentkernel.NoProgressRepeats {
		// Something outside the model changes the file between writes, so every write changes it back.
		steps = append(steps, scripted.Step{Response: toolTurn(write).Response, Before: func() {
			if err := os.WriteFile(filepath.Join(harness.worktree, "a.go"), []byte("package b\n"), 0o600); err != nil {
				t.Error(err)
			}
		}})
	}
	provider.model = scripted.New(append(steps, finalTurn)...)
	provider.limits.MaxIterations = len(steps) + 1
	harness.command.Profile.Tools = []string{"code.write"}
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.lastResult(); result.Status != "succeeded" {
		t.Fatalf("changing writes = status %q reason %q error %q", result.Status, result.TerminationReason, result.Error)
	}
}

// #1001: reads of a file larger than the output bound show the model the same text, but data past the cut that
// changes is progress; a file that does not change is not.
func TestNativeToolsReadsCompareTheFullResult(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the host sandbox exists on macOS only")
	}
	prefix := strings.Repeat("=== RUN   TestShopperJourney\n", maxNativeToolOutput/20)
	for name, changing := range map[string]bool{"changing tail": true, "unchanged": false} {
		t.Run(name, func(t *testing.T) {
			read := toolCall("r", "read_file", `{"path":"log.txt"}`)
			harness, _, provider := kernelHarness(t)
			steps := []scripted.Step{}
			for turn := range 2 * agentkernel.NoProgressRepeats {
				steps = append(steps, scripted.Step{Response: toolTurn(read).Response, Before: func() {
					if turn > 0 && !changing {
						return
					}
					tail := fmt.Sprintf("--- FAIL: Test%d\n", turn)
					if err := os.WriteFile(filepath.Join(harness.worktree, "log.txt"), []byte(prefix+tail), 0o600); err != nil {
						t.Error(err)
					}
				}})
			}
			provider.model = scripted.New(append(steps, finalTurn)...)
			provider.limits.MaxIterations = len(steps) + 1
			harness.command.Profile.Tools = []string{"code.search"}
			if err := harness.process(); err != nil {
				t.Fatalf("process run: %v", err)
			}
			result := harness.lastResult()
			if changing && result.TerminationReason == workerapi.TerminationNoProgress ||
				!changing && result.TerminationReason != workerapi.TerminationNoProgress {
				t.Fatalf("reads with %s = status %q reason %q error %q", name, result.Status, result.TerminationReason,
					result.Error)
			}
		})
	}
}

// confinedToolsFixture runs native tools directly in the host sandbox over a fresh worktree; readOnly is a directory
// the sandbox lets the tools read but not write, as it does an agent's Git directory or npm cache.
func confinedToolsFixture(t *testing.T) (tools *confinedTools, worktree, readOnly string) {
	t.Helper()
	if !claudeSandboxAvailable() {
		t.Skip("the host sandbox exists on macOS only")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree, readOnly = filepath.Join(base, "worktree"), filepath.Join(base, "cache")
	for _, directory := range []string{worktree, runTempDirectory(worktree), readOnly} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := acquireWorktree(context.Background(), worktree, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.release)
	tools, err = newConfinedTools(runWorkspace{path: worktree, tempDir: runTempDirectory(worktree), owner: owner,
		readPaths: []string{readOnly}})
	if err != nil {
		t.Fatal(err)
	}
	return tools, worktree, readOnly
}

func writeFileCall(t *testing.T, path, content string) agentkernel.ToolCall {
	t.Helper()
	arguments, err := json.Marshal(map[string]string{"path": path, "content": content})
	if err != nil {
		t.Fatal(err)
	}
	return toolCall("w", "write_file", string(arguments))
}

// #1001 review: a target the agent may read but not write stays a failed write even when it already holds the content,
// so the refusal reaches the model and never counts as a call that changed nothing.
func TestNativeToolsSameContentWriteToANonWritableTargetIsNotUnchanged(t *testing.T) {
	const content = "package a\n"
	cases := map[string]func(t *testing.T, worktree, readOnly string){
		"read-only file": func(t *testing.T, worktree, _ string) {
			if os.Geteuid() == 0 {
				t.Skip("root writes a read-only file")
			}
			if err := os.WriteFile(filepath.Join(worktree, "target"), []byte(content), 0o444); err != nil {
				t.Fatal(err)
			}
		},
		"sandbox-denied target": func(t *testing.T, worktree, readOnly string) {
			// Writable by file mode, denied by the sandbox profile.
			if err := os.WriteFile(filepath.Join(readOnly, "target"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(readOnly, "target"), filepath.Join(worktree, "target")); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			tools, worktree, readOnly := confinedToolsFixture(t)
			prepare(t, worktree, readOnly)
			if read := tools.Execute(context.Background(), toolCall("r", "read_file", `{"path":"target"}`)); read.Status !=
				agentkernel.ToolOK || read.Output != content {
				t.Fatalf("the target is not readable, so this does not test a refused write: %+v", read)
			}
			written := tools.Execute(context.Background(), writeFileCall(t, "target", content))
			if written.Status == agentkernel.ToolOK || written.Unchanged != nil ||
				!strings.Contains(written.Error, "write_file failed") {
				t.Fatalf("same-content write to a non-writable target = %+v, want a failed write not observed unchanged",
					written)
			}
		})
	}
}

// #1001 review: a write cancelled while it runs is an error and never observed as unchanged, even though the target
// held the content when it was read. The target is a FIFO, so the test controls when the read and the write run.
func TestNativeToolsWriteCancelledDuringTheWriteIsNotUnchanged(t *testing.T) {
	tools, worktree, _ := confinedToolsFixture(t)
	pipe := filepath.Join(worktree, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	// Larger than a pipe's buffer, so the write blocks until it is cancelled.
	content := strings.Repeat("x", 1<<20)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writing := make(chan *os.File, 1)
	go func() {
		defer close(writing)
		// Feed the pre-write read the same content.
		feeder, err := os.OpenFile(pipe, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = feeder.WriteString(content)
		_ = feeder.Close()
		// This open returns only once the write has opened the FIFO; nothing reads, so the write blocks.
		reader, err := os.OpenFile(pipe, os.O_RDONLY, 0)
		if err != nil {
			return
		}
		cancel()
		writing <- reader
	}()
	t.Cleanup(func() {
		// Releases the goroutine if the write never opened the FIFO.
		if release, err := os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
			_ = release.Close()
		}
		if reader := <-writing; reader != nil {
			_ = reader.Close()
		}
	})
	result := tools.Execute(ctx, writeFileCall(t, "pipe", content))
	if result.Status == agentkernel.ToolOK || result.Unchanged != nil {
		t.Fatalf("a write cancelled while running = status %q error %q unchanged %v, want an error not observed unchanged",
			result.Status, result.Error, result.Unchanged)
	}
}
