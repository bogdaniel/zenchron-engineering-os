package main

import (
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// verifyGroup is a named part of a repository's verify commands with its own requirements (#873). The operator
// defines groups in worker.json; a repository's committed declaration may only move a group up to the VM.
type verifyGroup struct {
	Name     string     `json:"name"`
	Commands [][]string `json:"commands"`
	Requires []string   `json:"requires"`
}

// requirementGuestToolchain is only for worker.json groups; a repository's own declaration cannot set it.
const requirementGuestToolchain = workerapi.VerificationRequirementGuestToolchain

var verifyGroupNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func (group verifyGroup) problem() string {
	switch {
	case !verifyGroupNamePattern.MatchString(group.Name):
		return fmt.Sprintf("verify group name %q must be 1 to 40 lowercase letters, digits or dashes", group.Name)
	case len(group.Commands) == 0:
		return fmt.Sprintf("verify group %q has no commands", group.Name)
	}
	for _, command := range group.Commands {
		if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
			return fmt.Sprintf("verify group %q has an empty command", group.Name)
		}
	}
	for _, requirement := range group.Requires {
		if requirement != requirementLoopbackListener && requirement != requirementGuestToolchain {
			return fmt.Sprintf("verify group %q requires the unknown %q", group.Name, requirement)
		}
	}
	return ""
}

// verificationSplit is where each verify command runs: the confined host, or one session of the VM.
type verificationSplit struct {
	host [][]string
	vm   [][]string
	// machine is the VM configuration when vm has commands.
	machine *verificationVM
	// hostGroups and vmGroups name the verify groups each side runs, for mixed evidence (#873).
	hostGroups, vmGroups []string
}

// verificationPlanFor applies the policy's preference and the repository's declaration (#873) within this worker's
// configuration, which stays the ceiling. A requirement this worker cannot meet is an error before verification, never
// a fallback to less isolation. A repository with plain verify commands keeps its earlier behaviour: Auto uses its VM
// when one is configured. With verify groups, Auto runs each group in the least isolated environment it may use.
func (config *workerConfig) verificationPlanFor(repository, preference string, declared verificationDeclaration) (
	verificationSplit, error) {
	settings, _ := config.settings(repository)
	groups := settings.VerifyGroups
	grouped := len(groups) > 0
	if !grouped && len(settings.Verify) > 0 {
		groups = []verifyGroup{{Commands: settings.Verify}}
	}
	for name := range declared.Groups {
		if !slices.ContainsFunc(groups, func(group verifyGroup) bool { return group.Name == name && name != "" }) {
			return verificationSplit{}, fmt.Errorf("%s names the verify group %q, which this worker does not define",
				verificationRequirementsFile, name)
		}
	}
	vm := settings.VerificationVM
	split := verificationSplit{}
	for _, group := range groups {
		needsVM := slices.Contains(group.Requires, requirementLoopbackListener) ||
			slices.Contains(group.Requires, requirementGuestToolchain) ||
			slices.Contains(declared.Requires, requirementLoopbackListener) ||
			slices.Contains(declared.Groups[group.Name], requirementLoopbackListener)
		inVM := false
		switch preference {
		case workerapi.VerificationEnvironmentVM:
			inVM = true
		case workerapi.VerificationEnvironmentHostConfined:
			if needsVM {
				return verificationSplit{}, fmt.Errorf("%w: verify group %q needs what only an isolated VM provides (%s "+
					"or %s), but the verification policy requires host-confined verification",
					errVerificationVMUnavailable, group.Name, requirementLoopbackListener, requirementGuestToolchain)
			}
		case "", "auto":
			inVM = needsVM || !grouped && vm != nil
		default:
			return verificationSplit{}, fmt.Errorf("unknown verification preference %q", preference)
		}
		if inVM && vm == nil {
			return verificationSplit{}, fmt.Errorf("%w: verification for %s needs an isolated VM, and this worker has "+
				"none configured for it", errVerificationVMUnavailable, repository)
		}
		if inVM {
			split.vm, split.machine = append(split.vm, group.Commands...), vm
			split.vmGroups = appendGroupName(split.vmGroups, group.Name)
		} else {
			split.host = append(split.host, group.Commands...)
			split.hostGroups = appendGroupName(split.hostGroups, group.Name)
		}
	}
	// Host groups always run confined (#873 review): a platform without the verification sandbox refuses them, so
	// evidence never claims confinement that did not happen. A plain verify keeps its earlier behaviour under Auto.
	if len(split.host) > 0 && (preference == workerapi.VerificationEnvironmentHostConfined || grouped) {
		if launcher, err := verificationLauncher(runtime.GOOS, exec.LookPath); err != nil || launcher == "" {
			return verificationSplit{}, fmt.Errorf("%w: the verification policy requires host-confined verification, "+
				"which this platform cannot provide", errVerificationSandboxUnavailable)
		}
	}
	return split, nil
}

// appendGroupName adds a named verify group; plain verify commands have no name to report.
func appendGroupName(names []string, name string) []string {
	if name == "" {
		return names
	}
	return append(names, name)
}

// environment says where a split verification ran (#873): the VM, the host, or both.
func (split verificationSplit) environment() *workerapi.VerificationEnvironment {
	if len(split.host) == 0 && len(split.vm) == 0 {
		return nil
	}
	environment := &workerapi.VerificationEnvironment{Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if len(split.vm) > 0 {
		environment.Kind, environment.Image = workerapi.VerificationEnvironmentVM, reportedImageName(split.machine.Image)
		environment.CPUs = cmp.Or(split.machine.CPUs, defaultVMCPUs)
		environment.MemoryMiB = cmp.Or(split.machine.MemoryMiB, defaultVMMemoryMiB)
		if len(split.host) > 0 {
			environment.Kind = workerapi.VerificationEnvironmentMixed
			environment.HostGroups, environment.VMGroups = split.hostGroups, split.vmGroups
		}
		return environment
	}
	environment.Kind = workerapi.VerificationEnvironmentUnconfined
	if launcher, err := verificationLauncher(runtime.GOOS, exec.LookPath); err == nil && launcher != "" {
		environment.Kind = workerapi.VerificationEnvironmentHostConfined
	}
	return environment
}

// verify runs the attempt's verification for the committed candidate: it reads the candidate's declaration, plans the
// split, runs it, and reports where it ran only when it ran. When the control plane sent a mutation guard mode, it
// also classifies the candidate's change against base and runs the guard (#1024); a publication re-verifies a
// candidate whose guard already ran when it was delivered, so it runs none.
func (runner *agentRunner) verify(ctx context.Context, checkout, remote, base, commit string,
	command workerapi.AgentRunCommand, workspace runWorkspace, timeout time.Duration, reporter *progressReporter,
) (string, *workerapi.VerificationEnvironment, *workerapi.RiskVerification, error) {
	declared, err := declaredVerification(ctx, workspace.path, commit)
	if err != nil {
		return "", nil, nil, err
	}
	split, err := runner.config.verificationPlanFor(remote, command.VerificationPreference, declared)
	if err != nil {
		return "", nil, nil, err
	}
	var guard *mutationGuard
	if command.MutationGuard != "" && !command.PublishOnly {
		guard = newMutationGuard(ctx, workspace.path, command.MutationGuard, base, commit)
		guard.enter = reporter.clock.enter
	}
	status, risk, err := verifyCandidate(ctx, checkout, command, workspace, split, timeout, reporter.emit, guard)
	if err != nil {
		return "", nil, nil, err
	}
	return status, split.environment(), risk, nil
}
