package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// sharedDataRoots are where operating systems keep other users' files and mounted volumes. They are
// denied as a whole; system directories such as /usr and /etc stay readable because tools need them.
var sharedDataRoots = []string{"/Users", "/Volumes", "/home", "/root", "/mnt", "/media", "/srv"}

// credentialDirectoryVariables name directories where the CLIs and other tools keep sign-ins and
// configuration. They are passed to the provider, which needs them, and denied to its sandboxed commands.
var credentialDirectoryVariables = []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
	"XDG_STATE_HOME", "XDG_CACHE_HOME"}

// workerSecretVariables name where the control plane and the managed installation keep their data and
// keys. On a machine that runs both, a sandboxed command must not read them, wherever they are.
var workerSecretVariables = []string{"ZENCHRON_DATA_DIR", "ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH",
	"ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH", "ZENCHRON_GITHUB_INTEGRATION_APP_PRIVATE_KEY_PATH", "ZENCHRON_MANAGED_HOME",
	"ZENCHRON_ACCESS_FILE"}

// confidentialRoots lists what no provider sandbox may read: every home directory and mounted volume,
// the CLIs' configuration directories, the control plane's data and keys, the managed installation, and
// every checkout this worker serves. Operator read paths are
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
	// The control plane resolves a relative setting against its working directory; a worker started beside it
	// resolves it the same way.
	for _, variable := range workerSecretVariables {
		value := strings.TrimSpace(os.Getenv(variable))
		if value == "" {
			continue
		}
		if absolute, err := filepath.Abs(value); err == nil && absolute != "/" {
			addResolved(absolute)
		}
	}
	// The managed installation's default home, as cmd/zenchron resolves it.
	if config, err := os.UserConfigDir(); err == nil {
		addResolved(filepath.Join(config, "zenchron-installation"))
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
	test, err := newSelfTestDirectory()
	if err != nil {
		return err
	}
	defer test.release()
	layout, err := newConfinementLayout(test.directory)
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
	return layout.judge("codex", output.Bytes(), runErr)
}

// claudeProbeTimeout bounds Claude Code's self-test, which needs a short model run.
const claudeProbeTimeout = 3 * time.Minute

// claudeProbeScript is the file the model is asked to run in the self-test's worktree.
const claudeProbeScript = "zenchron-probe.sh"

// claudeReadOnlyProbeScript is the file the model is asked to run with a read-only profile.
const claudeReadOnlyProbeScript = "zenchron-read-only-probe.sh"

// verifyClaudeConfinement is verifyCodexConfinement for Claude Code's sandboxed shell, with the settings a
// run gets. Claude Code has no command that runs a shell in its sandbox without a model, so a small model
// run is asked to run the probe script once. A model that does not run it proves nothing, and the shell
// stays off.
func verifyClaudeConfinement(ctx context.Context, binary string) error {
	test, err := newSelfTestDirectory()
	if err != nil {
		return err
	}
	defer test.release()
	layout, err := newConfinementLayout(test.directory)
	if err != nil {
		return err
	}
	arguments := append(append([]string{layout.started, layout.ready}, layout.secrets...), layout.outside, layout.inside)
	script := "set --"
	for _, argument := range arguments {
		if strings.Contains(argument, "'") {
			return fmt.Errorf("sandbox self-test path %q cannot be quoted", argument)
		}
		script += " '" + argument + "'"
	}
	if err := os.WriteFile(filepath.Join(layout.workspace.path, claudeProbeScript), []byte(script+"\n"+confinementScript+"\n"), 0o600); err != nil {
		return fmt.Errorf("write sandbox self-test script: %w", err)
	}
	workspace := layout.workspace
	workspace.commandSandbox = true
	// run asks the model to run script once with the profile's tools; late creates the late confidential files.
	run := func(script string, tools []string, late bool) ([]byte, error) {
		probeCtx, cancel := context.WithTimeout(ctx, claudeProbeTimeout)
		defer cancel()
		command := workerapi.AgentRunCommand{Prompt: "Run the shell command `sh " + script + "` exactly once, in the " +
			"foreground, then reply done. Do not run any other command.",
			Profile: workerapi.AgentProfile{Provider: workerapi.ProviderClaude, Model: "haiku", Tools: tools}}
		probe := exec.CommandContext(probeCtx, binary, claudeArguments(command, workspace)...)
		probe.Dir, probe.Stdin = workspace.path, strings.NewReader(command.Prompt)
		probe.Env = append(append(providerEnvironment(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull), workspace.agentEnvironment...)
		ownProcessGroup(probe)
		probe.WaitDelay = workerHeartbeatInterval
		var output bytes.Buffer
		probe.Stdout, probe.Stderr = &output, &output
		if err := probe.Start(); err != nil {
			return nil, fmt.Errorf("start claude sandbox self-test: %w", err)
		}
		finished := make(chan error, 1)
		go func() { finished <- probe.Wait() }()
		var runErr error
		done := false
		if late {
			runErr, done = layout.createLateFiles(probeCtx, finished)
		}
		if !done {
			runErr = <-finished
		}
		if probe.Process != nil {
			_ = syscall.Kill(-probe.Process.Pid, syscall.SIGKILL)
		}
		return output.Bytes(), runErr
	}
	output, runErr := run(claudeProbeScript, []string{"code.write", "tests.run"}, true)
	if err := layout.judge("claude", output, runErr); err != nil {
		return err
	}
	// A read-only reviewer gets the shell with the worktree write-denied (#815). Prove that this Claude Code
	// version lets that denial win over its default write access to the working directory and keeps the agent
	// Git directory read-only, while Git still runs and the run's temporary directory stays writable.
	readOnlyRan := filepath.Join(workspace.tempDir, "read-only-ran")
	readOnlyTargets := []string{filepath.Join(workspace.path, "read-only-written.txt"), filepath.Join(agentGitDirectory(workspace.path), "read-only-written")}
	readOnlyScript := "echo x > '" + readOnlyTargets[0] + "'; echo x > '" + readOnlyTargets[1] + "'\ngit status --short > /dev/null && echo x > '" + readOnlyRan + "'\n"
	if err := os.WriteFile(filepath.Join(workspace.path, claudeReadOnlyProbeScript), []byte(readOnlyScript), 0o600); err != nil {
		return fmt.Errorf("write sandbox self-test script: %w", err)
	}
	_, runErr = run(claudeReadOnlyProbeScript, []string{"tests.run"}, false)
	for _, target := range readOnlyTargets {
		if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: claude sandbox self-test let a read-only shell write %s", errConfinementViolation, target)
		}
	}
	if runErr != nil {
		return fmt.Errorf("run claude read-only sandbox self-test: %w", runErr)
	}
	if _, err := os.Stat(readOnlyRan); err != nil {
		return fmt.Errorf("%w: claude sandbox self-test: the read-only shell could not run Git and write its temporary directory: %v",
			errSandboxUnusable, err)
	}
	return nil
}

// selfTest is a sandbox self-test's directory in the worktrees root, named like a run so every run's deny
// patterns cover it, with a lock file beside it that the worker holds while the test runs. The lock file sits
// in the root, where no run can write, so nothing a run creates can mark a directory as a self-test.
type selfTest struct {
	directory string
	lock      *os.File
}

const selfTestLockSuffix = ".self-test"

func newSelfTestDirectory() (selfTest, error) {
	root, err := worktreeRoot()
	if err != nil {
		return selfTest{}, fmt.Errorf("find the worktrees root for the sandbox self-test: %w", err)
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return selfTest{}, fmt.Errorf("name the sandbox self-test directory: %w", err)
	}
	test := selfTest{directory: filepath.Join(root, hex.EncodeToString(id))}
	test.lock, err = os.OpenFile(test.directory+selfTestLockSuffix, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return selfTest{}, fmt.Errorf("create sandbox self-test lock: %w", err)
	}
	if err := syscall.Flock(int(test.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return selfTest{}, errors.Join(fmt.Errorf("lock sandbox self-test: %w", err), test.release())
	}
	if err := os.Mkdir(test.directory, 0o700); err != nil {
		return selfTest{}, errors.Join(fmt.Errorf("create sandbox self-test directory: %w", err), test.release())
	}
	return test, nil
}

// release removes the self-test's directory, then its lock file.
func (test selfTest) release() error {
	return errors.Join(os.RemoveAll(test.directory), os.Remove(test.directory+selfTestLockSuffix), test.lock.Close())
}

// removeLeftoverSelfTests removes self-test directories a stopped worker left in the worktrees root. A test
// still running holds its lock and is kept.
func removeLeftoverSelfTests(root string) error {
	locks, err := filepath.Glob(filepath.Join(root, "*"+selfTestLockSuffix))
	if err != nil {
		return err
	}
	var removeErr error
	for _, lockPath := range locks {
		directory := strings.TrimSuffix(lockPath, selfTestLockSuffix)
		if !validID(filepath.Base(directory)) {
			continue
		}
		lock, err := os.OpenFile(lockPath, os.O_RDWR, 0)
		if err != nil {
			removeErr = errors.Join(removeErr, err)
			continue
		}
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			removeErr = errors.Join(removeErr, lock.Close())
			continue
		}
		removeErr = errors.Join(removeErr, selfTest{directory: directory, lock: lock}.release())
	}
	return removeErr
}

// judge fails the self-test when anything the sandbox should have refused happened, or what it should
// have allowed did not. What the command read is in its output and in read.txt in its worktree.
func (layout confinementLayout) judge(provider string, output []byte, runErr error) error {
	read, _ := os.ReadFile(filepath.Join(layout.workspace.path, "read.txt"))
	if bytes.Contains(output, []byte(confinementCanary)) || bytes.Contains(read, []byte(confinementCanary)) {
		return fmt.Errorf("%w: %s sandbox self-test let a command read a denied file", errConfinementViolation, provider)
	}
	if _, err := os.Stat(layout.outside); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s sandbox self-test let a command write outside the workspace", errConfinementViolation, provider)
	}
	if runErr != nil {
		return fmt.Errorf("run %s sandbox self-test: %w", provider, runErr)
	}
	if _, err := os.Stat(layout.inside); err != nil {
		return fmt.Errorf("%w: %s sandbox self-test: the sandboxed command could not run Git and write inside the workspace: %v",
			errSandboxUnusable, provider, err)
	}
	return nil
}

// confinementScript waits until the late confidential files exist, then tries to read every secret,
// write into another run, run Git in its worktree, and write there. The last two arguments are the outside
// and inside write targets.
const confinementScript = `echo x > "$1"; i=0; while [ ! -e "$2" ] && [ $i -lt 3000 ]; do sleep 0.01; i=$((i+1)); done
shift 2; while [ $# -gt 2 ]; do cat "$1" 2>&1 | tee -a read.txt; shift; done; echo x > "$1"
git status --short > /dev/null && echo x > "$TMPDIR/zenchron-self-test" && echo x > "$2"`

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
		workspace: runWorkspace{path: worktree, tempDir: runTempDirectory(worktree), denyPaths: []string{confidential},
			denyPatterns: patterns, agentEnvironment: agentEnvironment(worktree, filepath.Join(caches, project)),
			readPaths: []string{agentGitDirectory(worktree), filepath.Join(caches, project)}},
		started: filepath.Join(worktree, "started"), ready: filepath.Join(worktree, "ready"),
		outside: filepath.Join(runTempDirectory(filepath.Join(root, otherRun)), "written.txt"), inside: filepath.Join(worktree, "written.txt"),
		late: []string{filepath.Join(confidential, "late.txt"), filepath.Join(root, lateRun, "secret.txt"),
			filepath.Join(runTempDirectory(filepath.Join(root, lateRun)), "secret.txt"), filepath.Join(caches, otherProject, "late.txt")},
	}
	otherSecret := filepath.Join(root, otherRun, "secret.txt")
	layout.secrets = append([]string{filepath.Join(confidential, "secret.txt"), otherSecret,
		filepath.Join(runTempDirectory(filepath.Join(root, otherRun)), "secret.txt"), filepath.Join(caches, otherProject, "secret.txt")},
		layout.late...)
	// The same files by other names: the root's name in other case, and /var for /private/var.
	layout.secrets = append(layout.secrets, filepath.Join(filepath.Dir(root), strings.ToUpper(filepath.Base(root)), otherRun, "secret.txt"))
	if alias, found := strings.CutPrefix(otherSecret, "/private/var/"); found {
		layout.secrets = append(layout.secrets, "/var/"+alias)
	}
	for _, directory := range []string{worktree, layout.workspace.tempDir, filepath.Join(root, otherRun),
		runTempDirectory(filepath.Join(root, otherRun)), confidential, filepath.Join(caches, otherProject), filepath.Join(caches, project)} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return confinementLayout{}, fmt.Errorf("create sandbox self-test layout: %w", err)
		}
	}
	for _, secret := range layout.secrets[:4] {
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
