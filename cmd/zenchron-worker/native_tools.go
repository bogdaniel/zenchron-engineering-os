package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
)

const (
	// maxNativeToolOutput bounds what one tool call returns to the model; truncation is always marked.
	maxNativeToolOutput = 64 << 10
	nativeToolTimeout   = 2 * time.Minute
)

// nativeToolSpecs are the tools the native harness offers a profile (#256 K4): reading and searching for any profile
// that may search code, writing only for one that may write it. Each tool takes data arguments only; the command it runs
// is fixed here, never written by the model.
func nativeToolSpecs(capabilities []string) []agentkernel.ToolSpec {
	var specs []agentkernel.ToolSpec
	if slices.Contains(capabilities, "code.search") || slices.Contains(capabilities, "code.write") {
		specs = append(specs,
			agentkernel.ToolSpec{Name: "read_file", Description: "Read a file of the repository.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},` +
					`"required":["path"],"additionalProperties":false}`)},
			agentkernel.ToolSpec{Name: "search", Description: "Search the repository's files for an extended regular expression.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}},` +
					`"required":["pattern"],"additionalProperties":false}`)})
	}
	if slices.Contains(capabilities, "code.write") {
		specs = append(specs, agentkernel.ToolSpec{Name: "write_file",
			Description: "Create or replace a file of the repository with the given content.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},` +
				`"content":{"type":"string"}},"required":["path","content"],"additionalProperties":false}`)})
	}
	return specs
}

// confinedTools executes native tool calls as processes in the worker's host sandbox, with the filesystem limits an
// agent's sandbox has: no confidential roots, no other runs' files, writes only to the run's worktree and temporary
// directory. It is the same sandbox and process owner verification uses, so there is one confinement owner.
type confinedTools struct {
	workspace runWorkspace
	sandbox   []string
}

var errNativeToolsUnconfined = errors.New("native tools need the host sandbox, which this platform does not provide")

// newConfinedTools refuses to run tools without the host sandbox; a native run never executes them unconfined.
func newConfinedTools(workspace runWorkspace) (*confinedTools, error) {
	sandbox, err := isolatedVerificationPrefix(workspace)
	if err != nil {
		return nil, err
	}
	if sandbox == nil {
		return nil, errNativeToolsUnconfined
	}
	return &confinedTools{workspace: workspace, sandbox: sandbox}, nil
}

// Execute runs one validated call. A call it cannot validate is refused back to the model, never run.
func (tools *confinedTools) Execute(ctx context.Context, call agentkernel.ToolCall) agentkernel.ToolResult {
	refuse := func(reason string) agentkernel.ToolResult {
		// Refused before anything ran, so nothing changed (#1001).
		return agentkernel.ToolResult{Status: agentkernel.ToolRefused, Error: reason,
			Unchanged: &agentkernel.Unchanged{Digest: sha256.Sum256([]byte(reason))}}
	}
	var arguments struct {
		Path    string  `json:"path"`
		Pattern string  `json:"pattern"`
		Content *string `json:"content"`
	}
	decoder := json.NewDecoder(bytes.NewReader(call.Arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&arguments); err != nil {
		return refuse("the arguments are not valid for " + call.Name + ": " + err.Error())
	}
	var argv []string
	var stdin string
	switch call.Name {
	case "read_file":
		if problem := repositoryPathProblem(arguments.Path); problem != "" {
			return refuse(problem)
		}
		argv = []string{"/bin/cat", "--", arguments.Path}
	case "write_file":
		if problem := repositoryPathProblem(arguments.Path); problem != "" || arguments.Content == nil {
			return refuse(nonEmpty(problem, "write_file needs content"))
		}
		// #1001: the write always runs in the sandbox, so a refusal, failure or cancellation stays one. It changed
		// nothing only when the target already held the content and the write itself succeeded.
		digest := sha256.Sum256([]byte(*arguments.Content))
		before := tools.run(ctx, "read_file", []string{"/bin/cat", "--", arguments.Path}, "")
		written := tools.run(ctx, call.Name, []string{"/bin/sh", "-c", `mkdir -p -- "$(dirname -- "$1")" && cat > "$1"`,
			"write_file", arguments.Path}, *arguments.Content)
		// ponytail: the read and the write are two sandboxed processes, so a writer outside this run's tool calls that
		// changes the target between them can make one successful write count as unchanged, and a blocking target can
		// hold the call for two tool timeouts. Lock the target if that ever matters.
		if written.Status == agentkernel.ToolOK && before.Status == agentkernel.ToolOK && before.Unchanged.Digest == digest {
			written.Unchanged = &agentkernel.Unchanged{Digest: digest}
		}
		return written
	case "search":
		if strings.TrimSpace(arguments.Pattern) == "" {
			return refuse("search needs a pattern")
		}
		argv = []string{"/usr/bin/grep", "-rnIE", "--exclude-dir=.git", "-e", arguments.Pattern, "--", "."}
	default:
		return refuse("unknown tool " + call.Name)
	}
	return tools.run(ctx, call.Name, argv, stdin)
}

func (tools *confinedTools) run(ctx context.Context, name string, argv []string, stdin string) agentkernel.ToolResult {
	toolCtx, cancel := context.WithTimeout(ctx, nativeToolTimeout)
	defer cancel()
	output := &headBuffer{limit: maxNativeToolOutput, full: sha256.New()}
	command := tools.workspace.owner.command(toolCtx, append(slices.Clone(tools.sandbox), argv...))
	command.Dir, command.Env = tools.workspace.path, tools.workspace.environment
	if tools.workspace.tempDir != "" {
		command.Env = append(slices.Clone(command.Env), "TMPDIR="+tools.workspace.tempDir)
	}
	command.Stdin, command.Stdout, command.Stderr = strings.NewReader(stdin), output, output
	sweep, err := tools.workspace.owner.start(command)
	if err == nil {
		err = command.Wait()
		sweep()
	}
	result := agentkernel.ToolResult{Status: agentkernel.ToolOK, Output: output.String(), Truncated: output.truncated}
	var exit *exec.ExitError
	switch {
	case errors.Is(toolCtx.Err(), context.DeadlineExceeded):
		result.Status, result.Error = agentkernel.ToolError, fmt.Sprintf("%s timed out after %s", name, nativeToolTimeout)
	case name == "search" && errors.As(err, &exit) && exit.ExitCode() == 1:
		result.Output = "no matches"
	case err != nil:
		result.Status, result.Error = agentkernel.ToolError, name+" failed: "+nonEmpty(output.String(), err.Error())
	}
	// #1001: reads and searches change nothing, so the host observes them as unchanged, identified by their full
	// output, not the bounded text the model sees. A timed-out call's output is partial, so it is not observed.
	if name != "write_file" && !errors.Is(toolCtx.Err(), context.DeadlineExceeded) {
		if result.Error != "" {
			output.full.Write([]byte("\x00" + result.Error))
		}
		result.Unchanged = &agentkernel.Unchanged{Digest: [sha256.Size]byte(output.full.Sum(nil))}
	}
	return result
}

// repositoryPathProblem refuses a path that is not inside the worktree or that names Git metadata. The sandbox is the
// enforcement; this keeps a model's mistake from becoming a sandbox refusal it cannot understand.
func repositoryPathProblem(path string) string {
	if !filepath.IsLocal(path) {
		return "the path must be relative and inside the repository"
	}
	if slices.Contains(strings.Split(filepath.ToSlash(filepath.Clean(path)), "/"), ".git") {
		return "Git metadata is not available to tools"
	}
	return ""
}

// headBuffer keeps the first limit bytes written and records whether anything was cut; full digests everything. The
// buffer is a field, not embedded: an embedded bytes.Buffer's ReadFrom would let io.Copy bypass Write and both bounds.
type headBuffer struct {
	head      bytes.Buffer
	limit     int
	truncated bool
	full      hash.Hash
}

func (buffer *headBuffer) Write(data []byte) (int, error) {
	buffer.full.Write(data)
	if room := buffer.limit - buffer.head.Len(); room < len(data) {
		buffer.truncated = true
		buffer.head.Write(data[:max(room, 0)])
		return len(data), nil
	}
	return buffer.head.Write(data)
}

func (buffer *headBuffer) String() string { return buffer.head.String() }
