package chronwarden

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
)

// Identity is what a distributed chronwarden binary must be: built for this
// host from one accepted product tree, with this content digest.
type Identity struct {
	Target      string // GOOS/GOARCH, for example "darwin/arm64"
	ProductTree string // git rev-parse <commit>:products/chronwarden
	SHA256      string // lowercase hex digest of the file
}

// Each refusal names its cause so an operator can act on it.
var (
	ErrBinaryMissing      = errors.New("chronwarden binary is missing or not an executable regular file")
	ErrBinaryCorrupted    = errors.New("chronwarden binary digest does not match its release record")
	ErrBinaryIncompatible = errors.New("chronwarden binary is not compatible with this host")
	ErrBinaryUntrusted    = errors.New("chronwarden binary was not built from the expected product tree")
)

// VerifyBinary refuses a binary unless it is the one want describes. Call it
// before trusting a distributed binary; it runs the binary once, for its
// version handshake, only after the digest matched.
func VerifyBinary(ctx context.Context, path string, want Identity) error {
	if host := runtime.GOOS + "/" + runtime.GOARCH; want.Target != host {
		return fmt.Errorf("%w: built for %q, host is %q", ErrBinaryIncompatible, want.Target, host)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%w: %s (%v)", ErrBinaryMissing, path, err)
	}
	digest, err := fileDigest(path)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", ErrBinaryMissing, path, err)
	}
	if digest != want.SHA256 {
		return fmt.Errorf("%w: %s has sha256 %s, want %s", ErrBinaryCorrupted, path, digest, want.SHA256)
	}
	stdout, exitCode, stderr, err := run(ctx, path, []string{"version"}, nil)
	if err != nil {
		return fmt.Errorf("%w: %s version: %v", ErrBinaryIncompatible, path, err)
	}
	if exitCode != 0 {
		return fmt.Errorf("%w: %s version exited %d: %q", ErrBinaryIncompatible, path, exitCode, stderr)
	}
	if got := string(stdout); got != protocol+"\nproduct-tree "+want.ProductTree+"\nend\n" {
		if len(got) < len(protocol)+1 || got[:len(protocol)+1] != protocol+"\n" {
			return fmt.Errorf("%w: %s does not speak %s: %q", ErrBinaryIncompatible, path, protocol, got)
		}
		return fmt.Errorf("%w: %s reports %q, want product tree %s", ErrBinaryUntrusted, path, got, want.ProductTree)
	}
	return nil
}

func fileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
