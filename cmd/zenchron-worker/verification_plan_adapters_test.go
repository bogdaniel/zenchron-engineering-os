package main

import (
	"context"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Test adapters: earlier single-environment cases expressed through verificationPlanFor and verificationSplit.

func (config *workerConfig) verificationVMFor(repository, preference string, requires []string) (*verificationVM, error) {
	split, err := config.verificationPlanFor(repository, preference, verificationDeclaration{Requires: requires})
	return split.machine, err
}

func (config *workerConfig) verificationEnvironment(repository string, vm *verificationVM) *workerapi.VerificationEnvironment {
	commands := config.verificationCommands(repository)
	if vm != nil {
		return verificationSplit{vm: commands, machine: vm}.environment()
	}
	return verificationSplit{host: commands}.environment()
}

func declaredVerificationRequirements(ctx context.Context, worktree, commit string) ([]string, error) {
	declared, err := declaredVerification(ctx, worktree, commit)
	return declared.Requires, err
}
