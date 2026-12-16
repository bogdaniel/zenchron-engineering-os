package chronwarden

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

var fakeTree = "0123456789abcdef0123456789abcdef01234567"

// fakeCoreName is the file name under which the test binary acts as the chronwarden core (§6b).
const fakeCoreName = "chronwarden"

// installFake copies the test binary into a private directory under the
// package directory and returns its path. t.TempDir can sit under a sticky,
// world-writable /tmp, which Open refuses.
func installFake(t *testing.T) string {
	t.Helper()
	parent, err := filepath.Abs(".")
	if err == nil {
		parent, err = filepath.EvalSymlinks(parent)
	}
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(parent, ".fake-core-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, fakeCoreName)
	source, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o500)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(target, source); err != nil {
		t.Fatal(err)
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// identityOf describes the file at path as a release record would.
func identityOf(t *testing.T, path string) Identity {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	digest, err := fileDigest(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	return Identity{Target: currentRustTarget(t), ProductTree: fakeTree, SHA256: digest}
}

func currentRustTarget(t *testing.T) string {
	t.Helper()
	target, ok := rustTargetForHost(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skipf("no Chronwarden release target for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return target
}

// setFake writes one of the files the fake core reads its behavior from.
func setFake(t *testing.T, binary string, name, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(filepath.Dir(binary), name), []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

// openFake installs the fake core and opens it; its directory holds the behavior files.
func openFake(t *testing.T) (string, *Binary) {
	t.Helper()
	path := installFake(t)
	binary, err := open(t, path, identityOf(t, path))
	if err != nil {
		t.Fatal(err)
	}
	return path, binary
}

func open(t *testing.T, path string, want Identity) (*Binary, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return Open(ctx, path, want)
}

func ran(path string) bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(path), "ran"))
	return err == nil
}

func TestOpenAcceptsTheRecordedBinary(t *testing.T) {
	openFake(t)
}

func TestRustTargetMatchesTheReleaseManifestMatrix(t *testing.T) {
	for _, target := range []struct{ goos, goarch, want string }{
		{"darwin", "arm64", "aarch64-apple-darwin"},
		{"linux", "amd64", "x86_64-unknown-linux-gnu"},
	} {
		got, ok := rustTargetForHost(target.goos, target.goarch)
		if !ok || got != target.want {
			t.Errorf("rustTargetForHost(%s/%s) = %q, %t; want %q", target.goos, target.goarch, got, ok, target.want)
		}
	}
	if _, ok := rustTargetForHost("linux", "riscv64"); ok {
		t.Fatal("unsupported host was accepted")
	}
}

// Every refusal fails closed and names its cause.
func TestOpenRefusesEachMismatch(t *testing.T) {
	type refusal struct {
		handshake, path string
		want            Identity
		cause           error
	}
	fake := installFake(t)
	dir := filepath.Dir(fake)
	good := identityOf(t, fake)
	write := func(name string, data []byte, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(fake, link); err != nil {
		t.Fatal(err)
	}
	linkedDir := filepath.Join(dir, "linked-dir")
	if err := os.Symlink(dir, linkedDir); err != nil {
		t.Fatal(err)
	}
	exposed := write("exposed", []byte("#!/bin/sh\n"), 0o720)
	if err := os.Chmod(exposed, 0o720); err != nil { // umask may have dropped the group bit
		t.Fatal(err)
	}
	oversized := write("oversized", nil, 0o700)
	if err := os.Truncate(oversized, maxBinaryBytes+1); err != nil {
		t.Fatal(err)
	}
	// A root-owned regular file; /usr/bin/true is a symlink on some Linux runners, which O_NOFOLLOW refuses first.
	rootOwned, err := filepath.EvalSymlinks("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	otherTarget, otherTree, otherDigest := good, good, good
	if good.Target == "aarch64-apple-darwin" {
		otherTarget.Target = "x86_64-unknown-linux-gnu"
	} else {
		otherTarget.Target = "aarch64-apple-darwin"
	}
	otherTree.ProductTree = "fedcba9876543210fedcba9876543210fedcba98"
	unknownRecord, shortDigest := good, good
	unknownRecord.ProductTree = "unknown"
	shortDigest.SHA256 = good.SHA256[:10]
	otherDigest.SHA256 = map[bool]string{true: "1", false: "0"}[good.SHA256[0] == '0'] + good.SHA256[1:]
	for name, test := range map[string]refusal{
		"missing":             {"version", filepath.Join(dir, "absent"), good, ErrBinaryMissing},
		"relative path":       {"version", fakeCoreName, good, ErrBinaryMissing},
		"not executable":      {"version", write("plain", []byte("x"), 0o600), good, ErrBinaryMissing},
		"symlinked file":      {"version", link, good, ErrBinaryMissing},
		"symlinked ancestor":  {"version", filepath.Join(linkedDir, fakeCoreName), good, ErrBinaryUnprotected},
		"group-writable file": {"version", exposed, good, ErrBinaryUnprotected},
		"another owner":       {"version", rootOwned, good, ErrBinaryUnprotected},
		"oversized":           {"version", oversized, good, ErrBinaryCorrupted},
		"truncated":           {"version", write("truncated", []byte("#!/bin/sh\n"), 0o700), good, ErrBinaryCorrupted},
		"digest mismatch":     {"version", fake, otherDigest, ErrBinaryCorrupted},
		"wrong target":        {"version", fake, otherTarget, ErrBinaryIncompatible},
		"other protocol":      {"version-v2", fake, good, ErrBinaryIncompatible},
		"handshake fails":     {"crash", fake, good, ErrBinaryIncompatible},
		"source build":        {"version-unknown", fake, good, ErrBinaryUntrusted},
		"garbled handshake":   {"version-garbled", fake, good, ErrBinaryIncompatible},
		"unknown in record":   {"version-unknown", fake, unknownRecord, ErrBinaryUntrusted},
		"malformed digest":    {"version", fake, shortDigest, ErrBinaryUntrusted},
		"another tree":        {"version", fake, otherTree, ErrBinaryUntrusted},
	} {
		setFake(t, fake, "handshake", test.handshake)
		if _, err := open(t, test.path, test.want); !errors.Is(err, test.cause) {
			t.Errorf("%s: err = %v, want %v", name, err, test.cause)
		}
	}
}

func TestOpenRefusesAGroupWritableParent(t *testing.T) {
	fake := installFake(t)
	if err := os.Chmod(filepath.Dir(fake), 0o770); err != nil {
		t.Fatal(err)
	}
	if _, err := open(t, fake, identityOf(t, fake)); !errors.Is(err, ErrBinaryUnprotected) {
		t.Fatalf("err = %v", err)
	}
}

// Open's verification binds every later run: a binary changed after Open is
// refused before it executes.
func TestEveryRunReverifiesTheOpenedBinary(t *testing.T) {
	for name, test := range map[string]struct {
		change func(t *testing.T, path string)
		cause  error
	}{
		"replaced": {func(t *testing.T, path string) {
			marker := filepath.Join(filepath.Dir(path), "ran")
			replacement := path + ".new"
			if err := os.WriteFile(replacement, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o500); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, path); err != nil {
				t.Fatal(err)
			}
		}, ErrBinaryCorrupted},
		"swapped for a symlink": {func(t *testing.T, path string) {
			moved := path + ".moved"
			if err := os.Rename(path, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, path); err != nil {
				t.Fatal(err)
			}
		}, ErrBinaryMissing},
		"parent exposed": {func(t *testing.T, path string) {
			if err := os.Chmod(filepath.Dir(path), 0o770); err != nil {
				t.Fatal(err)
			}
		}, ErrBinaryUnprotected},
		"made group-writable": {func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o720); err != nil {
				t.Fatal(err)
			}
		}, ErrBinaryUnprotected},
	} {
		path, binary := openFake(t)
		setFake(t, path, "behavior", "accepted")
		test.change(t, path)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, checkErr := CheckSubject(ctx, binary, standalone())
		_, decideErr := Decide(ctx, binary, review(nil, nil))
		cancel()
		if !errors.Is(checkErr, test.cause) || !errors.Is(decideErr, test.cause) {
			t.Errorf("%s: CheckSubject %v, Decide %v, want %v", name, checkErr, decideErr, test.cause)
		}
		if ran(path) {
			t.Errorf("%s: the changed binary ran", name)
		}
	}
}

func TestRunWithoutOpenFailsClosed(t *testing.T) {
	if _, err := CheckSubject(context.Background(), nil, standalone()); err == nil {
		t.Fatal("ran a nil binary")
	}
}

// A timeout is reported as a timeout, not as a verdict that the binary is incompatible.
func TestOpenKeepsCancellationDistinct(t *testing.T) {
	fake := installFake(t)
	setFake(t, fake, "handshake", "version-slow")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := func() error { _, err := Open(ctx, fake, identityOf(t, fake)); return err }()
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrBinaryIncompatible) {
		t.Fatalf("err = %v", err)
	}
	cancelled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	_, err = Open(cancelled, fake, identityOf(t, fake))
	for _, verdict := range []error{ErrBinaryMissing, ErrBinaryCorrupted, ErrBinaryIncompatible, ErrBinaryUntrusted,
		ErrBinaryUnprotected} {
		if errors.Is(err, verdict) {
			t.Fatalf("cancelled Open returned verdict %v", err)
		}
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Open: err = %v", err)
	}
}

// The default deadline run applies to a caller's context without one is a
// timeout too, not a verdict on the binary. This waits out defaultTimeout.
func TestOpenKeepsTheDefaultTimeoutDistinct(t *testing.T) {
	fake := installFake(t)
	setFake(t, fake, "handshake", "version-slow")
	_, err := Open(context.Background(), fake, identityOf(t, fake))
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrBinaryIncompatible) {
		t.Fatalf("err = %v", err)
	}
}

func TestFileDigestIsBoundedAndCancellable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sparse")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, maxBinaryBytes+1); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if digest, err := fileDigest(context.Background(), file); err == nil {
		t.Fatalf("hashed %d bytes as %s", maxBinaryBytes+1, digest)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if digest, err := fileDigest(ctx, file); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled digest = %q, %v", digest, err)
	}
}
