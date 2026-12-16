package chronwarden

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const fixtureDir = "testdata/fixtures/protocol"

var (
	a = strings.Repeat("a", 40)
	b = strings.Repeat("b", 40)
	c = strings.Repeat("c", 40)
	d = strings.Repeat("d", 40)
	e = strings.Repeat("e", 40)
	f = strings.Repeat("f", 40)
	n = strings.Repeat("9", 40)
)

func standalone() Subject {
	return Subject{Request: "req-1", Repository: "123", Target: "main", Mode: "standalone", PullRequest: 142,
		Head: a, Base: b, MergeBase: n, Tree: c,
		ObservedRepository: "123", ObservedTarget: "main", ObservedHead: a, ObservedBase: b, ObservedMergeBase: n, ObservedTree: c}
}

// validFixtures are the shared fixtures the Go encoder can produce, keyed by name.
func validFixtures() map[string]Subject {
	delivery := standalone()
	delivery.Mode, delivery.PullRequest, delivery.Run, delivery.RunHead = "delivery", 0, "run-7", a
	falseProducer := delivery
	falseProducer.RunHead = d
	retro := standalone()
	retro.Mode, retro.PullRequest = "retrospective", 0
	stale, moved, wrongRepo, abbreviated, zero, retargeted := standalone(), standalone(), standalone(), standalone(), standalone(), standalone()
	retargeted.ObservedTarget = "release"
	stale.ObservedHead, moved.ObservedBase, wrongRepo.ObservedRepository = e, e, "124"
	abbreviated.Head, zero.PullRequest = "abc1234", 0
	staleMergeBase, staleTree := standalone(), standalone()
	staleMergeBase.ObservedMergeBase, staleTree.ObservedTree = f, f
	local := standalone()
	local.Repository, local.ObservedRepository, local.Mode, local.PullRequest = "local-"+a, "local-"+a, "local", 0
	return map[string]Subject{
		"standalone-accepted": standalone(), "delivery-accepted": delivery, "retrospective-not-approvable": retro,
		"stale-head": stale, "moved-base": moved, "wrong-repository": wrongRepo, "false-producer": falseProducer,
		"abbreviated-commit": abbreviated, "zero-pull-request": zero, "retargeted": retargeted,
		"stale-merge-base": staleMergeBase, "stale-tree": staleTree, "local-accepted": local,
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestEncodeProducesTheSharedFixtureRequests(t *testing.T) {
	for name, subject := range validFixtures() {
		got, err := subject.Encode()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := readFixture(t, name+".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nfixture\n%s", name, got, want)
		}
	}
}

func TestEncodeRefusesInjectedOrEmptyValues(t *testing.T) {
	for _, mutate := range []func(*Subject){
		func(s *Subject) { s.Head = a + "\nmode retrospective" },
		func(s *Subject) { s.Repository = "" },
		func(s *Subject) { s.Request = "req 1" },
		func(s *Subject) { s.Mode = "merge" },
		func(s *Subject) { s.Request = "-" },
		func(s *Subject) { s.Run, s.RunHead, s.Mode = "run\xc2\xa07", a, "delivery" },
		func(s *Subject) { s.Repository = strings.Repeat("r", 201) },
	} {
		subject := standalone()
		mutate(&subject)
		if _, err := subject.Encode(); err == nil {
			t.Errorf("encoded %+v", subject)
		}
	}
}

func TestEveryFixtureResponseParses(t *testing.T) {
	responses, err := filepath.Glob(filepath.Join(fixtureDir, "*.response"))
	if err != nil {
		t.Fatal(err)
	}
	if len(responses) < 23 {
		t.Fatalf("found %d fixture responses", len(responses))
	}
	for _, path := range responses {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseResponse(data, "req-1"); err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
		}
	}
	got, _ := ParseResponse(readFixture(t, "retrospective-not-approvable.response"), "req-1")
	if got != (Result{Status: "accepted", Approvable: false}) {
		t.Errorf("retrospective: %+v", got)
	}
	got, _ = ParseResponse(readFixture(t, "stale-head.response"), "req-1")
	if got != (Result{Status: "rejected", Code: "stale"}) {
		t.Errorf("stale: %+v", got)
	}
}

func TestParseResponseFailsClosed(t *testing.T) {
	ok := "chronwarden/1\nrequest req-1\nstatus accepted\napprovable yes\nend\n"
	for name, data := range map[string]string{
		"other request":         strings.Replace(ok, "req-1", "req-2", 1),
		"other request's error": "chronwarden/1\nrequest req-2\nstatus error\ncode malformed\nend\n",
		"bare status":           strings.Replace(ok, "status accepted", "accepted", 1),
		"non-ascii code":        "chronwarden/1\nrequest req-1\nstatus error\ncode \xff\xfe\nend\n",
		"unvalidated accept":    strings.Replace(ok, "req-1", "-", 1),
		"newer version":         strings.Replace(ok, "/1", "/2", 1),
		"no end":                strings.Replace(ok, "end\n", "", 1),
		"trailing":              ok + "x\n",
		"extra field":           strings.Replace(ok, "end", "code x\nend", 1),
		"unknown status":        strings.Replace(ok, "accepted", "approved", 1),
		"approvable maybe":      strings.Replace(ok, "yes", "maybe", 1),
		"rejected without code": "chronwarden/1\nrequest req-1\nstatus rejected\nend\n",
	} {
		if result, err := ParseResponse([]byte(data), "req-1"); err == nil {
			t.Errorf("%s: parsed %+v", name, result)
		}
	}
}

func TestOutputBufferStaysBoundedWhenCopiedInto(t *testing.T) {
	buffer := &limitedBuffer{limit: maxResponseBytes}
	// exec copies child output with io.Copy, which prefers ReadFrom when present.
	if _, err := io.Copy(buffer, strings.NewReader(strings.Repeat("x", 1<<20))); err != nil {
		t.Fatal(err)
	}
	if got := len(buffer.Bytes()); got != maxResponseBytes {
		t.Fatalf("kept %d bytes, limit %d", got, maxResponseBytes)
	}
}

// The helper process stands in for the chronwarden binary (the subprocess
// boundary is faked, AGENTS.md §6b). TestRealBinary covers the real one.
// The copy reads its behavior from files next to it: the host gives the child
// an empty environment.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == fakeCoreName {
		os.Exit(fake(filepath.Dir(os.Args[0])))
	}
	os.Exit(m.Run())
}

func fake(dir string) int {
	read := func(name, fallback string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return fallback
		}
		return string(data)
	}
	behavior := read("handshake", "version")
	if len(os.Args) < 2 || os.Args[1] != "version" {
		behavior = read("behavior", "")
		// Lets a test prove a request never reached the core.
		_ = os.WriteFile(filepath.Join(dir, "ran"), nil, 0o600)
	}
	accepted := "chronwarden/1\nrequest req-1\nstatus accepted\napprovable yes\nend\n"
	switch behavior {
	case "accepted":
		fmt.Print(accepted)
		return 0
	case "wrong-exit":
		fmt.Print(accepted)
		return 1
	case "version":
		fmt.Print("chronwarden/1\nproduct-tree " + fakeTree + "\nend\n")
		return 0
	case "version-unknown":
		fmt.Print("chronwarden/1\nproduct-tree unknown\nend\n")
		return 0
	case "version-garbled":
		fmt.Print("chronwarden/1\nrequest req-1\nstatus accepted\nend\n")
		return 0
	case "version-slow":
		time.Sleep(30 * time.Second)
		return 0
	case "version-v2":
		fmt.Print("chronwarden/2\nproduct-tree " + fakeTree + "\nend\n")
		return 0
	case "echo":
		// Prints a response the test wrote, after reading the whole request like the core does.
		_, _ = io.Copy(io.Discard, os.Stdin)
		data, err := os.ReadFile(filepath.Join(dir, "output"))
		if err != nil {
			return 6
		}
		code, _ := strconv.Atoi(read("exit", "0"))
		_, _ = os.Stdout.Write(data)
		return code
	case "env":
		_ = os.WriteFile(filepath.Join(dir, "env"), []byte(strings.Join(os.Environ(), "\n")), 0o600)
		fmt.Print(accepted)
		return 0
	case "crash":
		fmt.Fprint(os.Stderr, "boom")
		return 3
	case "flood":
		fmt.Print(strings.Repeat("x", 1<<20))
		return 0
	case "hang":
		// A grandchild in the same process group must die with the core.
		grandchild, err := os.StartProcess("/bin/sleep", []string{"sleep", "30"}, &os.ProcAttr{})
		if err != nil {
			return 4
		}
		_ = os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(grandchild.Pid)), 0o600)
		time.Sleep(30 * time.Second)
	}
	return 5
}

// runFake opens a fake core with the given behavior, checks a subject with it and returns the core's directory.
func runFake(t *testing.T, behavior string, timeout time.Duration) (string, Result, error) {
	t.Helper()
	path, binary := openFake(t)
	setFake(t, path, "behavior", behavior)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	result, err := CheckSubject(ctx, binary, standalone())
	return filepath.Dir(path), result, err
}

func TestCheckSubjectAcceptsAConsistentResponse(t *testing.T) {
	_, result, err := runFake(t, "accepted", 5*time.Second)
	if err != nil || result != (Result{Status: "accepted", Approvable: true}) {
		t.Fatalf("%+v, %v", result, err)
	}
}

// The core reads no environment, so the host passes none: no token or DYLD_ variable reaches it.
func TestTheCoreGetsAnEmptyEnvironment(t *testing.T) {
	t.Setenv("CHRONWARDEN_HOST_SECRET", "leak")
	dir, _, err := runFake(t, "env", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	seen, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(seen), "CHRONWARDEN_HOST_SECRET") || len(seen) != 0 {
		t.Fatalf("the core saw environment %q", seen)
	}
}

func TestCheckSubjectFailsClosedOnBadProcesses(t *testing.T) {
	for _, behavior := range []string{"wrong-exit", "crash", "flood"} {
		if _, result, err := runFake(t, behavior, 5*time.Second); err == nil {
			t.Errorf("%s: accepted %+v", behavior, result)
		}
	}
}

func TestCheckSubjectKillsTheProcessGroupOnTimeout(t *testing.T) {
	started := time.Now()
	dir, _, err := runFake(t, "hang", 500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("returned after %v", elapsed)
	}
	data, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(string(data))
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d survived", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
