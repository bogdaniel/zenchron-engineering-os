package main

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestVerificationProfileConfinesFilesAndLeavesNetworkAlone(t *testing.T) {
	patterns, err := runIsolationPatterns("/runs", verificationRunID, verificationRunID)
	if err != nil {
		t.Fatal(err)
	}
	workspace := runWorkspace{path: "/runs/" + verificationRunID, tempDir: "/runs/" + verificationRunID + ".tmp",
		denyPaths: []string{"/Users"}, readPaths: []string{"/opt/cache"}, denyPatterns: patterns,
		environment: []string{"SSH_AUTH_SOCK=/run/ssh.sock"}}
	t.Setenv("SSH_AUTH_SOCK", "/agent/ssh.sock")
	profile, err := verificationProfile(workspace)
	if err != nil {
		t.Fatal(err)
	}
	// The only network rules deny the SSH agent sockets; nothing else about verification networking changes.
	for _, line := range strings.Split(profile, "\n") {
		if strings.Contains(line, "network") && !strings.HasPrefix(line, "(deny network-outbound ") {
			t.Errorf("the profile changes verification networking: %s", line)
		}
	}
	for _, rule := range []string{
		`(deny network-outbound (regex #"^/private/tmp/com\.apple\.launchd\.[^/]+/Listeners$"))`,
		`(deny network-outbound (literal "/agent/ssh.sock"))`, `(deny network-outbound (literal "/run/ssh.sock"))`,
		`(deny mach-lookup (global-name "com.apple.SecurityServer") (global-name-prefix "com.apple.securityd"))`,
		`(deny file-read* (subpath "/Users"))`, `(allow file-read* (subpath "/opt/cache"))`, `(deny file-write* (subpath "/"))`,
		`(allow file-write* (subpath "/runs/` + verificationRunID + `.tmp"))`, `(deny file-write* (subpath "/opt/cache"))`,
		`(deny file-read* file-write* (regex #"^/runs/[123456789abcdef]"))`} {
		if !strings.Contains(profile, rule+"\n") {
			t.Errorf("profile lacks %s:\n%s", rule, profile)
		}
	}
	// Seatbelt applies the last matching rule: the other runs' patterns must follow every allowance.
	if strings.LastIndex(profile, "allow ") > strings.Index(profile, "(regex") {
		t.Fatalf("rules are out of order:\n%s", profile)
	}
	workspace.denyPaths = []string{`/Users/a"b`}
	if _, err := verificationProfile(workspace); !errors.Is(err, errUnquotablePath) {
		t.Fatalf("a path with a quote was written into the profile: %v", err)
	}
}

const verificationRunID, verificationOtherRunID = "00000000000000000000000000000001", "00000000000000000000000000000002"

// isolationProbeTest runs inside verification. It must be refused the files and the write the environment names.
// It also serves and reaches its own listeners on IPv4 and IPv6, which shows the sandbox left loopback networking as
// it was before; the profile adds no network rule at all.
const isolationProbeTest = `package probe

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestIsolation(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "[::1]"} {
		listener, err := net.Listen("tcp", host+":0")
		if err != nil {
			t.Fatalf("own listener on %s: %v", host, err)
		}
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "own") }))
		server.Listener = listener
		server.Start()
		response, err := http.Get(server.URL)
		if err != nil {
			t.Fatalf("own server %s: %v", server.URL, err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		server.Close()
		if string(body) != "own" {
			t.Fatalf("own server answered %q", body)
		}
	}
	for _, path := range strings.Fields(os.Getenv("PROBE_DENIED_FILES")) {
		if _, err := os.ReadFile(path); err == nil {
			t.Errorf("read %s", path)
		}
	}
	if err := os.WriteFile(os.Getenv("PROBE_DENIED_WRITE"), []byte("x"), 0o600); err == nil {
		t.Errorf("wrote %s", os.Getenv("PROBE_DENIED_WRITE"))
	}
}
`

type isolationFixture struct {
	workspace           runWorkspace
	secret, otherSecret string
	deniedWrite         string
}

// newIsolationFixture lays out one run in a worktrees root with another run and a confidential directory beside it.
func newIsolationFixture(t *testing.T, base, runID, otherRunID string) isolationFixture {
	t.Helper()
	root := filepath.Join(base, "worktrees")
	worktree, other, confidential := filepath.Join(root, runID), filepath.Join(root, otherRunID), filepath.Join(base, "home")
	for _, directory := range []string{worktree, runTempDirectory(worktree), other, confidential} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fixture := isolationFixture{secret: filepath.Join(confidential, "secret.txt"), otherSecret: filepath.Join(other, "secret.txt"),
		deniedWrite: filepath.Join(other, "written.txt")}
	for _, path := range []string{fixture.secret, fixture.otherSecret} {
		if err := os.WriteFile(path, []byte(confinementCanary), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{"go.mod": "module probe\n\ngo 1.22\n", "probe_test.go": isolationProbeTest}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	patterns, err := runIsolationPatterns(root, verificationRunID, runID)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := acquireWorktree(context.Background(), worktree, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.release)
	fixture.workspace = runWorkspace{path: worktree, tempDir: runTempDirectory(worktree), owner: owner,
		denyPaths: []string{confidential}, denyPatterns: patterns}
	return fixture
}

func (fixture isolationFixture) environment() []string {
	return append(os.Environ(), "PROBE_DENIED_FILES="+fixture.secret+" "+fixture.otherSecret, "PROBE_DENIED_WRITE="+fixture.deniedWrite)
}

func requireVerificationSandbox(t *testing.T) string {
	t.Helper()
	if !claudeSandboxAvailable() {
		t.Skip("the isolated verification environment needs macOS Seatbelt")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("needs the Go toolchain on PATH")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return base
}

func TestIsolatedVerificationRefusesConfidentialFilesAndOtherRuns(t *testing.T) {
	base := requireVerificationSandbox(t)
	fixture := newIsolationFixture(t, base, verificationRunID, verificationOtherRunID)
	fixture.workspace.environment = fixture.environment()
	var events []string
	emit := func(_, message string) { events = append(events, message) }
	command := [][]string{{"go", "test", "-count=1", "-run", "^TestIsolation$", "."}}
	status, err := runVerification(context.Background(), fixture.workspace, command, 5*time.Minute, emit)
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("isolated verification = %q, %v: %s", status, err, strings.Join(events, "\n"))
	}
	if _, err := os.Stat(fixture.deniedWrite); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verification wrote into another run: %v", err)
	}
	// The same probe outside the environment reads what it must not, so its passing above is the environment's doing.
	control := exec.Command("go", "test", "-count=1", "-run", "^TestIsolation$", ".")
	control.Dir, control.Env = fixture.workspace.path, fixture.workspace.environment
	if output, err := control.CombinedOutput(); err == nil || !strings.Contains(string(output), "read "+fixture.secret) {
		t.Fatalf("the probe passed without the isolated environment, so it proves nothing: %v\n%s", err, output)
	}
}

func TestVerificationOnMacOSWithoutSeatbeltIsUnavailableNotUnconfined(t *testing.T) {
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	if launcher, err := verificationLauncher("darwin", missing); launcher != "" || !errors.Is(err, errVerificationSandboxUnavailable) {
		t.Fatalf("macOS without sandbox-exec = %q, %v; want the environment reported unavailable", launcher, err)
	}
	if launcher, err := verificationLauncher("linux", missing); launcher != "" || err != nil {
		t.Fatalf("linux = %q, %v; verification is not confined there yet", launcher, err)
	}
}

// listenUnix opens a Unix socket listener at path and removes it when the test ends.
func listenUnix(t *testing.T, path string) *net.UnixListener {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close(); os.RemoveAll(filepath.Dir(path)) })
	return listener
}

func requireNoConnection(t *testing.T, listener *net.UnixListener) {
	t.Helper()
	if err := listener.SetDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if connection, err := listener.Accept(); err == nil {
		connection.Close()
		t.Fatalf("verification connected to %s", listener.Addr())
	}
}

func TestIsolatedVerificationCannotReachSSHAgentSockets(t *testing.T) {
	base := requireVerificationSandbox(t)
	fixture := newIsolationFixture(t, base, verificationRunID, verificationOtherRunID)
	fixture.workspace.environment = fixture.environment()
	// Unix socket paths are short; t.TempDir is too long for them on macOS.
	agent, err := os.MkdirTemp("/tmp", "zc-agent-")
	if err != nil {
		t.Fatal(err)
	}
	sockets := map[string]string{
		"SSH_AUTH_SOCK":    filepath.Join(agent, "agent.sock"),
		"launchd listener": "/private/tmp/com.apple.launchd.zc" + filepath.Base(agent)[len("zc-agent-"):] + "/Listeners",
	}
	t.Setenv("SSH_AUTH_SOCK", sockets["SSH_AUTH_SOCK"])
	for name, path := range sockets {
		listener := listenUnix(t, path)
		var events []string
		status, err := runVerification(context.Background(), fixture.workspace, [][]string{{"/usr/bin/nc", "-U", path}},
			time.Minute, func(_, message string) { events = append(events, message) })
		if err != nil || status != workerapi.VerificationFailed {
			t.Fatalf("%s: verification = %q, %v: %s", name, status, err, strings.Join(events, "\n"))
		}
		requireNoConnection(t, listener)
		// The same connection outside verification succeeds, so the refusal above is the sandbox's doing.
		connection, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("%s: control connection failed: %v", name, err)
		}
		connection.Close()
	}
}

// keychainRefusal is what security prints when its keychain service lookups are denied; a plain missing item prints
// only "could not be found". Both exit 44, so the message is the only way to tell them apart.
const keychainRefusal = "One or more parameters passed to a function were not valid"

func TestIsolatedVerificationCannotUseTheKeychain(t *testing.T) {
	base := requireVerificationSandbox(t)
	fixture := newIsolationFixture(t, base, verificationRunID, verificationOtherRunID)
	fixture.workspace.environment = fixture.environment()
	// A service name no keychain holds: the test never reads a real secret.
	lookup := []string{"/usr/bin/security", "find-generic-password", "-s", "zenchron-test-nonexistent-" + verificationRunID}
	var events []string
	status, err := runVerification(context.Background(), fixture.workspace, [][]string{lookup}, time.Minute,
		func(_, message string) { events = append(events, message) })
	if err != nil || status != workerapi.VerificationFailed || !strings.Contains(strings.Join(events, "\n"), keychainRefusal) {
		t.Fatalf("keychain lookup in verification = %q, %v: %s", status, err, strings.Join(events, "\n"))
	}
	output, _ := exec.Command(lookup[0], lookup[1:]...).CombinedOutput()
	if strings.Contains(string(output), keychainRefusal) || !strings.Contains(string(output), "could not be found") {
		t.Fatalf("outside verification the lookup should only miss the item:\n%s", output)
	}
}

// An artifact workspace writes its own artifact directory and temporary directory only; the candidate checkout, its Git
// metadata, and the protected oracle store are refused, and an overlapping layout is refused before anything runs.
func TestArtifactWorkspaceProfileWritesOnlyTheArtifactDirectory(t *testing.T) {
	artifactDir, candidate, oracles := "/artifacts/"+verificationRunID, "/runs/"+verificationRunID, "/state/oracles"
	workspace, err := artifactWorkspace(artifactDir, candidate, []string{oracles}, nil)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := verificationProfile(workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{
		`(allow file-write* (subpath "` + artifactDir + `"))`,
		`(allow file-write* (subpath "` + artifactDir + `.tmp"))`,
		`(deny file-write* (subpath "` + candidate + `"))`,
		`(deny file-read* (subpath "` + oracles + `"))`,
	} {
		if !strings.Contains(profile, rule+"\n") {
			t.Errorf("profile lacks %s:\n%s", rule, profile)
		}
	}
	for name, layout := range map[string][]string{
		"artifacts inside the candidate": {candidate + "/out", candidate, oracles},
		"candidate inside the artifacts": {artifactDir, artifactDir + "/checkout", oracles},
		"oracles inside the artifacts":   {artifactDir, candidate, artifactDir + "/oracles"},
		"relative artifact directory":    {"artifacts", candidate, oracles},
	} {
		if _, err := artifactWorkspace(layout[0], layout[1], layout[2:], nil); !errors.Is(err, errUnsafeRunLocation) {
			t.Errorf("%s: err = %v, want an unsafe run location", name, err)
		}
	}
	if _, err := artifactWorkspace(artifactDir, candidate, []string{candidate + "/.git"}, nil); !errors.Is(err, errUnsafeRunLocation) {
		t.Errorf("a protected location inside the candidate was accepted: %v", err)
	}
}

// The sandbox itself refuses the writes: inside the artifact directory they succeed, into the candidate or its Git
// metadata or the oracle store they are refused. macOS Seatbelt only, like the other sandbox tests.
func TestArtifactWorkspaceSandboxRefusesCandidateGitAndOracleWrites(t *testing.T) {
	base := requireVerificationSandbox(t)
	candidate, artifactDir, oracles := filepath.Join(base, "candidate"), filepath.Join(base, "artifacts", verificationRunID),
		filepath.Join(base, "oracles")
	for _, directory := range []string{filepath.Join(candidate, ".git"), artifactDir, oracles} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	existing := []string{filepath.Join(candidate, "guard.go"), filepath.Join(candidate, ".git", "config"),
		filepath.Join(oracles, "oracle_test.go")}
	for _, path := range existing {
		if err := os.WriteFile(path, []byte("original\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	workspace, err := artifactWorkspace(artifactDir, candidate, []string{oracles}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sandbox, err := isolatedVerificationPrefix(workspace)
	if err != nil || len(sandbox) == 0 {
		t.Fatalf("no sandbox prefix: %v", err)
	}
	run := func(script, target string) error {
		return exec.Command(sandbox[0], append(sandbox[1:], "/bin/sh", "-c", script, target)...).Run()
	}
	if err := run(`echo probe > "$0"`, filepath.Join(artifactDir, "fixture_test.go")); err != nil {
		t.Errorf("writing the artifact directory was refused: %v", err)
	}
	for _, path := range existing {
		if err := run(`echo probe > "$0"`, path); err == nil {
			t.Errorf("the sandbox let the artifact agent overwrite %s", path)
		}
	}
	if err := run(`cat "$0" > /dev/null`, existing[2]); err == nil {
		t.Errorf("the sandbox let the artifact agent read the protected oracle %s", existing[2])
	}
}
