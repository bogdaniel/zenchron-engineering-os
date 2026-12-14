package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// The host-side module download is driven by the untrusted go.mod. These tests check it uses only the public proxy,
// none of the worker's Go settings or credentials, and the session deadline.

// silentListener accepts connections, counts them and never answers.
func silentListener(t *testing.T) (net.Listener, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := &atomic.Int32{}
	var mutex sync.Mutex
	var held []net.Conn
	t.Cleanup(func() {
		listener.Close()
		mutex.Lock()
		defer mutex.Unlock()
		for _, connection := range held {
			connection.Close()
		}
	})
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			mutex.Lock()
			held = append(held, connection)
			mutex.Unlock()
		}
	}()
	return listener, accepted
}

func TestVMModuleDownloadEnvironmentIsFixed(t *testing.T) {
	environment, err := goModuleDownloadEnvironment(t.TempDir(), "/opt/homebrew/bin/go", "/run/gomodcache")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(environment, "\n") + "\n"
	for _, required := range []string{"GOPROXY=https://proxy.golang.org\n", "GOSUMDB=sum.golang.org\n", "GONOSUMDB=\n",
		"GOPRIVATE=\n", "GOINSECURE=\n", "GONOPROXY=\n", "GOVCS=*:off\n", "GOAUTH=off\n", "GOENV=off\n",
		"GOTOOLCHAIN=local\n", "NETRC=/dev/null\n", "GIT_CONFIG_GLOBAL=/dev/null\n"} {
		if !strings.Contains(joined, required) {
			t.Errorf("environment lacks %q:\n%s", required, joined)
		}
	}
	for _, entry := range environment {
		if strings.Contains(entry, os.Getenv("HOME")) || strings.HasPrefix(entry, "SSH_AUTH_SOCK=") || strings.Contains(entry, ",direct") {
			t.Errorf("environment carries host state: %s", entry)
		}
	}
}

// A requirement the proxy does not serve fails the candidate; there is no VCS or direct fallback.
func TestVerificationVMModuleNotOnTheProxyFailsWithoutDirectFetch(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{
		"go.mod": "module probe\n\ngo 1.22\n\nrequire github.com/zenchron-nonexistent-owner/nothere v1.0.0\n"})
	status, err := fixture.verify(context.Background(), 2*time.Minute, []string{"true"})
	events := strings.Join(fixture.events, "\n")
	if err != nil || status != workerapi.VerificationFailed {
		t.Fatalf("verification = %q, %v: %s", status, err, events)
	}
	// The proxy's own response may quote its git error; a fetch from this host would name this run's module cache
	// (gomodcache/cache/vcs) or the go-get lookup instead.
	if !strings.Contains(events, "reading https://proxy.golang.org/") || !strings.Contains(events, "404 Not Found") ||
		strings.Contains(events, fixture.workspace.tempDir) || strings.Contains(events, "unrecognized import path") ||
		strings.Contains(events, "go-get=1") {
		t.Fatalf("the download did not stay on the proxy:\n%s", events)
	}
	fixture.requireGuestGone(t)
}

// The worker's own Go settings and credentials are ignored: a proxy, private pattern and netrc in its environment
// are never used, and the home directory with the netrc is denied by the sandbox anyway.
func TestVerificationVMModuleDownloadIgnoresHostSettingsAndCredentials(t *testing.T) {
	trap, accepted := silentListener(t)
	fixture := newVMFixture(t, verificationRunID, map[string]string{
		"go.mod": "module probe\n\ngo 1.22\n\nrequire golang.org/x/text v0.14.0\n",
		"go.sum": "golang.org/x/text v0.14.0 h1:ScX5w1eTa3QqT8oi6+ziP7dTV1S2+ALU0bI+0zXKWiQ=\n" +
			"golang.org/x/text v0.14.0/go.mod h1:18ZOQIKpY8NJVqYksKHtTdi31H5itFRjB5/qKTNYzSU=\n",
		"probe_test.go": "package probe\n\nimport (\n\t\"testing\"\n\n\t_ \"golang.org/x/text/language\"\n)\n\nfunc TestModule(t *testing.T) {}\n"})
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	netrc := filepath.Join(home, ".netrc")
	if err := os.WriteFile(netrc, []byte("machine proxy.golang.org login canary password "+confinementCanary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proxy := "http://" + trap.Addr().String()
	fixture.workspace.denyPaths = []string{home}
	fixture.workspace.environment = append(fixture.workspace.environment, "HOME="+home, "NETRC="+netrc,
		"GOPROXY="+proxy+",direct", "GOPRIVATE=*", "GONOSUMDB=*", "GOINSECURE=*", "GOFLAGS=-insecure", "GOAUTH=netrc")
	status, err := fixture.verify(context.Background(), 3*time.Minute, []string{"go", "test", "-count=1", "."})
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	if accepted.Load() != 0 {
		t.Fatalf("the download used the worker's GOPROXY %s", proxy)
	}
}

// A proxy that never answers is bounded by the session deadline, which covers input packing.
func TestVerificationVMModuleDownloadIsBoundedByTheSessionTimeout(t *testing.T) {
	trap, accepted := silentListener(t)
	previous := goModuleProxy
	goModuleProxy = "http://" + trap.Addr().String()
	t.Cleanup(func() { goModuleProxy = previous })
	fixture := newVMFixture(t, verificationRunID, map[string]string{
		"go.mod": "module probe\n\ngo 1.22\n\nrequire golang.org/x/text v0.14.0\n"})
	started := time.Now()
	status, err := fixture.verify(context.Background(), 3*time.Second, []string{"true"})
	elapsed := time.Since(started)
	if err != nil || status != workerapi.VerificationFailed || !strings.Contains(strings.Join(fixture.events, "\n"), "timed out") {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	if accepted.Load() == 0 {
		t.Fatal("the download never reached the stalled proxy, so the timeout was not tested")
	}
	if elapsed > 15*time.Second {
		t.Fatalf("a 3s session took %s", elapsed)
	}
	fixture.requireGuestGone(t)
}

func TestVMInputIsCapped(t *testing.T) {
	writer := &cappedWriter{writer: &strings.Builder{}, remaining: 10}
	if _, err := writer.Write(make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte{0}); err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("over-cap write = %v", err)
	}
}

// Each of these go.mod files is the candidate's mistake or attack: verification fails, and no worker error is
// raised, so the run is not retried as an environment fault.
func TestVerificationVMRejectsBadGoModsAsCandidateFailures(t *testing.T) {
	cases := map[string]string{
		"malformed go.mod": "module probe\n\ngo 1.22\n\nrequire (\n\tthis is not a requirement\n",
		"local replace":    "module probe\n\ngo 1.22\n\nrequire example.com/m v1.0.0\n\nreplace example.com/m => ../../etc\n",
		"bogus go version": "module probe\n\ngo 1.22-not-a-version\n",
	}
	for name, goMod := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := newVMFixture(t, verificationRunID, map[string]string{"go.mod": goMod})
			status, err := fixture.verify(context.Background(), 2*time.Minute, []string{"true"})
			if err != nil || status != workerapi.VerificationFailed {
				t.Fatalf("verification = %q, %v; want failed and no worker error: %s", status, err, strings.Join(fixture.events, "\n"))
			}
			fixture.requireGuestGone(t)
		})
	}
}

func TestCheckGoModRejectsLocalReplacementsAndBogusVersions(t *testing.T) {
	cases := []struct {
		goMod    string
		rejected bool
	}{
		{"module m\ngo 1.22\n", false},
		{"module m\ngo 1.22.0 // pinned\n", false},
		{"module m\ngo 1.22\nreplace a.com/x => b.com/y v1.0.0\n", false},
		{"module m\ngo banana\n", true},
		{"module m\ngo 1.22-not-a-version\n", true},
		{"module m\ngo 1.23rc1\n", false},
		{"module m\ngo 1.22\nreplace a.com/x => ./x\n", true},
		{"module m\ngo 1.22\nreplace a.com/x v1.0.0 => /Users/me/secret\n", true},
		{"module m\ngo 1.22\nreplace (\n\ta.com/x => b.com/y v1.0.0\n\ta.com/z => \"../z\"\n)\n", true},
		{"module m\ngo 1.22\nreplace a.com/x => ..\n", true},
	}
	for _, c := range cases {
		err := checkGoMod(c.goMod, "go1.27.4", "go1.27.4")
		if rejected := errors.Is(err, errVMInputRejected); rejected != c.rejected {
			t.Errorf("%q: %v, want rejected %t", c.goMod, err, c.rejected)
		}
	}
	if err := checkGoMod("module m\ngo 1.99\n", "go1.27.4", "go1.27.4"); !errors.Is(err, errVerificationVMUnavailable) {
		t.Errorf("a newer valid go directive = %v, want the VM reported unavailable", err)
	}
	// The image has the Go the candidate needs, but the worker's own go, which reads go.mod to download, is older:
	// that is this machine's limit, not the candidate's mistake.
	if err := checkGoMod("module m\ngo 1.26\n", "go1.27.4", "go1.25.3"); !errors.Is(err, errVerificationVMUnavailable) ||
		errors.Is(err, errVMInputRejected) {
		t.Errorf("a directive newer than the worker's go = %v, want the VM reported unavailable", err)
	}
	if err := checkGoMod("module m\ngo 1.25\n", "go1.27.4", "go1.25.3"); err != nil {
		t.Errorf("a directive the worker's go supports = %v", err)
	}
}

// A proxy may relay the module origin's network error in a 404 body. The candidate chooses that origin, so the text
// must not make it the environment's fault: the worker's own probe finds the proxy and checksum database reachable.
func TestVerificationVMRelayedOriginNetworkErrorFailsTheCandidate(t *testing.T) {
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			io.WriteString(w, "proxy")
			return
		}
		http.Error(w, "not found: nonexistent.invalid/x@v1.0.0: unrecognized import path \"nonexistent.invalid/x\": "+
			"https fetch: Get \"https://nonexistent.invalid/x?go-get=1\": dial tcp: lookup nonexistent.invalid: no such host",
			http.StatusNotFound)
	}))
	t.Cleanup(relay.Close)
	previous := goModuleProxy
	goModuleProxy = relay.URL
	t.Cleanup(func() { goModuleProxy = previous })
	fixture := newVMFixture(t, verificationRunID, map[string]string{
		"go.mod": "module probe\n\ngo 1.22\n\nrequire nonexistent.invalid/x v1.0.0\n"})
	status, err := fixture.verify(context.Background(), 2*time.Minute, []string{"true"})
	events := strings.Join(fixture.events, "\n")
	if err != nil || status != workerapi.VerificationFailed || !strings.Contains(events, "no such host") {
		t.Fatalf("verification = %q, %v; want the candidate failed with the relayed error: %s", status, err, events)
	}
	fixture.requireGuestGone(t)
}

// When the worker itself cannot reach the module source, the failure is the environment's.
func TestVerificationVMUnreachableProxyIsAWorkerError(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()
	previous := goModuleProxy
	goModuleProxy = url
	t.Cleanup(func() { goModuleProxy = previous })
	fixture := newVMFixture(t, verificationRunID, map[string]string{
		"go.mod": "module probe\n\ngo 1.22\n\nrequire golang.org/x/text v0.14.0\n"})
	status, err := fixture.verify(context.Background(), 2*time.Minute, []string{"true"})
	if err == nil || status != "" {
		t.Fatalf("verification = %q, %v; want a worker error: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	fixture.requireGuestGone(t)
}

// #871: a proxy outage that has recovered by the time the worker probes it is retried once instead of failing the
// candidate. The relay answers the first module request with 502 and then forwards to the real proxy.
func TestVerificationVMRecoveredProxyOutageIsRetriedNotBlamedOnTheCandidate(t *testing.T) {
	var moduleRequests atomic.Int32
	upstream := goModuleProxy
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			io.WriteString(w, "proxy")
			return
		}
		if moduleRequests.Add(1) == 1 {
			http.Error(w, "upstream outage", http.StatusBadGateway)
			return
		}
		response, err := http.Get(strings.TrimSuffix(upstream, "/") + r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		w.WriteHeader(response.StatusCode)
		io.Copy(w, response.Body)
	}))
	t.Cleanup(relay.Close)
	previous := goModuleProxy
	goModuleProxy = relay.URL
	t.Cleanup(func() { goModuleProxy = previous })
	fixture := newVMFixture(t, verificationRunID, map[string]string{
		"go.mod": "module probe\n\ngo 1.22\n\nrequire golang.org/x/text v0.14.0\n",
		"go.sum": "golang.org/x/text v0.14.0 h1:ScX5w1eTa3QqT8oi6+ziP7dTV1S2+ALU0bI+0zXKWiQ=\n" +
			"golang.org/x/text v0.14.0/go.mod h1:18ZOQIKpY8NJVqYksKHtTdi31H5itFRjB5/qKTNYzSU=\n",
		"probe_test.go": "package probe\n\nimport (\n\t\"testing\"\n\n\t_ \"golang.org/x/text/language\"\n)\n\nfunc TestModule(t *testing.T) {}\n"})
	status, err := fixture.verify(context.Background(), 3*time.Minute, []string{"go", "test", "-count=1", "."})
	if err != nil || status != workerapi.VerificationPassed || moduleRequests.Load() < 2 {
		t.Fatalf("verification = %q, %v after %d module requests: %s", status, err, moduleRequests.Load(),
			strings.Join(fixture.events, "\n"))
	}
	fixture.requireGuestGone(t)
}

// #870: every module of the candidate is prepared, skipping the trees the go command never builds.
func TestGoModuleFilesFindsNestedModulesAndSkipsIgnoredTrees(t *testing.T) {
	modules, files := goModuleFiles([]string{"go.mod", "go.sum", "go.work", "main.go", "tools/go.mod", "tools/go.sum",
		"services/api/go.mod", "a/../../../go.mod", "/abs/go.mod", "testdata/fixture/go.mod", "vendor/x/go.mod", ".github/go.mod", "_old/go.mod", ""})
	if want := []string{"", "tools", "services/api"}; !slices.Equal(modules, want) {
		t.Errorf("modules = %q, want %q", modules, want)
	}
	if want := []string{"go.mod", "go.sum", "tools/go.mod", "tools/go.sum", "services/api/go.mod"}; !slices.Equal(files, want) {
		t.Errorf("files = %q, want %q", files, want)
	}
}

// A nested module's dependencies reach the guest's offline cache, so a workspace that tests it passes.
func TestVerificationVMPreparesNestedModulesAndGoWork(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{
		"go.mod":       "module example.com/root\n\ngo 1.22\n",
		"go.work":      "go 1.22\n\nuse (\n\t.\n\t./tools\n)\n",
		"root.go":      "package root\n",
		"tools/go.mod": "module example.com/tools\n\ngo 1.22\n\nrequire golang.org/x/text v0.14.0\n",
		"tools/go.sum": "golang.org/x/text v0.14.0 h1:ScX5w1eTa3QqT8oi6+ziP7dTV1S2+ALU0bI+0zXKWiQ=\n" +
			"golang.org/x/text v0.14.0/go.mod h1:18ZOQIKpY8NJVqYksKHtTdi31H5itFRjB5/qKTNYzSU=\n",
		"tools/tools_test.go": "package tools\n\nimport (\n\t\"testing\"\n\n\t_ \"golang.org/x/text/language\"\n)\n\n" +
			"func TestTools(t *testing.T) {}\n"})
	status, err := fixture.verify(context.Background(), 3*time.Minute, []string{"go", "test", "-count=1", "./tools/..."})
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	fixture.requireGuestGone(t)
}
