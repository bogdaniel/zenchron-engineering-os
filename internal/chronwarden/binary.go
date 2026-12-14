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
	"strings"
)

// Identity is what a distributed chronwarden binary must be: built for this
// host from one accepted product tree, with this content digest.
type Identity struct {
	Target      string // GOOS/GOARCH, for example "darwin/arm64"
	ProductTree string // git rev-parse <commit>^{tree} in the chronwarden repository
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
	// A malformed record could otherwise match a source build reporting "unknown".
	if !isHex(want.ProductTree, 40) || !isHex(want.SHA256, 64) {
		return fmt.Errorf("%w: invalid release record %+v", ErrBinaryUntrusted, want)
	}
	if host := runtime.GOOS + "/" + runtime.GOARCH; want.Target != host {
		return fmt.Errorf("%w: built for %q, host is %q", ErrBinaryIncompatible, want.Target, host)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBinaryMissing, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o100 == 0 {
		return fmt.Errorf("%w: %s is %s", ErrBinaryMissing, path, info.Mode())
	}
	digest, err := fileDigest(path)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", ErrBinaryMissing, path, err)
	}
	if digest != want.SHA256 {
		return fmt.Errorf("%w: %s has sha256 %s, want %s", ErrBinaryCorrupted, path, digest, want.SHA256)
	}
	stdout, exitCode, stderr, err := run(ctx, path, []string{"version"}, nil)
	if ctx.Err() != nil {
		return err // cancelled or timed out: not a verdict on the binary
	}
	if err != nil {
		return fmt.Errorf("%w: %s version: %w", ErrBinaryIncompatible, path, err)
	}
	if exitCode != 0 {
		return fmt.Errorf("%w: %s version exited %d: %q", ErrBinaryIncompatible, path, exitCode, stderr)
	}
	lines := strings.Split(string(stdout), "\n")
	tree, isTreeLine := "", len(lines) == 4
	if isTreeLine {
		tree, isTreeLine = strings.CutPrefix(lines[1], "product-tree ")
	}
	if !isTreeLine || lines[0] != protocol || lines[2] != "end" || lines[3] != "" {
		return fmt.Errorf("%w: %s does not speak %s: %q", ErrBinaryIncompatible, path, protocol, stdout)
	}
	if tree != want.ProductTree {
		return fmt.Errorf("%w: %s reports product tree %q, want %s", ErrBinaryUntrusted, path, tree, want.ProductTree)
	}
	return nil
}

func isHex(value string, length int) bool {
	return len(value) == length && strings.Trim(value, "0123456789abcdef") == ""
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
