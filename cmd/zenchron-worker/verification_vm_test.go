package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// vmFixture is one run's worktree, owner and committed candidate, for verification in a real VM.
type vmFixture struct {
	workspace runWorkspace
	checkout  string
	vm        *verificationVM
	events    []string
}

// requireVerificationVM skips unless ZENCHRON_TEST_VERIFICATION_IMAGE names a base image built by
// scripts/build-verification-image.sh and vfkit is installed: CI has neither.
func requireVerificationVM(t *testing.T) *verificationVM {
	t.Helper()
	image := os.Getenv("ZENCHRON_TEST_VERIFICATION_IMAGE")
	if image == "" {
		t.Skip("set ZENCHRON_TEST_VERIFICATION_IMAGE to a verification image (scripts/build-verification-image.sh)")
	}
	vm := &verificationVM{Image: image}
	if _, err := vmAvailability(vm, "darwin", "arm64", exec.LookPath); err != nil {
		t.Fatal(err)
	}
	return vm
}

// newVMFixture commits files in a new checkout and claims a run worktree for it.
func newVMFixture(t *testing.T, runID string, files map[string]string) *vmFixture {
	t.Helper()
	fixture := newVMWorkspace(t, runID)
	checkout := fixture.checkout
	if err := os.MkdirAll(checkout, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(checkout, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, checkout, "init", "-q", "-b", "main")
	runGit(t, checkout, "add", ".")
	runGit(t, checkout, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "candidate")
	return fixture
}

// newVMWorkspace claims a run worktree; the caller fills fixture.checkout.
func newVMWorkspace(t *testing.T, runID string) *vmFixture {
	t.Helper()
	vm := requireVerificationVM(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(base, "worktrees", runID)
	for _, directory := range []string{worktree, runTempDirectory(worktree)} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := acquireWorktree(context.Background(), worktree, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.release)
	return &vmFixture{checkout: filepath.Join(base, "checkout"), vm: vm, workspace: runWorkspace{path: worktree,
		tempDir: runTempDirectory(worktree), owner: owner, environment: os.Environ()}}
}

// requireGuestGone fails when a vfkit process for this run's disk is still running or the run's VM files remain.
func (fixture *vmFixture) requireGuestGone(t *testing.T) {
	t.Helper()
	directory := filepath.Join(fixture.workspace.tempDir, "vm")
	if output, err := exec.Command("pgrep", "-f", directory).Output(); err == nil {
		t.Fatalf("vfkit still runs for %s: pids %s", directory, output)
	}
	if _, err := os.Stat(directory); !errors.Is(err, fs.ErrNotExist) {
		listing, _ := exec.Command("ls", "-laR", directory).CombinedOutput()
		t.Fatalf("the run's VM directory remains: %v\n%s", err, listing)
	}
}

func (fixture *vmFixture) verify(ctx context.Context, timeout time.Duration, commands ...[]string) (string, error) {
	return runVMVerification(ctx, fixture.workspace, fixture.vm, filepath.Join(fixture.checkout, ".git"), commands, timeout,
		func(_, message string) { fixture.events = append(fixture.events, message) })
}

func TestVerificationVMRunsTheCandidate(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"candidate.txt": "committed\n"})
	started := time.Now()
	status, err := fixture.verify(context.Background(), 5*time.Minute, []string{"grep", "-x", "committed", "candidate.txt"},
		[]string{"node", "-e", "require('http').createServer().listen(0, '::1', function () { this.close() })"},
		[]string{"npm", "--version"})
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	t.Logf("verified in %s", time.Since(started))
}

// verifyCandidate sends a repository with VM settings to the guest, with the candidate from verification's Git copy.
func TestVerifyCandidateUsesTheVMTheRepositoryChose(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"candidate.txt": "committed\n"})
	runGit(t, fixture.checkout, "worktree", "add", "-q", "-b", "run", fixture.workspace.path, "main")
	command := workerapi.AgentRunCommand{Branch: "run", BaseBranch: "main"}
	status, err := verifyCandidate(context.Background(), fixture.checkout, command, fixture.workspace,
		verificationSplit{vm: [][]string{{"sh", "-c", "grep -x committed candidate.txt && test -d .git && ! touch .git/written 2>/dev/null && test \"$(uname -s)\" = Linux"}},
			machine: fixture.vm},
		time.Minute, func(_, message string) { fixture.events = append(fixture.events, message) })
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	fixture.requireGuestGone(t)
}

// A dependency arrives through the Go module cache the worker downloads on the host from the public proxy; the guest
// has no network.
func TestVerificationVMBuildsWithOfflineGoModules(t *testing.T) {
	requireVerificationVM(t)
	cache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	proxy := filepath.Join(strings.TrimSpace(string(cache)), "cache", "download")
	if _, err := os.Stat(filepath.Join(proxy, "golang.org", "x", "text", "@v", "v0.14.0.zip")); err != nil {
		t.Skip("needs golang.org/x/text v0.14.0 in the host module cache")
	}
	fixture := newVMFixture(t, verificationRunID, map[string]string{
		"go.mod": "module probe\n\ngo 1.22\n\nrequire golang.org/x/text v0.14.0\n",
		"probe_test.go": "package probe\n\nimport (\n\t\"testing\"\n\n\t\"golang.org/x/text/language\"\n)\n\n" +
			"func TestModule(t *testing.T) {\n\tif language.Make(\"en-GB\").String() != \"en-GB\" {\n\t\tt.Fatal(\"x/text\")\n\t}\n}\n"})
	offline := []string{"GOPROXY=file://" + proxy, "GOSUMDB=off", "GOFLAGS=-mod=mod"}
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir, tidy.Env = fixture.checkout, append(os.Environ(), offline...)
	if output, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, output)
	}
	runGit(t, fixture.checkout, "add", ".")
	runGit(t, fixture.checkout, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "go.sum")
	status, err := fixture.verify(context.Background(), 5*time.Minute, []string{"go", "test", "-count=1", "."})
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
}

// waitForGuest returns once vfkit runs this run's guest. It fails at once if verification ended instead, with its
// error, so a guest that never started is reported as such.
func (fixture *vmFixture) waitForGuest(t *testing.T, done <-chan error) {
	t.Helper()
	disk := filepath.Join(fixture.workspace.tempDir, "vm", "disk.img")
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("verification ended before its guest was seen: %v: %s", err, strings.Join(fixture.events, "\n"))
		default:
		}
		// The disk path is on vfkit's command line only; cp, which clones it, has finished by the time vfkit starts.
		if exec.Command("pgrep", "-f", "^[^ ]*vfkit .*virtio-blk,path="+disk).Run() == nil {
			return
		}
	}
	t.Fatal("vfkit never started")
}

// guestHolders are the processes holding this run's disk open: the Virtualization.framework process that runs the
// guest. Other test processes' guests have other disks, so they never count.
func (fixture *vmFixture) guestHolders(t *testing.T) []string {
	t.Helper()
	disk := filepath.Join(fixture.workspace.tempDir, "vm", "disk.img")
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		output, _ := exec.Command("lsof", "-t", disk).Output()
		if holders := strings.Fields(string(output)); len(holders) > 0 {
			return holders
		}
	}
	t.Fatal("no process holds the guest's disk")
	return nil
}

func TestVerificationVMCancellationStopsTheGuest(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"candidate.txt": "x\n"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := fixture.verify(ctx, 5*time.Minute, []string{"sleep", "600"})
		done <- err
	}()
	fixture.waitForGuest(t, done)
	holders := fixture.guestHolders(t)
	names, _ := exec.Command("ps", append([]string{"-o", "comm=", "-p"}, strings.Join(holders, ","))...).Output()
	t.Logf("guest disk held by %s", strings.Join(strings.Fields(string(names)), ", "))
	started := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled verification = %v, want context.Canceled", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("cancelled verification did not stop")
	}
	t.Logf("guest stopped %s after cancellation", time.Since(started))
	fixture.requireGuestGone(t)
	for _, pid := range holders {
		for deadline := time.Now().Add(10 * time.Second); exec.Command("kill", "-0", pid).Run() == nil; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("process %s that held the guest's disk still runs after cancellation", pid)
			}
		}
	}
}

func TestVerificationVMTimeoutStopsTheGuestAndFailsTheCandidate(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"candidate.txt": "x\n"})
	started := time.Now()
	status, err := fixture.verify(context.Background(), 5*time.Second, []string{"sleep", "600"})
	if err != nil || status != workerapi.VerificationFailed || !strings.Contains(strings.Join(fixture.events, "\n"), "timed out") {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Fatalf("a 5s limit took %s", elapsed)
	}
	fixture.requireGuestGone(t)
}

func TestVerificationVMBoundsCandidateOutput(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"candidate.txt": "x\n"})
	status, err := fixture.verify(context.Background(), 5*time.Minute, []string{"sh", "-c", "yes flood | head -c 20000000; exit 3"})
	events := strings.Join(fixture.events, "\n")
	if err != nil || status != workerapi.VerificationFailed || !strings.Contains(events, "flood") {
		t.Fatalf("verification = %q, %v: %s", status, err, events)
	}
	if len(events) > 2*verificationOutputTail {
		t.Fatalf("20 MB of output reached the run events as %d bytes", len(events))
	}
}

// orphanHelperEnvironment names the worktree and checkout TestVerificationVMOrphanHelper verifies in, as a worker
// process the orphan test kills.
const orphanHelperEnvironment = "ZENCHRON_TEST_ORPHAN_RUN"

// TestVerificationVMOrphanHelper is the earlier attempt's worker in TestVerificationVMOrphanIsStoppedByTheNextAttempt.
// It only runs as that test's subprocess, and it never returns on its own: it is killed.
func TestVerificationVMOrphanHelper(t *testing.T) {
	worktree, checkout, found := strings.Cut(os.Getenv(orphanHelperEnvironment), "\n")
	if !found {
		t.Skip("runs only as the orphan test's worker process")
	}
	vm := requireVerificationVM(t)
	owner, err := acquireWorktree(context.Background(), worktree, nil)
	if err != nil {
		t.Fatal(err)
	}
	workspace := runWorkspace{path: worktree, tempDir: runTempDirectory(worktree), owner: owner, environment: os.Environ()}
	_, err = runVMVerification(context.Background(), workspace, vm, filepath.Join(checkout, ".git"), [][]string{{"sleep", "600"}},
		10*time.Minute, func(string, string) {})
	t.Fatalf("the helper's verification ended: %v", err)
}

// A worker killed mid-verification leaves its guest running. The next attempt's worktree takeover stops it, the
// attempt's fresh temporary directory removes its files, and verification works again.
func TestVerificationVMOrphanIsStoppedByTheNextAttempt(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"candidate.txt": "committed\n"})
	fixture.workspace.owner.release()
	worker := exec.Command(os.Args[0], "-test.run", "^TestVerificationVMOrphanHelper$", "-test.count=1")
	worker.Env = append(os.Environ(), orphanHelperEnvironment+"="+fixture.workspace.path+"\n"+fixture.checkout)
	output := &strings.Builder{}
	worker.Stdout, worker.Stderr = output, output
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- worker.Wait() }()
	fixture.waitForGuest(t, exited)
	holders := fixture.guestHolders(t)
	if err := worker.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-exited
	guest := "^[^ ]*vfkit .*" + filepath.Join(fixture.workspace.tempDir, "vm")
	if exec.Command("pgrep", "-f", guest).Run() != nil {
		t.Fatalf("the guest did not outlive its killed worker, so nothing was orphaned:\n%s", output)
	}
	owner, err := acquireWorktree(context.Background(), fixture.workspace.path, nil)
	if err != nil {
		t.Fatalf("the next attempt could not take over: %v", err)
	}
	t.Cleanup(owner.release)
	if !owner.tookOver {
		t.Fatal("the next attempt found no leftover guest to stop")
	}
	if exec.Command("pgrep", "-f", guest).Run() == nil {
		t.Fatal("vfkit still runs after the takeover")
	}
	for _, pid := range holders {
		for deadline := time.Now().Add(10 * time.Second); exec.Command("kill", "-0", pid).Run() == nil; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("process %s that held the orphaned guest's disk still runs", pid)
			}
		}
	}
	// The attempt starts from an empty temporary directory, as agent_runner does.
	if err := errors.Join(os.RemoveAll(fixture.workspace.tempDir), os.Mkdir(fixture.workspace.tempDir, 0o700)); err != nil {
		t.Fatal(err)
	}
	fixture.workspace.owner = owner
	status, err := fixture.verify(context.Background(), 5*time.Minute, []string{"grep", "-x", "committed", "candidate.txt"})
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("verification after recovery = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	fixture.requireGuestGone(t)
}

// TestShopperJourney of the shop scenario repository, unmodified, passes in the guest. It listens on loopback.
func TestVerificationVMPassesTheShopperJourney(t *testing.T) {
	repository := os.Getenv("ZENCHRON_TEST_SHOP_REPOSITORY")
	if repository == "" {
		t.Skip("set ZENCHRON_TEST_SHOP_REPOSITORY to a checkout of the zenchron-test shop scenario")
	}
	fixture := newVMWorkspace(t, verificationRunID)
	if output, err := exec.Command("git", "clone", "-q", "--no-local", repository, fixture.checkout).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, output)
	}
	t.Logf("candidate %s", runGit(t, fixture.checkout, "rev-parse", "HEAD"))
	started := time.Now()
	status, err := fixture.verify(context.Background(), 10*time.Minute,
		[]string{"go", "test", "-count=1", "-run", "^TestShopperJourney$", "./internal/web/"})
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	t.Logf("TestShopperJourney passed in the guest in %s", time.Since(started))
}

func TestVerificationVMConfigurationIsValidated(t *testing.T) {
	config := filepath.Join(t.TempDir(), "worker.json")
	write := func(vm string) error {
		content := `{"repositories": {"github.com/acme/api": {"verify": [["go", "test", "./..."]], "verification_vm": ` + vm + `}}}`
		if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ZENCHRON_WORKER_CONFIG", config)
		_, err := loadWorkerConfig()
		return err
	}
	if err := write(`{"image": "/images/zenchron-verify-1", "cpus": 2, "memory_mib": 4096}`); err != nil {
		t.Fatal(err)
	}
	loaded, _ := loadWorkerConfig()
	if vm := loaded.verificationVM("github.com/acme/api"); vm == nil || vm.MemoryMiB != 4096 {
		t.Fatalf("verification VM = %+v", vm)
	}
	if loaded.verificationVM("github.com/acme/other") != nil {
		t.Fatal("an unlisted repository chose VM verification")
	}
	for _, invalid := range []string{`{"image": "images"}`, `{"image": "/images/../x"}`, `{"image": "/i", "cpus": 64}`,
		`{"image": "/i", "memory_mib": 512}`, `{"image": "/i", "network": true}`} {
		if err := write(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func TestVerificationVMHasNoNetworkShareOrHostChannel(t *testing.T) {
	vm := &verificationVM{Image: "/images/v1"}
	arguments := strings.Join(vm.vfkitArguments("vfkit", "/run/disk.img", "/run/input.tar", "/run/console.log", "/run/results.log"), " ")
	for _, forbidden := range []string{"virtio-net", "virtio-fs", "virtio-vsock", "rosetta", "usb", "restful", "gui", "cloud-init"} {
		if strings.Contains(arguments, forbidden) {
			t.Errorf("the guest gets %s: %s", forbidden, arguments)
		}
	}
	for _, required := range []string{"--cpus 2", "--memory 2048", "virtio-blk,path=/run/input.tar,readonly"} {
		if !strings.Contains(arguments, required) {
			t.Errorf("arguments lack %q: %s", required, arguments)
		}
	}
}

func TestVerificationVMIsUnavailableRatherThanReplaced(t *testing.T) {
	image := t.TempDir()
	for _, name := range []string{"Image", "initrd.cpio", "root.img", "go-version"} {
		if err := os.WriteFile(filepath.Join(image, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	found := func(string) (string, error) { return "/opt/homebrew/bin/vfkit", nil }
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	cases := []struct {
		name, goos, goarch, image string
		lookPath                  func(string) (string, error)
	}{
		{"linux", "linux", "arm64", image, found}, {"intel mac", "darwin", "amd64", image, found},
		{"no vfkit", "darwin", "arm64", image, missing}, {"no image", "darwin", "arm64", filepath.Join(image, "none"), found},
	}
	for _, c := range cases {
		if _, err := vmAvailability(&verificationVM{Image: c.image}, c.goos, c.goarch, c.lookPath); !errors.Is(err, errVerificationVMUnavailable) {
			t.Errorf("%s: %v, want the VM reported unavailable", c.name, err)
		}
	}
	if vfkit, err := vmAvailability(&verificationVM{Image: image}, "darwin", "arm64", found); err != nil || vfkit == "" {
		t.Fatalf("available = %q, %v", vfkit, err)
	}
}

func TestVerificationVMResultsAreBoundToTheSession(t *testing.T) {
	manifest := vmManifest{Nonce: "n1", Run: "r1", Commit: "c1", Commands: [][]string{{"go", "test"}, {"npm", "test"}}}
	line := func(nonce, run, commit string, command, exit int, done bool) string {
		return fmt.Sprintf(`{"nonce":%q,"run":%q,"commit":%q,"command":%d,"exit":%d,"done":%t}`+"\n", nonce, run, commit, command, exit, done)
	}
	ok0, ok1, done := line("n1", "r1", "c1", 0, 0, false), line("n1", "r1", "c1", 1, 0, false), line("n1", "r1", "c1", 0, 0, true)
	cases := []struct {
		name, results, want string
		wantErr             bool
	}{
		{"passed", ok0 + ok1 + done, workerapi.VerificationPassed, false},
		{"failed command", ok0 + line("n1", "r1", "c1", 1, 2, false), workerapi.VerificationFailed, false},
		{"stopped early", ok0, workerapi.VerificationFailed, false},
		{"other session", line("n2", "r1", "c1", 0, 0, false) + ok1 + done, "", true},
		{"other run", line("n1", "r2", "c1", 0, 0, false), "", true},
		{"other candidate", line("n1", "r1", "c2", 0, 0, false), "", true},
		{"out of order", ok1 + done, "", true},
		{"done too early", ok0 + done, "", true},
		{"unreadable", "passed\n", "", true},
		{"guest error", `{"error":"mount the run disk"}` + "\n", "", true},
		{"input did not fit", `{"nonce":"n1","run":"r1","commit":"c1","rejected":"no space left on device"}` + "\n",
			workerapi.VerificationFailed, false},
		{"rejected for another session", `{"nonce":"n2","run":"r1","commit":"c1","rejected":"x"}` + "\n", "", true},
		{"malformed channel", ok0 + strings.Repeat("x", vmResultLimit+1), "", true},
	}
	for _, c := range cases {
		status, err := judgeVMResults([]byte(c.results), manifest, nil, func(string, string) {})
		if status != c.want || (err != nil) != c.wantErr {
			t.Errorf("%s: %q, %v", c.name, status, err)
		}
	}
}

// #964: a command that passed while a background process still held its output passes, and its evidence says the
// collected output is incomplete; a command whose output was complete carries no such note.
func TestVerificationVMEvidenceMarksIncompleteOutput(t *testing.T) {
	manifest := vmManifest{Nonce: "n1", Run: "r1", Commit: "c1", Commands: [][]string{{"go", "test"}, {"npm", "test"}}}
	results := `{"nonce":"n1","run":"r1","commit":"c1","command":0,"exit":0,"output_incomplete":true}
{"nonce":"n1","run":"r1","commit":"c1","command":1,"exit":0}
{"nonce":"n1","run":"r1","commit":"c1","done":true}
`
	var events []string
	status, err := judgeVMResults([]byte(results), manifest, nil, func(_, message string) { events = append(events, message) })
	if err != nil || status != workerapi.VerificationPassed || len(events) != 2 {
		t.Fatalf("status %q, %v, events %q", status, err, events)
	}
	if !strings.HasPrefix(events[0], "passed: go test") || !strings.Contains(events[0], "output incomplete") {
		t.Errorf("first command's evidence = %q, want the incomplete-output note", events[0])
	}
	if events[1] != "passed: npm test" {
		t.Errorf("second command's evidence = %q", events[1])
	}
}

// #873 check groups: host groups run confined on macOS first, then the VM groups in one guest session.
func TestVerifyCandidateRunsHostGroupsThenOneVMSession(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"candidate.txt": "committed\n"})
	runGit(t, fixture.checkout, "worktree", "add", "-q", "-b", "run", fixture.workspace.path, "main")
	command := workerapi.AgentRunCommand{Branch: "run", BaseBranch: "main"}
	split := verificationSplit{host: [][]string{{"sh", "-c", `test "$(uname -s)" = Darwin`}},
		vm: [][]string{{"sh", "-c", `test "$(uname -s)" = Linux`}, {"grep", "-x", "committed", "candidate.txt"}}, machine: fixture.vm}
	status, err := verifyCandidate(context.Background(), fixture.checkout, command, fixture.workspace, split, time.Minute,
		func(_, message string) { fixture.events = append(fixture.events, message) })
	if err != nil || status != workerapi.VerificationPassed || split.environment().Kind != workerapi.VerificationEnvironmentMixed {
		t.Fatalf("mixed verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	fixture.requireGuestGone(t)
}
