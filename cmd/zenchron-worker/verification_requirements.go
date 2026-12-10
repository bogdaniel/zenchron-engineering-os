package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// verificationRequirementsFile is the committed file in which a repository declares what its verify commands need
// (#873), for example {"requires": ["loopback_listener"]}.
const verificationRequirementsFile = ".zenchron/verification.json"

// requirementLoopbackListener says verify commands open listeners on loopback, which needs a run-owned network that
// only the isolated VM provides (#862, #867).
const requirementLoopbackListener = "loopback_listener"

const maxVerificationRequirementsBytes = 4096

// declaredVerificationRequirements reads the requirements the candidate commit declares, or none when it has no file.
// The file is candidate-controlled, so it may only raise isolation: it is read from the commit as a blob (never through
// a worktree path a symlink could redirect), and a malformed, oversized or unknown declaration is an error rather than
// ignored.
func declaredVerificationRequirements(ctx context.Context, worktree, commit string) ([]string, error) {
	listed, err := gitOutput(ctx, "-C", worktree, "ls-tree", "--name-only", commit, "--", verificationRequirementsFile)
	if err != nil {
		return nil, fmt.Errorf("look for %s: %w", verificationRequirementsFile, err)
	}
	if strings.TrimSpace(listed) == "" {
		return nil, nil
	}
	size, err := gitOutput(ctx, "-C", worktree, "cat-file", "-s", commit+":"+verificationRequirementsFile)
	if err != nil {
		return nil, fmt.Errorf("size %s: %w", verificationRequirementsFile, err)
	}
	// The size is checked before the blob is read, so a huge candidate file never reaches memory.
	if length, err := strconv.Atoi(strings.TrimSpace(size)); err != nil || length > maxVerificationRequirementsBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", verificationRequirementsFile, maxVerificationRequirementsBytes)
	}
	content, err := gitOutput(ctx, "-C", worktree, "cat-file", "blob", commit+":"+verificationRequirementsFile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", verificationRequirementsFile, err)
	}
	var declared struct {
		Requires []string `json:"requires"`
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(content)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&declared); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", verificationRequirementsFile, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("%s must contain one JSON object", verificationRequirementsFile)
	}
	for _, requirement := range declared.Requires {
		if requirement != requirementLoopbackListener {
			return nil, fmt.Errorf("%s declares the unknown requirement %q", verificationRequirementsFile, requirement)
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(declared.Requires))), nil
}
