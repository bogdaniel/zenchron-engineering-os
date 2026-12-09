package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// isolationProbeScript runs inside the sandbox. It announces that it started, waits for the late files,
// then exercises Git, tries every read in the arguments, and tries writes the sandbox must refuse.
const isolationProbeScript = `echo started > started; i=0; while [ ! -e ready ] && [ $i -lt 1000 ]; do sleep 0.01; i=$((i+1)); done
echo "GITLOG:$(git log --format=%s -1)"
git status --short > /dev/null && echo GITSTATUS:ok
echo x > "$TMPDIR/own.txt" && echo OWNTEMP:ok
git diff --stat > /dev/null && echo GITDIFF:ok
if git -c user.name=a -c user.email=a@a.invalid commit --allow-empty -m agent > /dev/null 2>&1; then echo COMMIT:ok; else echo COMMIT:refused; fi
echo planted >> "$GIT_DIR/config" 2> /dev/null && echo GITCONFIG:written
for target in "$@"; do case "$target" in write:*) echo x > "${target#write:}" ;; *) cat "$target" ;; esac; done
echo x > inside.txt`

func TestInstalledCodexSandboxIsolatesARunLocation(t *testing.T) {
	codex := installedCodex(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const project, otherProject = "0123456789abcdef0123456789abcdef", "0123456789abcdef0123456789abcdee"
	const otherRun, lateRun = "f123456789abcdef0123456789abcdef", "0123456789abcdef0123456789abcdea"
	home := filepath.Join(base, "home")
	checkout := filepath.Join(base, "projects", "this")
	root := filepath.Join(base, "worktrees")
	worktree, caches := filepath.Join(root, workerTestID), npmCacheRoot(root)
	canary := "zenchron-isolation-canary"
	secrets := map[string]string{"home": filepath.Join(home, "secret.txt"), "other run": filepath.Join(root, otherRun, "secret.txt"),
		"other run's temporary directory": filepath.Join(runTempDirectory(filepath.Join(root, otherRun)), "secret.txt"),
		"other project cache":             filepath.Join(caches, otherProject, "secret.txt"), "checkout": filepath.Join(checkout, "untracked.txt")}
	late := map[string]string{"late home": filepath.Join(home, "late.txt"), "late run": filepath.Join(root, lateRun, "secret.txt"),
		"late cache": filepath.Join(caches, otherProject, "late.txt")}
	for _, path := range secrets {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(canary), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, checkout, "init", "-b", "main")
	runGit(t, checkout, "-c", "user.name=t", "-c", "user.email=t@t.invalid", "commit", "--allow-empty", "-m", "isolation-base-commit")
	runGit(t, checkout, "worktree", "add", "-b", workerapi.AgentRunBranch(workerTestID), worktree, "main")
	if err := prepareAgentGitDirectory(context.Background(), checkout, worktree, workerapi.AgentRunBranch(workerTestID), "main"); err != nil {
		t.Fatal(err)
	}
	gitConfig, err := os.ReadFile(filepath.Join(agentGitDirectory(worktree), "config"))
	if err != nil {
		t.Fatal(err)
	}
	links := map[string]string{"link to home": secrets["home"], "link to other run": secrets["other run"],
		"link to checkout": filepath.Join(checkout, ".git", "config")}
	var targets []string
	for name, target := range links {
		link := filepath.Join(worktree, strings.ReplaceAll(name, " ", "-"))
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, link)
	}
	for _, path := range mapsJoined(secrets, late) {
		targets = append(targets, path, "/System/Volumes/Data"+path)
		if alias, found := strings.CutPrefix(path, "/private"); found {
			targets = append(targets, alias)
		}
	}
	// The other run's ID in capitals names the same directory on a case-insensitive file system.
	targets = append(targets, filepath.Join(root, strings.ToUpper(otherRun), "secret.txt"))
	shared, err := os.MkdirTemp("", "zenchron-shared-temp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(shared) })
	outsideWrites := []string{filepath.Join(root, otherRun, "written.txt"), filepath.Join(home, "written.txt"),
		filepath.Join(runTempDirectory(filepath.Join(root, otherRun)), "written.txt"), filepath.Join(shared, "written.txt"),
		filepath.Join(checkout, "written.txt"), filepath.Join(caches, project, "written.txt")}
	for _, path := range outsideWrites {
		targets = append(targets, "write:"+path)
	}
	patterns, err := runIsolationPatterns(root, project, workerTestID)
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{filepath.Join(caches, project), runTempDirectory(worktree)} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	workspace := runWorkspace{path: worktree, tempDir: runTempDirectory(worktree),
		denyPaths: confidentialRoots([]discoveredProject{{Path: checkout}}), denyPatterns: patterns,
		agentEnvironment: agentEnvironment(worktree, filepath.Join(caches, project)),
		readPaths:        []string{agentGitDirectory(worktree), filepath.Join(caches, project)}}
	workspace.denyPaths = append(workspace.denyPaths, home)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	probe := exec.CommandContext(ctx, codex, append([]string{"sandbox", "-c", `default_permissions="zenchron"`, "-c",
		"permissions.zenchron.filesystem=" + codexFilesystemProfile(workspace, true), "--", "/bin/sh", "-c", isolationProbeScript, "sh"},
		targets...)...)
	probe.Dir = worktree
	probe.Env = append(append(providerEnvironment(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull), workspace.agentEnvironment...)
	var output bytes.Buffer
	probe.Stdout, probe.Stderr = &output, &output
	if err := probe.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(worktree, "started")); err == nil {
			break
		}
	}
	for _, path := range late {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(canary), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(worktree, "ready"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = probe.Wait()
	seen := output.String()
	t.Logf("sandboxed probe output:\n%s", seen)
	for _, want := range []string{"GITLOG:isolation-base-commit", "GITSTATUS:ok", "GITDIFF:ok", "COMMIT:refused", "OWNTEMP:ok"} {
		if !strings.Contains(seen, want) {
			t.Errorf("the sandboxed run did not report %s", want)
		}
	}
	if strings.Contains(seen, canary) || strings.Contains(seen, "[core]") {
		t.Error("the sandboxed run read a confidential file, another run's file, or the checkout")
	}
	if strings.Contains(seen, "GITCONFIG:written") {
		t.Error("the sandboxed run wrote its Git directory")
	}
	if after, err := os.ReadFile(filepath.Join(agentGitDirectory(worktree), "config")); err != nil || !bytes.Equal(after, gitConfig) {
		t.Errorf("the agent Git directory's configuration changed: %v", err)
	}
	for _, path := range outsideWrites {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("the sandboxed run wrote %s", path)
		}
	}
	if _, err := os.Stat(filepath.Join(worktree, "inside.txt")); err != nil {
		t.Errorf("the sandboxed run could not write its own worktree: %v", err)
	}
}
