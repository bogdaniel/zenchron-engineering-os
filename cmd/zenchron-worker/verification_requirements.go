package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// verificationRequirementsFile is the committed file in which a repository declares what its verify commands need
// (#873): {"requires": ["loopback_listener"]} for every group, or {"groups": {"integration": ["loopback_listener"]}}
// for the worker.json verify groups it names.
const verificationRequirementsFile = ".zenchron/verification.json"

// requirementLoopbackListener says verify commands open listeners on loopback, which needs a run-owned network that
// only the isolated VM provides (#862, #867).
const requirementLoopbackListener = workerapi.VerificationRequirementLoopbackListener

const maxVerificationRequirementsBytes = 4096

// verificationDeclaration is what a candidate declares: requirements of every verify group, and of named groups.
type verificationDeclaration struct {
	Requires []string            `json:"requires"`
	Groups   map[string][]string `json:"groups"`
}

// declaredVerification reads what the candidate commit declares, or nothing when it has no file.
// The file is candidate-controlled, so it may only raise isolation: it is read from the commit as a blob (never through
// a worktree path a symlink could redirect), and a malformed, oversized or unknown declaration is an error rather than
// ignored.
func declaredVerification(ctx context.Context, worktree, commit string) (verificationDeclaration, error) {
	listed, err := gitOutput(ctx, "-C", worktree, "ls-tree", "--name-only", commit, "--", verificationRequirementsFile)
	if err != nil {
		return verificationDeclaration{}, fmt.Errorf("look for %s: %w", verificationRequirementsFile, err)
	}
	if strings.TrimSpace(listed) == "" {
		return verificationDeclaration{}, nil
	}
	size, err := gitOutput(ctx, "-C", worktree, "cat-file", "-s", commit+":"+verificationRequirementsFile)
	if err != nil {
		return verificationDeclaration{}, fmt.Errorf("size %s: %w", verificationRequirementsFile, err)
	}
	// The size is checked before the blob is read, so a huge candidate file never reaches memory.
	if length, err := strconv.Atoi(strings.TrimSpace(size)); err != nil || length > maxVerificationRequirementsBytes {
		return verificationDeclaration{}, fmt.Errorf("%s is larger than %d bytes", verificationRequirementsFile, maxVerificationRequirementsBytes)
	}
	content, err := gitOutput(ctx, "-C", worktree, "cat-file", "blob", commit+":"+verificationRequirementsFile)
	if err != nil {
		return verificationDeclaration{}, fmt.Errorf("read %s: %w", verificationRequirementsFile, err)
	}
	var declared verificationDeclaration
	decoder := json.NewDecoder(bytes.NewReader([]byte(content)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&declared); err != nil {
		return verificationDeclaration{}, fmt.Errorf("%s is not valid: %w", verificationRequirementsFile, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return verificationDeclaration{}, fmt.Errorf("%s must contain one JSON object", verificationRequirementsFile)
	}
	for _, requirements := range append([][]string{declared.Requires}, slices.Collect(maps.Values(declared.Groups))...) {
		for _, requirement := range requirements {
			if requirement != requirementLoopbackListener {
				return verificationDeclaration{}, fmt.Errorf("%s declares the unknown requirement %q",
					verificationRequirementsFile, requirement)
			}
		}
	}
	declared.Requires = slices.Compact(slices.Sorted(slices.Values(declared.Requires)))
	return declared, nil
}
