package main

import (
	"context"
	"errors"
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
		denyPaths: []string{"/Users"}, readPaths: []string{"/opt/cache"}, denyPatterns: patterns}
	profile, err := verificationProfile(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(profile, "network") {
		t.Errorf("the profile changes verification networking:\n%s", profile)
	}
	for _, rule := range []string{`(deny file-read* (subpath "/Users"))`, `(allow file-read* (subpath "/opt/cache"))`, `(deny file-write* (subpath "/"))`,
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
