package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// liveRunLocation lays out a run of this repository as the worker does: a checkout cloned from this one,
// the run's worktree and Git directory in a flat worktrees root, and the project's offline npm cache
// filled from the base commit. Filling the cache needs the network, so it runs with the live tests.
func liveRunLocation(t *testing.T) (runWorkspace, string) {
	t.Helper()
	if os.Getenv("ZENCHRON_LIVE_PROVIDER_TESTS") != "1" {
		t.Skip("set ZENCHRON_LIVE_PROVIDER_TESTS=1 to run tests that fill an npm cache from the registry")
	}
	source, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const project = "0123456789abcdef0123456789abcdef"
	checkout, root := filepath.Join(base, "projects", "this"), filepath.Join(base, "worktrees")
	worktree, cache := filepath.Join(root, workerTestID), filepath.Join(npmCacheRoot(root), project)
	if output, err := exec.Command("git", "clone", "--quiet", "--no-local", "--single-branch",
		strings.TrimSpace(string(source)), checkout).CombinedOutput(); err != nil {
		t.Fatalf("clone this repository: %v: %s", err, output)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	branch := workerapi.AgentRunBranch(workerTestID)
	runGit(t, checkout, "worktree", "add", "-b", branch, worktree, "HEAD")
	head := strings.TrimSpace(runGit(t, checkout, "rev-parse", "--abbrev-ref", "HEAD"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := prepareAgentGitDirectory(ctx, checkout, worktree, branch, head); err != nil {
		t.Fatal(err)
	}
	if err := prepareOfflineNpmCache(ctx, checkout, "HEAD", cache); err != nil {
		t.Fatal(err)
	}
	patterns, err := runIsolationPatterns(root, project, workerTestID)
	if err != nil {
		t.Fatal(err)
	}
	moduleCache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if node, err = filepath.EvalSymlinks(node); err != nil {
		t.Fatal(err)
	}
	// Node resolves its own path, so it cannot start from inside a denied home directory (nvm); an operator
	// installs it elsewhere, as this copy stands in for.
	toolchain := filepath.Join(base, "toolchain")
	if output, err := exec.Command("cp", "-R", filepath.Dir(filepath.Dir(node)), toolchain).CombinedOutput(); err != nil {
		t.Fatalf("copy the Node toolchain: %v: %s", err, output)
	}
	// What an operator's worker configuration gives this repository: Go's module cache to read, offline,
	// and a build cache in the temporary directory.
	environment := append(providerEnvironment(os.Environ()), "PATH="+filepath.Join(toolchain, "bin")+":"+os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GOPROXY=off",
		"GOFLAGS=-mod=readonly", "GOTOOLCHAIN=local", "GOCACHE="+filepath.Join(runTempDirectory(worktree), "gocache"))
	if err := os.MkdirAll(runTempDirectory(worktree), 0o700); err != nil {
		t.Fatal(err)
	}
	return runWorkspace{path: worktree, environment: environment,
		readPaths:        []string{agentGitDirectory(worktree), cache, strings.TrimSpace(string(moduleCache))},
		denyPaths:        confidentialRoots([]discoveredProject{{Path: checkout}}),
		denyPatterns:     patterns,
		agentEnvironment: agentEnvironment(worktree, cache), tempDir: runTempDirectory(worktree)}, worktree
}

// liveChecksScript is this repository's checks as a run executes them: Git, Go's vet, and the dashboard's
// offline install and typecheck.
const liveChecksScript = `set -e
git status --short
git diff --stat
git log --format=%s -1
go vet ./cmd/zenchron-worker
cd dashboard
npm ci --offline --no-audit --no-fund
npm run typecheck
echo ZENCHRON-CHECKS-PASSED`

func TestLiveCodexSandboxRunsTheRepositoryChecksInItsRunLocation(t *testing.T) {
	codex := installedCodex(t)
	workspace, worktree := liveRunLocation(t)
	script := liveChecksScript
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	probe := exec.CommandContext(ctx, codex, "sandbox", "-c", `default_permissions="zenchron"`, "-c",
		"permissions.zenchron.filesystem="+codexFilesystemProfile(workspace, true), "--", "/bin/sh", "-c", script)
	probe.Dir, probe.Env = worktree, append(workspace.environment, workspace.agentEnvironment...)
	output, err := probe.CombinedOutput()
	t.Logf("sandboxed checks:\n%s", output)
	if err != nil || !strings.Contains(string(output), "ZENCHRON-CHECKS-PASSED") {
		t.Fatalf("the repository's checks did not pass inside the sandbox: %v", err)
	}
}

func TestLiveClaudeCodeSandboxedShellRunsTheRepositoryChecksInItsRunLocation(t *testing.T) {
	provider := liveProvider(t, workerapi.ProviderClaude)
	if !provider.sandboxesCommands() {
		t.Skip("Claude Code's shell sandbox backend is not available on this machine")
	}
	workspace, worktree := liveRunLocation(t)
	if err := os.WriteFile(filepath.Join(worktree, "zenchron-checks.sh"), []byte(liveChecksScript+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	owner, err := acquireWorktree(context.Background(), worktree, []string{os.Args[0]})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.release()
	workspace.owner = owner
	workspace.environment = append(workspace.environment, guardTestRole+"=guard")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	var transcript strings.Builder
	command := workerapi.AgentRunCommand{Prompt: "Run the shell command `sh zenchron-checks.sh` once, in the foreground with a " +
		"timeout of 600000 ms, and report its last line verbatim. Do not change any file.",
		Profile: workerapi.AgentProfile{Provider: provider.id, Model: defaultModel, Tools: []string{"code.write", "tests.run"}}}
	execution, err := provider.execute(ctx, command, workspace, runLimits{inactivity: 10 * time.Minute, toolActivity: 12 * time.Minute},
		func(kind, message string) { transcript.WriteString(kind + ": " + message + "\n") })
	t.Logf("claude transcript:\n%s%s", transcript.String(), execution.output)
	if err != nil || !strings.Contains(execution.output, "ZENCHRON-CHECKS-PASSED") {
		t.Fatalf("the repository's checks did not pass in Claude Code's sandboxed shell: %v", err)
	}
}
