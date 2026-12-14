package chronwarden

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

var fakeTree = "0123456789abcdef0123456789abcdef01234567"

// fakeIdentity describes the test binary itself, which stands in for chronwarden (§6b).
func fakeIdentity(t *testing.T) Identity {
	t.Helper()
	digest, err := fileDigest(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return Identity{Target: runtime.GOOS + "/" + runtime.GOARCH, ProductTree: fakeTree, SHA256: digest}
}

func verify(t *testing.T, behavior, path string, want Identity) error {
	t.Helper()
	t.Setenv("CHRONWARDEN_FAKE", behavior)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return VerifyBinary(ctx, path, want)
}

func TestVerifyBinaryAcceptsTheRecordedBinary(t *testing.T) {
	if err := verify(t, "version", os.Args[0], fakeIdentity(t)); err != nil {
		t.Fatal(err)
	}
}

// Every refusal fails closed and names its cause.
func TestVerifyBinaryRefusesEachMismatch(t *testing.T) {
	dir := t.TempDir()
	notExecutable := filepath.Join(dir, "plain")
	if err := os.WriteFile(notExecutable, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(os.Args[0], link); err != nil {
		t.Fatal(err)
	}
	truncated := filepath.Join(dir, "truncated")
	if err := os.WriteFile(truncated, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	good := fakeIdentity(t)
	otherTarget, otherTree, otherDigest := good, good, good
	otherTarget.Target = "linux/riscv64"
	otherTree.ProductTree = "fedcba9876543210fedcba9876543210fedcba98"
	unknownRecord, shortDigest := good, good
	unknownRecord.ProductTree = "unknown"
	shortDigest.SHA256 = good.SHA256[:10]
	otherDigest.SHA256 = map[bool]string{true: "1", false: "0"}[good.SHA256[0] == '0'] + good.SHA256[1:]
	for name, test := range map[string]struct {
		behavior, path string
		want           Identity
		cause          error
	}{
		"missing":           {"version", filepath.Join(dir, "absent"), good, ErrBinaryMissing},
		"not executable":    {"version", notExecutable, good, ErrBinaryMissing},
		"symlink":           {"version", link, good, ErrBinaryMissing},
		"truncated":         {"version", truncated, good, ErrBinaryCorrupted},
		"digest mismatch":   {"version", os.Args[0], otherDigest, ErrBinaryCorrupted},
		"wrong target":      {"version", os.Args[0], otherTarget, ErrBinaryIncompatible},
		"other protocol":    {"version-v2", os.Args[0], good, ErrBinaryIncompatible},
		"handshake fails":   {"crash", os.Args[0], good, ErrBinaryIncompatible},
		"source build":      {"version-unknown", os.Args[0], good, ErrBinaryUntrusted},
		"garbled handshake": {"version-garbled", os.Args[0], good, ErrBinaryIncompatible},
		"unknown in record": {"version-unknown", os.Args[0], unknownRecord, ErrBinaryUntrusted},
		"malformed digest":  {"version", os.Args[0], shortDigest, ErrBinaryUntrusted},
		"another tree":      {"version", os.Args[0], otherTree, ErrBinaryUntrusted},
	} {
		if err := verify(t, test.behavior, test.path, test.want); !errors.Is(err, test.cause) {
			t.Errorf("%s: err = %v, want %v", name, err, test.cause)
		}
	}
}

// A timeout is reported as a timeout, not as a verdict that the binary is incompatible.
func TestVerifyBinaryKeepsCancellationDistinct(t *testing.T) {
	t.Setenv("CHRONWARDEN_FAKE", "version-slow")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := VerifyBinary(ctx, os.Args[0], fakeIdentity(t))
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrBinaryIncompatible) {
		t.Fatalf("err = %v", err)
	}
}
