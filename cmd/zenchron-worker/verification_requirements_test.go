package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #873: a repository's committed declaration is read from the commit, strictly, and can only raise isolation.
func TestDeclaredVerificationRequirementsAreReadStrictlyFromTheCommit(t *testing.T) {
	repository := t.TempDir()
	runGit(t, repository, "init", "-q", "-b", "main")
	commit := func(files map[string]string) string {
		for name, content := range files {
			path := filepath.Join(repository, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		runGit(t, repository, "add", "-A")
		runGit(t, repository, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "c")
		return strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
	}
	ctx := context.Background()
	none := commit(map[string]string{"README.md": "x\n"})
	if requirements, err := declaredVerificationRequirements(ctx, repository, none); err != nil || requirements != nil {
		t.Fatalf("no declaration = %v, %v", requirements, err)
	}
	declared := commit(map[string]string{verificationRequirementsFile: `{"requires":["loopback_listener","loopback_listener"]}`})
	if requirements, err := declaredVerificationRequirements(ctx, repository, declared); err != nil ||
		len(requirements) != 1 || requirements[0] != requirementLoopbackListener {
		t.Fatalf("declaration = %v, %v", requirements, err)
	}
	for name, content := range map[string]string{
		"unknown requirement": `{"requires":["root"]}`,
		"unknown field":       `{"requires":[],"lower_isolation":true}`,
		"oversize":            `{"requires":[]}` + strings.Repeat(" ", maxVerificationRequirementsBytes),
		"malformed":           `{"requires":`,
		"trailing content":    `{"requires":[]} {"requires":[]}`,
	} {
		bad := commit(map[string]string{verificationRequirementsFile: content})
		if _, err := declaredVerificationRequirements(ctx, repository, bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// A directory at the declaration path is not a declaration and fails closed.
	if err := os.Remove(filepath.Join(repository, verificationRequirementsFile)); err != nil {
		t.Fatal(err)
	}
	directory := commit(map[string]string{verificationRequirementsFile + "/inner": "x"})
	if _, err := declaredVerificationRequirements(ctx, repository, directory); err == nil {
		t.Fatal("a directory at the declaration path was accepted")
	}
	if err := os.RemoveAll(filepath.Join(repository, verificationRequirementsFile)); err != nil {
		t.Fatal(err)
	}
	commit(map[string]string{verificationRequirementsFile: "{}"})
	// A symlink to a host file is a blob holding the link text, never the host file's content.
	if err := os.Remove(filepath.Join(repository, verificationRequirementsFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(repository, verificationRequirementsFile)); err != nil {
		t.Fatal(err)
	}
	linked := commit(nil)
	if _, err := declaredVerificationRequirements(ctx, repository, linked); err == nil {
		t.Fatal("a symlinked declaration was read as valid")
	}
}

func TestDeclaredRequirementsOnlyRaiseIsolation(t *testing.T) {
	config := &workerConfig{Repositories: map[string]repositoryConfig{
		"github.com/acme/vm":   {Verify: [][]string{{"true"}}, VerificationVM: &verificationVM{Image: "/images/zenchron-verify-3"}},
		"github.com/acme/host": {Verify: [][]string{{"true"}}},
	}}
	listener := []string{requirementLoopbackListener}
	if vm, err := config.verificationVMFor("github.com/acme/vm", "auto", listener); err != nil || vm == nil {
		t.Fatalf("auto with a listener requirement = %v, %v; want the VM", vm, err)
	}
	if _, err := config.verificationVMFor("github.com/acme/host", "auto", listener); !errors.Is(err, errVerificationVMUnavailable) {
		t.Fatalf("listener requirement without a VM = %v; want an error, not host verification", err)
	}
	if _, err := config.verificationVMFor("github.com/acme/vm", workerapi.VerificationEnvironmentHostConfined, listener); !errors.Is(err, errVerificationVMUnavailable) {
		t.Fatalf("host-confined policy against a listener requirement = %v; want an error", err)
	}
}

// #873 check groups: Auto runs each worker.json group in the least isolated environment it may use; a group that
// requires a listener, or that the repository moves up, runs in the VM; the declaration never moves a group down.
func TestVerifyGroupsSplitBetweenHostAndOneVMSession(t *testing.T) {
	vm := &verificationVM{Image: "/images/zenchron-verify-3"}
	config := &workerConfig{Repositories: map[string]repositoryConfig{"github.com/acme/shop": {VerificationVM: vm,
		VerifyGroups: []verifyGroup{
			{Name: "lint", Commands: [][]string{{"go", "vet", "./..."}}},
			{Name: "unit", Commands: [][]string{{"go", "test", "./internal/..."}}},
			{Name: "journey", Commands: [][]string{{"go", "test", "./e2e/..."}}, Requires: []string{requirementLoopbackListener}},
		}}}}
	split, err := config.verificationPlanFor("github.com/acme/shop", "auto", verificationDeclaration{})
	moved, movedErr := config.verificationPlanFor("github.com/acme/shop", "auto",
		verificationDeclaration{Groups: map[string][]string{"unit": {requirementLoopbackListener}}})
	if runtime.GOOS == "darwin" {
		if err != nil || len(split.host) != 2 || len(split.vm) != 1 || split.machine != vm ||
			split.environment().Kind != workerapi.VerificationEnvironmentMixed {
			t.Fatalf("auto split = %#v, %v", split, err)
		}
		// Mixed evidence names which groups ran where (#873), and is valid on the wire.
		if environment := split.environment(); !slices.Equal(environment.HostGroups, []string{"lint", "unit"}) ||
			!slices.Equal(environment.VMGroups, []string{"journey"}) || !environment.Valid() {
			t.Fatalf("mixed placement = %+v", environment)
		}
		if movedErr != nil || len(moved.host) != 1 || len(moved.vm) != 2 {
			t.Fatalf("a group the repository moves up = %#v, %v", moved, movedErr)
		}
	} else if !errors.Is(err, errVerificationSandboxUnavailable) || !errors.Is(movedErr, errVerificationSandboxUnavailable) {
		// Without the host verification sandbox grouped host verification is refused, never run unconfined.
		t.Fatalf("grouped host verification without the sandbox = %v, %v; want refusals", err, movedErr)
	}
	if _, err := config.verificationPlanFor("github.com/acme/shop", "auto",
		verificationDeclaration{Groups: map[string][]string{"nonexistent": {requirementLoopbackListener}}}); err == nil {
		t.Fatal("a declaration naming an unknown group was accepted")
	}
	if _, err := config.verificationPlanFor("github.com/acme/shop", workerapi.VerificationEnvironmentHostConfined,
		verificationDeclaration{}); !errors.Is(err, errVerificationVMUnavailable) {
		t.Fatalf("host-confined policy with a listener group = %v; want an error, never host verification", err)
	}
	if all, err := config.verificationPlanFor("github.com/acme/shop", workerapi.VerificationEnvironmentVM,
		verificationDeclaration{}); err != nil || len(all.host) != 0 || len(all.vm) != 3 {
		t.Fatalf("isolated_vm policy = %#v, %v; want every group in the VM", all, err)
	}
}

// #873: a worker.json group may need the VM image's toolchain (Node.js the host keeps under the denied home directory).
// Auto runs only that group in the VM; a policy or worker that cannot use the VM refuses instead of running it on the
// host, and a candidate's own declaration cannot name the requirement.
func TestGuestToolchainGroupRunsOnlyInTheVM(t *testing.T) {
	groups := []verifyGroup{{Name: "go", Commands: [][]string{{"go", "vet", "./..."}}},
		{Name: "dashboard", Commands: [][]string{{"npm", "ci"}}, Requires: []string{requirementGuestToolchain}}}
	vm := &verificationVM{Image: "/images/zenchron-verify-4"}
	config := &workerConfig{Repositories: map[string]repositoryConfig{
		"github.com/acme/vm":   {VerifyGroups: groups, VerificationVM: vm},
		"github.com/acme/host": {VerifyGroups: groups},
	}}
	if problem := verifyGroupsProblem(config.Repositories["github.com/acme/vm"]); problem != "" {
		t.Fatalf("guest_toolchain group rejected: %s", problem)
	}
	split, err := config.verificationPlanFor("github.com/acme/vm", "auto", verificationDeclaration{})
	if runtime.GOOS == "darwin" && (err != nil || !slices.Equal(split.environment().HostGroups, []string{"go"}) ||
		!slices.Equal(split.environment().VMGroups, []string{"dashboard"})) {
		t.Fatalf("auto split = %#v, %v; want go on the host and dashboard in the VM", split, err)
	}
	if _, err := config.verificationPlanFor("github.com/acme/vm", workerapi.VerificationEnvironmentHostConfined,
		verificationDeclaration{}); !errors.Is(err, errVerificationVMUnavailable) {
		t.Fatalf("host-confined policy with a toolchain group = %v; want a refusal", err)
	}
	if _, err := config.verificationPlanFor("github.com/acme/host", "auto", verificationDeclaration{}); !errors.Is(err,
		errVerificationVMUnavailable) {
		t.Fatalf("toolchain group without a VM = %v; want a refusal, never host verification", err)
	}
}

func TestVerifyGroupsAreValidatedInWorkerConfig(t *testing.T) {
	for name, settings := range map[string]repositoryConfig{
		"both":           {Verify: [][]string{{"true"}}, VerifyGroups: []verifyGroup{{Name: "a", Commands: [][]string{{"true"}}}}},
		"duplicate":      {VerifyGroups: []verifyGroup{{Name: "a", Commands: [][]string{{"true"}}}, {Name: "a", Commands: [][]string{{"true"}}}}},
		"empty":          {VerifyGroups: []verifyGroup{{Name: "a"}}},
		"bad name":       {VerifyGroups: []verifyGroup{{Name: "A B", Commands: [][]string{{"true"}}}}},
		"unknown needed": {VerifyGroups: []verifyGroup{{Name: "a", Commands: [][]string{{"true"}}, Requires: []string{"gpu"}}}},
		"empty argv":     {VerifyGroups: []verifyGroup{{Name: "a", Commands: [][]string{{}}}}},
		"blank program":  {VerifyGroups: []verifyGroup{{Name: "a", Commands: [][]string{{" "}}}}},
	} {
		if verifyGroupsProblem(settings) == "" {
			t.Errorf("%s was accepted", name)
		}
	}
}
