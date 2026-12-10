package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
