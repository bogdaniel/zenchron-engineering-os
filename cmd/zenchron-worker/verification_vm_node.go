package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// checkCandidateNodeEngines compares the candidate's root package.json engines.node with the image's Node (#870), so a
// candidate that needs another Node is reported as the environment's limit instead of as its own test failure.
// ponytail: root package.json only; check workspace packages too if monorepos need it.
func checkCandidateNodeEngines(ctx context.Context, gitDir, commit string, vm *verificationVM) error {
	manifest, err := gitOutput(ctx, "--git-dir="+gitDir, "show", commit+":package.json")
	if err != nil {
		// No package.json at the root: nothing to check.
		return nil
	}
	imageNode, err := os.ReadFile(filepath.Join(vm.Image, "node-version"))
	if err != nil {
		// Images before version 4 do not record their Node; the requirement is unknown, never assumed satisfied.
		return nil
	}
	return checkNodeEngines(manifest, strings.TrimSpace(string(imageNode)))
}

// checkNodeEngines applies npm's range semantics to engines.node. An absent or empty range is no requirement, as in
// npm. A malformed package.json or range is left to the guest's own npm, which reports it as the candidate's error.
func checkNodeEngines(packageJSON, imageNode string) error {
	var manifest struct {
		Engines struct {
			Node string `json:"node"`
		} `json:"engines"`
	}
	if json.Unmarshal([]byte(packageJSON), &manifest) != nil || strings.TrimSpace(manifest.Engines.Node) == "" {
		return nil
	}
	required, err := semver.NewConstraint(manifest.Engines.Node)
	if err != nil {
		return nil
	}
	version, err := semver.NewVersion(imageNode)
	if err != nil {
		return fmt.Errorf("%w: the image's node-version %q is not a version", errVerificationVMUnavailable, imageNode)
	}
	if !required.Check(version) {
		return fmt.Errorf("%w: the candidate needs node %s and the image has %s", errVerificationVMUnavailable,
			manifest.Engines.Node, imageNode)
	}
	return nil
}
