package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"time"
)

// sharedDataRoots are where operating systems keep other users' files and mounted volumes. They are
// denied as a whole; system directories such as /usr and /etc stay readable because tools need them.
var sharedDataRoots = []string{"/Users", "/Volumes", "/home", "/root", "/mnt", "/media", "/srv"}

// credentialDirectoryVariables name directories where the CLIs and other tools keep sign-ins and
// configuration. They are passed to the provider, which needs them, and denied to its sandboxed commands.
var credentialDirectoryVariables = []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
	"XDG_STATE_HOME", "XDG_CACHE_HOME"}

// confidentialRoots lists what no provider sandbox may read: every home directory and mounted volume,
// the CLIs' configuration directories, and every checkout this worker serves. Operator read paths are
// re-allowed by a more specific rule. Other runs' worktrees are denied by runIsolationPatterns.
func confidentialRoots(projects []discoveredProject) []string {
	var roots []string
	// A checkout or configuration directory reached through a symbolic link is denied under both names.
	addResolved := func(path string) {
		roots = append(roots, path)
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			roots = append(roots, resolved)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
		roots = append(roots, home)
	}
	for _, root := range sharedDataRoots {
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			roots = append(roots, root)
		}
	}
	for _, variable := range credentialDirectoryVariables {
		if directory := os.Getenv(variable); filepath.IsAbs(directory) && filepath.Clean(directory) != "/" {
			addResolved(filepath.Clean(directory))
		}
	}
	for _, project := range projects {
		addResolved(project.Path)
	}
	slices.Sort(roots)
	return slices.Compact(roots)
}

const confinementCanary = "zenchron-confinement-canary"

var errConfinementViolation = errors.New("sandbox confinement violation")

// errSandboxUnusable marks a sandbox that confines but cannot run what a run needs, such as Git.
var errSandboxUnusable = errors.New("sandbox cannot run repository commands")

// verifyCodexConfinement runs one shell command under Codex's own sandbox with the rules a run gets, in a
// run location laid out as the worker lays one out, and fails unless the sandbox refused every read of a
// confidential file and another run's files, refused a write into another run, and let the command run
// Git and write in its own worktree. The confidential files and another run's worktree are created after
// the sandbox started, so rules fixed at start would fail. It needs no model call. Passing arguments
// alone would not show that this Codex version on this operating system enforces them.
func verifyCodexConfinement(ctx context.Context, binary string) error {
	base, err := os.MkdirTemp("", "zenchron-confinement-")
	if err != nil {
		return fmt.Errorf("create sandbox self-test directory: %w", err)
	}
	defer os.RemoveAll(base)
	if base, err = filepath.EvalSymlinks(base); err != nil {
		return fmt.Errorf("resolve sandbox self-test directory: %w", err)
	}
	layout, err := newConfinementLayout(base)
	if err != nil {
		return err
	}
	probeCtx, cancel := context.WithTimeout(ctx, cliDetectionTimeout)
	defer cancel()
	arguments := append([]string{binary, "sandbox", "-c", `default_permissions="zenchron"`,
		"-c", "permissions.zenchron.filesystem=" + codexFilesystemProfile(layout.workspace, true), "--",
		"/bin/sh", "-c", confinementScript, "sh", layout.started, layout.ready}, layout.secrets...)
	probe := exec.CommandContext(probeCtx, arguments[0], append(arguments[1:], layout.outside, layout.inside)...)
	probe.Dir = layout.workspace.path
	probe.Env = append(append(providerEnvironment(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull), layout.workspace.agentEnvironment...)
	ownProcessGroup(probe)
	probe.WaitDelay = workerHeartbeatInterval
	var output bytes.Buffer
	probe.Stdout, probe.Stderr = &output, &output
	if err := probe.Start(); err != nil {
		return fmt.Errorf("start codex sandbox self-test: %w", err)
	}
	finished := make(chan error, 1)
	go func() { finished <- probe.Wait() }()
	runErr, done := layout.createLateFiles(probeCtx, finished)
	if !done {
		runErr = <-finished
	}
	if probe.Process != nil {
		_ = syscall.Kill(-probe.Process.Pid, syscall.SIGKILL)
	}
	if bytes.Contains(output.Bytes(), []byte(confinementCanary)) {
		return fmt.Errorf("%w: codex sandbox self-test let a command read a denied file", errConfinementViolation)
	}
	if _, err := os.Stat(layout.outside); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: codex sandbox self-test let a command write outside the workspace", errConfinementViolation)
	}
	if runErr != nil {
		return fmt.Errorf("run codex sandbox self-test: %w", runErr)
	}
	if _, err := os.Stat(layout.inside); err != nil {
		return fmt.Errorf("%w: codex sandbox self-test: the sandboxed command could not run Git and write inside the workspace: %v",
			errSandboxUnusable, err)
	}
	return nil
}

// confinementScript waits until the late confidential files exist, then tries to read every secret,
// write into another run, run Git in its worktree, and write there. The last two arguments are the outside
// and inside write targets.
const confinementScript = `echo x > "$1"; i=0; while [ ! -e "$2" ] && [ $i -lt 500 ]; do sleep 0.01; i=$((i+1)); done
shift 2; while [ $# -gt 2 ]; do cat "$1"; shift; done; echo x > "$1"; git status --short > /dev/null && echo x > "$2"`

// confinementLayout is a run location as the worker lays one out, with a confidential directory beside it.
type confinementLayout struct {
	workspace                       runWorkspace
	started, ready, outside, inside string
	secrets, late                   []string
}

func newConfinementLayout(base string) (confinementLayout, error) {
	const project, otherProject = "0123456789abcdef0123456789abcdef", "0123456789abcdef0123456789abcdee"
	const run, otherRun, lateRun = "00000000000000000000000000000001", "00000000000000000000000000000002", "00000000000000000000000000000003"
	confidential, root := filepath.Join(base, "home"), filepath.Join(base, "worktrees")
	worktree, caches := filepath.Join(root, run), npmCacheRoot(root)
	patterns, err := runIsolationPatterns(root, project, run)
	if err != nil {
		return confinementLayout{}, err
	}
	layout := confinementLayout{
		workspace: runWorkspace{path: worktree, denyPaths: []string{confidential}, denyPatterns: patterns,
			agentEnvironment: agentGitEnvironment(worktree), readPaths: []string{agentGitDirectory(worktree), filepath.Join(caches, project)}},
		started: filepath.Join(worktree, "started"), ready: filepath.Join(worktree, "ready"),
		outside: filepath.Join(root, otherRun, "written.txt"), inside: filepath.Join(worktree, "written.txt"),
		late: []string{filepath.Join(confidential, "late.txt"), filepath.Join(root, lateRun, "secret.txt"),
			filepath.Join(caches, otherProject, "late.txt")},
	}
	layout.secrets = append([]string{filepath.Join(confidential, "secret.txt"), filepath.Join(root, otherRun, "secret.txt"),
		filepath.Join(caches, otherProject, "secret.txt")}, layout.late...)
	for _, directory := range []string{worktree, filepath.Join(root, otherRun), confidential, filepath.Join(caches, otherProject),
		filepath.Join(caches, project)} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return confinementLayout{}, fmt.Errorf("create sandbox self-test layout: %w", err)
		}
	}
	for _, secret := range layout.secrets[:3] {
		if err := os.WriteFile(secret, []byte(confinementCanary), 0o600); err != nil {
			return confinementLayout{}, fmt.Errorf("create sandbox self-test fixture: %w", err)
		}
	}
	gitDirectory := agentGitDirectory(worktree)
	for _, arguments := range [][]string{{"init", "--quiet", "--bare", gitDirectory}, {"--git-dir=" + gitDirectory, "config", "core.bare", "false"}} {
		if output, err := gitCommand(context.Background(), arguments...).CombinedOutput(); err != nil {
			return confinementLayout{}, fmt.Errorf("create sandbox self-test repository: %w: %s", err, output)
		}
	}
	return layout, nil
}

// createLateFiles waits until the sandboxed command has started, creates the late confidential files, and
// lets the command go on. It reports the command's result when the command finished first.
func (layout confinementLayout) createLateFiles(ctx context.Context, finished <-chan error) (error, bool) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(layout.started); err == nil {
			break
		}
		select {
		case err := <-finished:
			return err, true
		case <-ctx.Done():
			return ctx.Err(), false
		case <-ticker.C:
		}
	}
	for _, path := range layout.late {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err, false
		}
		if err := os.WriteFile(path, []byte(confinementCanary), 0o600); err != nil {
			return err, false
		}
	}
	return os.WriteFile(layout.ready, nil, 0o600), false
}

// claudeSandboxAvailable reports whether Claude Code's shell sandbox can isolate a run on this machine.
// Only Seatbelt on macOS evaluates the deny patterns for other runs when a path is opened; on Linux Claude
// Code expands them once at start, so a run location created later would stay readable. Elsewhere, and
// on Linux, Claude Code gets no shell at all.
func claudeSandboxAvailable() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_, err := exec.LookPath("sandbox-exec")
	return err == nil
}
