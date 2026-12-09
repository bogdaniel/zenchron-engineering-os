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

func TestVerificationProfileConfinesFilesAndNetwork(t *testing.T) {
	patterns, err := runIsolationPatterns("/runs", verificationRunID, verificationRunID)
	if err != nil {
		t.Fatal(err)
	}
	workspace := runWorkspace{path: "/runs/" + verificationRunID, tempDir: "/runs/" + verificationRunID + ".tmp",
		denyPaths: []string{"/Users"}, readPaths: []string{"/opt/cache"}, denyPatterns: patterns}
	profile, err := verificationProfile(workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{`(deny network*)`, `(allow network-bind network-inbound (local ip "localhost:*"))`,
		`(allow network-outbound (remote ip "localhost:*"))`,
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

// isolationProbeTest runs inside verification. TestIsolation starts its own listeners with httptest on IPv4 and
// IPv6 and must reach them, and must be refused the files and the write the environment names, and the internet. TestHold keeps two listeners
// open until it is stopped.
const isolationProbeTest = `package probe

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	if connection, err := net.DialTimeout("tcp", "1.1.1.1:443", time.Second); err == nil {
		connection.Close()
		t.Error("reached the internet")
	}
}

func TestHold(t *testing.T) {
	var ports []string
	for _, host := range []string{"127.0.0.1", "[::1]"} {
		listener, err := net.Listen("tcp", host+":0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		ports = append(ports, listener.Addr().String())
	}
	if err := os.WriteFile(filepath.Join(os.TempDir(), "held"), []byte(strings.Join(ports, " ")), 0o600); err != nil {
		t.Fatal(err)
	}
	fmt.Println("holding", ports)
	time.Sleep(10 * time.Minute)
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

func TestIsolatedVerificationRunsListenerTestsAndRefusesEverythingElse(t *testing.T) {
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

func TestIsolatedVerificationSeparatesConcurrentRunsAndClosesListenersOnCancel(t *testing.T) {
	base := requireVerificationSandbox(t)
	holder := newIsolationFixture(t, base, verificationRunID, verificationOtherRunID)
	holder.workspace.environment = holder.environment()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan string, 1)
	go func() {
		status, _ := runVerification(ctx, holder.workspace, [][]string{{"go", "test", "-count=1", "-run", "^TestHold$", "-v", "."}},
			5*time.Minute, func(string, string) {})
		finished <- status
	}()
	held := filepath.Join(holder.workspace.tempDir, "held")
	deadline := time.Now().Add(3 * time.Minute)
	var heldAddresses []string
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(held); err == nil && len(strings.Fields(string(data))) == 2 {
			heldAddresses = strings.Fields(string(data))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if heldAddresses == nil {
		t.Fatal("the first run never opened its listeners")
	}
	// A second run verifies with its own listeners while the first one's are open; neither disturbs the other.
	second := newIsolationFixture(t, base, verificationOtherRunID, verificationRunID)
	second.workspace.environment = second.environment()
	var events []string
	status, err := runVerification(context.Background(), second.workspace,
		[][]string{{"go", "test", "-count=1", "-run", "^TestIsolation$", "."}}, 5*time.Minute,
		func(_, message string) { events = append(events, message) })
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("second run = %q, %v: %s", status, err, strings.Join(events, "\n"))
	}
	cancel()
	select {
	case status := <-finished:
		if status == workerapi.VerificationPassed {
			t.Fatal("a cancelled verification passed")
		}
	case <-time.After(time.Minute):
		t.Fatal("verification did not stop after cancellation")
	}
	for _, address := range heldAddresses {
		if connection, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			connection.Close()
			t.Errorf("listener %s outlived its cancelled verification", address)
		}
	}
}
