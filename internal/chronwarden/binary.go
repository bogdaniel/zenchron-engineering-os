package chronwarden

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// Identity is what a distributed chronwarden binary must be: built for this
// host from one accepted product tree, with this content digest.
type Identity struct {
	Target      string // Rust target triple from the signed release manifest.
	ProductTree string // git rev-parse <commit>^{tree} in the chronwarden repository
	SHA256      string // lowercase hex digest of the file
}

// Each refusal names its cause so an operator can act on it.
var (
	ErrBinaryMissing      = errors.New("chronwarden binary is missing or not an executable regular file")
	ErrBinaryCorrupted    = errors.New("chronwarden binary digest does not match its release record")
	ErrBinaryIncompatible = errors.New("chronwarden binary is not compatible with this host")
	ErrBinaryUntrusted    = errors.New("chronwarden binary was not built from the expected product tree")
	ErrBinaryUnprotected  = errors.New("chronwarden binary or a directory above it is writable by another user")
)

const (
	// maxBinaryBytes bounds what verification reads; a release binary is a few MiB.
	maxBinaryBytes = 64 << 20
	// digestChunk is how much is hashed between cancellation checks.
	digestChunk = 1 << 20
)

// Binary is a chronwarden executable whose identity Open established.
// CheckSubject and Decide re-verify it before every run, so a file replaced,
// exposed or re-linked after Open is refused, not executed.
type Binary struct {
	path string
	want Identity
}

// Open refuses a binary unless it is the one want describes and only its
// owner (or root, for directories) can change it or any directory above it.
// It runs the binary once for its version handshake, which checks
// consistency only: the digest, not the self-reported tree, authenticates.
func Open(ctx context.Context, path string, want Identity) (*Binary, error) {
	// A malformed record could otherwise match a source build reporting "unknown".
	if !isHex(want.ProductTree, 40) || !isHex(want.SHA256, 64) {
		return nil, fmt.Errorf("%w: invalid release record %+v", ErrBinaryUntrusted, want)
	}
	host, supported := rustTargetForHost(runtime.GOOS, runtime.GOARCH)
	if !supported || want.Target != host {
		return nil, fmt.Errorf("%w: built for %q, host target is %q", ErrBinaryIncompatible, want.Target, host)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%w: %q is not a clean absolute path", ErrBinaryMissing, path)
	}
	binary := &Binary{path: path, want: want}
	// Verified here as well as in run, so a refusal keeps its own cause.
	if err := binary.verify(ctx); err != nil {
		return nil, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"version"}, nil)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err // cancelled or timed out, by the caller or run's default: not a verdict on the binary
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s version: %w", ErrBinaryIncompatible, path, err)
	}
	if exitCode != 0 {
		return nil, fmt.Errorf("%w: %s version exited %d: %q", ErrBinaryIncompatible, path, exitCode, stderr)
	}
	lines := strings.Split(string(stdout), "\n")
	tree, isTreeLine := "", len(lines) == 4
	if isTreeLine {
		tree, isTreeLine = strings.CutPrefix(lines[1], "product-tree ")
	}
	if !isTreeLine || lines[0] != protocol || lines[2] != "end" || lines[3] != "" {
		return nil, fmt.Errorf("%w: %s does not speak %s: %q", ErrBinaryIncompatible, path, protocol, stdout)
	}
	if tree != want.ProductTree {
		return nil, fmt.Errorf("%w: %s reports product tree %q, want %s", ErrBinaryUntrusted, path, tree, want.ProductTree)
	}
	return binary, nil
}

func rustTargetForHost(goos, goarch string) (string, bool) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "aarch64-apple-darwin", true
	case "linux/amd64":
		return "x86_64-unknown-linux-gnu", true
	default:
		return "", false
	}
}

// verify checks, immediately before an exec, that the path still names a
// protected regular file with the recorded digest. It hashes the descriptor it
// checked, then requires the path to resolve to that same file.
//
// ponytail: exec is by path, so a same-uid process can still swap the file
// between the final dev/inode check and execve (darwin has no fexecve, and
// os/exec cannot exec a descriptor). Other users and symlink swaps are shut
// out; a same-uid attacker already controls the host and its release record.
// Upgrade: execveat(AT_EMPTY_PATH) on linux if same-uid enters the threat model.
func (binary *Binary) verify(ctx context.Context) error {
	path := binary.path
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBinaryMissing, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBinaryMissing, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o100 == 0 {
		return fmt.Errorf("%w: %s is %s", ErrBinaryMissing, path, info.Mode())
	}
	if !ownedBy(info, false) {
		return fmt.Errorf("%w: %s (%s, owner %d)", ErrBinaryUnprotected, path, info.Mode(), owner(info))
	}
	if info.Size() > maxBinaryBytes {
		return fmt.Errorf("%w: %s is %d bytes, more than %d", ErrBinaryCorrupted, path, info.Size(), maxBinaryBytes)
	}
	digest, err := fileDigest(ctx, file)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("chronwarden: verifying %s stopped: %w", path, ctxErr)
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrBinaryCorrupted, path, err)
	}
	if digest != binary.want.SHA256 {
		return fmt.Errorf("%w: %s has sha256 %s, want %s", ErrBinaryCorrupted, path, digest, binary.want.SHA256)
	}
	if err := checkAncestors(path); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		return fmt.Errorf("%w: %s changed during verification", ErrBinaryCorrupted, path)
	}
	return nil
}

// checkAncestors requires every directory from the file's parent to / to be a
// real directory (not a symlink) that only its owner, this user or root, can
// write. There is no exception for sticky world-writable directories like /tmp.
func checkAncestors(path string) error {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrBinaryMissing, err)
		}
		if !info.IsDir() || !ownedBy(info, true) {
			return fmt.Errorf("%w: directory %s (%s, owner %d)", ErrBinaryUnprotected, dir, info.Mode(), owner(info))
		}
		if dir == "/" {
			return nil
		}
	}
}

// ownedBy reports whether only the current user (or root, when allowed) can write info's file.
func ownedBy(info fs.FileInfo, rootAllowed bool) bool {
	uid := owner(info)
	isOwner := uid == uint32(os.Getuid()) || rootAllowed && uid == 0
	return isOwner && info.Mode().Perm()&0o022 == 0
}

func owner(info fs.FileInfo) uint32 {
	return info.Sys().(*syscall.Stat_t).Uid
}

func isHex(value string, length int) bool {
	return len(value) == length && strings.Trim(value, "0123456789abcdef") == ""
}

// fileDigest hashes at most maxBinaryBytes, checking ctx between chunks, and
// refuses longer input rather than hashing a prefix.
func fileDigest(ctx context.Context, file io.Reader) (string, error) {
	hash := sha256.New()
	limited := io.LimitReader(file, maxBinaryBytes+1)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		copied, err := io.CopyN(hash, limited, digestChunk)
		total += copied
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if total > maxBinaryBytes {
		return "", fmt.Errorf("more than %d bytes", maxBinaryBytes)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
