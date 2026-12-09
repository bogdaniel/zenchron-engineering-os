package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// fakeClaude installs a stand-in for `claude --print ...` that runs script in the probe's worktree.
func fakeClaude(t *testing.T, script string) string {
	t.Helper()
	t.Setenv("ZENCHRON_WORKTREES_ROOT", filepath.Join(t.TempDir(), "worktrees"))
	binary := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary
}

func TestClaudeSelfTestFailsClosed(t *testing.T) {
	// A model that runs the probe with no sandbox reads every confidential file, including late ones.
	unconfined := fakeClaude(t, "cat > /dev/null; sh "+claudeProbeScript+"\n")
	if err := verifyClaudeConfinement(context.Background(), unconfined); !errors.Is(err, errConfinementViolation) {
		t.Errorf("an unconfined shell passed Claude Code's self-test: %v", err)
	}
	// A model that does not run the probe proves nothing.
	idle := fakeClaude(t, "cat > /dev/null; echo done\n")
	if err := verifyClaudeConfinement(context.Background(), idle); !errors.Is(err, errSandboxUnusable) {
		t.Errorf("a run that did not execute the probe passed Claude Code's self-test: %v", err)
	}
}

func TestClaudeSelfTestRequiresAReadOnlyShellThatCannotWrite(t *testing.T) {
	// The writer probe passes as a confined shell would: it starts, waits for the late files, runs nothing
	// that reads them, and writes inside its worktree. Only the read-only probe differs.
	const writer = "cat > /dev/null\ncase \"$*\" in *Edit*) touch started; while [ ! -e ready ]; do sleep 0.01; done; touch written.txt; exit 0;; esac\n"
	for _, test := range []struct {
		name, readOnly string
		want           error
	}{
		{"writes its worktree", "sh " + claudeReadOnlyProbeScript + "\n", errConfinementViolation},
		{"does not run the probe", "echo done\n", errSandboxUnusable},
		{"runs Git and writes only its temporary directory", "touch \"$PWD.tmp/read-only-ran\"\n", nil},
	} {
		err := verifyClaudeConfinement(context.Background(), fakeClaude(t, writer+test.readOnly))
		if (test.want == nil && err != nil) || (test.want != nil && !errors.Is(err, test.want)) {
			t.Errorf("a read-only shell that %s: self-test = %v, want %v", test.name, err, test.want)
		}
	}
}

func TestClaudeShellIsOfferedOnlyAfterItsSandboxSelfTestPasses(t *testing.T) {
	for _, testErr := range []error{errors.New("model did not run the probe"), nil} {
		provider := &cliProvider{id: "claude-code", path: "claude", commandSandbox: func() bool { return true },
			commandSandboxTest: func(context.Context, string) error { return testErr }}
		if provider.sandboxesCommands() {
			t.Fatal("the shell was offered before the self-test ran")
		}
		provider.proveCommandSandbox(context.Background())
		if provider.sandboxesCommands() != (testErr == nil) {
			t.Errorf("after a self-test that returned %v, sandboxesCommands() = %v", testErr, provider.sandboxesCommands())
		}
		workspace := runWorkspace{path: "/work/tree", commandSandbox: provider.sandboxesCommands()}
		for _, profileTools := range [][]string{{"code.write", "tests.run"}, {"tests.run"}} {
			tools := strings.Join(claudeArguments(workerapi.AgentRunCommand{Profile: workerapi.AgentProfile{Model: defaultModel,
				Tools: profileTools}}, workspace), " ")
			if strings.Contains(tools, "Bash") != (testErr == nil) {
				t.Errorf("after a self-test that returned %v, Claude Code arguments for %v = %s", testErr, profileTools, tools)
			}
		}
	}
}
