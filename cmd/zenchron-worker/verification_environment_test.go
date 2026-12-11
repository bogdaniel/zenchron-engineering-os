package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #873: the reported environment is the configured VM (image name only, never its host path) or the host, and nothing
// for a repository without verify commands.
func TestVerificationEnvironmentReportsTheConfiguredEnvironment(t *testing.T) {
	config := &workerConfig{Repositories: map[string]repositoryConfig{
		"github.com/acme/vm":   {Verify: [][]string{{"go", "test", "./..."}}, VerificationVM: &verificationVM{Image: "/Users/me/images/zenchron-verify-3"}},
		"github.com/acme/host": {Verify: [][]string{{"go", "vet", "./..."}}},
		"github.com/acme/none": {},
	}}
	vm := config.verificationEnvironment("github.com/acme/vm", config.verificationVM("github.com/acme/vm"))
	if vm == nil || vm.Kind != workerapi.VerificationEnvironmentVM || vm.Image != "zenchron-verify-3" || vm.CPUs != defaultVMCPUs ||
		vm.MemoryMiB != defaultVMMemoryMiB || vm.Platform != runtime.GOOS+"/"+runtime.GOARCH || !vm.Valid() {
		t.Fatalf("VM environment = %#v", vm)
	}
	host := config.verificationEnvironment("github.com/acme/host", nil)
	want := workerapi.VerificationEnvironmentUnconfined
	if runtime.GOOS == "darwin" {
		want = workerapi.VerificationEnvironmentHostConfined
	}
	if host == nil || host.Kind != want || host.Image != "" || !host.Valid() {
		t.Fatalf("host environment = %#v, want %s", host, want)
	}
	if none := config.verificationEnvironment("github.com/acme/none", nil); none != nil {
		t.Fatalf("environment without verify commands = %#v", none)
	}
}

func TestVerificationEnvironmentRejectsHostPathsAndUnknownKinds(t *testing.T) {
	for _, environment := range []workerapi.VerificationEnvironment{
		{Kind: workerapi.VerificationEnvironmentVM, Platform: "darwin/arm64", Image: "/Users/me/img", CPUs: 2, MemoryMiB: 2048},
		{Kind: workerapi.VerificationEnvironmentHostConfined, Platform: "darwin/arm64", Image: "x"},
		{Kind: "container", Platform: "linux/amd64"},
		{Kind: workerapi.VerificationEnvironmentHostConfined},
	} {
		if environment.Valid() {
			t.Errorf("accepted %#v", environment)
		}
	}
}

// An operator's image folder name with spaces or other characters still yields evidence the control plane accepts.
func TestReportedImageNameIsAlwaysValid(t *testing.T) {
	for image, want := range map[string]string{"/Users/x/VM Images/verify 3": "verify_3", "/opt/é-image": "_-image",
		"/opt/" + strings.Repeat("a", 90): strings.Repeat("a", 64)} {
		name := reportedImageName(image)
		environment := workerapi.VerificationEnvironment{Kind: workerapi.VerificationEnvironmentVM, Platform: "darwin/arm64",
			Image: name, CPUs: 2, MemoryMiB: 2048}
		if name != want || !environment.Valid() {
			t.Errorf("%q = %q (valid %v), want %q", image, name, environment.Valid(), want)
		}
	}
}

// A configured VM that cannot run leaves the attempt without an environment: verification did not run anywhere, and
// the host is never used instead (#890 review).
func TestUnavailableVMReportsNoVerificationEnvironment(t *testing.T) {
	harness := newRunHarness(t, fakeChangeScript, [][]string{{"true"}})
	settings := harness.runner.config.Repositories[""]
	settings.VerificationVM = &verificationVM{Image: filepath.Join(t.TempDir(), "missing-image")}
	harness.runner.config.Repositories[""] = settings
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.result()
	if result.Status != "failed" || result.TerminationReason != workerapi.TerminationWorkerError ||
		result.VerificationEnvironment != nil || result.Verification == workerapi.VerificationPassed {
		t.Fatalf("result with an unavailable VM = status %q reason %q environment %#v verification %q",
			result.Status, result.TerminationReason, result.VerificationEnvironment, result.Verification)
	}
}

// #873: the policy's preference is honored only within this worker's configuration, never by falling back.
func TestVerificationPreferenceStaysWithinTheWorkerCeiling(t *testing.T) {
	config := &workerConfig{Repositories: map[string]repositoryConfig{
		"github.com/acme/vm":   {Verify: [][]string{{"true"}}, VerificationVM: &verificationVM{Image: "/images/zenchron-verify-3"}},
		"github.com/acme/host": {Verify: [][]string{{"true"}}},
	}}
	if vm, err := config.verificationVMFor("github.com/acme/vm", "auto", nil); err != nil || vm == nil {
		t.Fatalf("auto with a configured VM = %v, %v", vm, err)
	}
	if vm, err := config.verificationVMFor("github.com/acme/host", workerapi.VerificationEnvironmentVM, nil); vm != nil ||
		!errors.Is(err, errVerificationVMUnavailable) {
		t.Fatalf("a required VM this worker lacks = %v, %v; want an unavailable error, not the host", vm, err)
	}
	vm, err := config.verificationVMFor("github.com/acme/vm", workerapi.VerificationEnvironmentHostConfined, nil)
	if runtime.GOOS == "darwin" && (vm != nil || err != nil) {
		t.Fatalf("host-confined on macOS = %v, %v", vm, err)
	}
	if runtime.GOOS != "darwin" && !errors.Is(err, errVerificationSandboxUnavailable) {
		t.Fatalf("host-confined without a sandbox = %v; want an error, never unconfined verification", err)
	}
	if _, err := config.verificationVMFor("github.com/acme/vm", "anything", nil); err == nil {
		t.Fatal("an unknown preference was accepted")
	}
	// A repository without verify commands verifies nothing, so no environment is required of its worker.
	config.Repositories["github.com/acme/none"] = repositoryConfig{}
	if vm, err := config.verificationVMFor("github.com/acme/none", workerapi.VerificationEnvironmentVM, nil); vm != nil || err != nil {
		t.Fatalf("VM requirement without verify commands = %v, %v; want nothing required", vm, err)
	}
}

// #873: a worker reports the environments it can verify each repository in, so unmet policies are refused before
// dispatch. A VM is listed only when its image is usable on this machine.
func TestVerificationEnvironmentsReportsWhatThisWorkerCanVerifyIn(t *testing.T) {
	config := &workerConfig{Repositories: map[string]repositoryConfig{
		"github.com/acme/vm": {Verify: [][]string{{"true"}}, VerificationVM: &verificationVM{Image: filepath.Join(t.TempDir(), "missing")}},
	}}
	environments := config.verificationEnvironments("github.com/acme/vm")
	if slices.Contains(environments, workerapi.VerificationEnvironmentVM) {
		t.Fatalf("environments = %q: a VM whose image is missing was offered", environments)
	}
	if hostConfined := slices.Contains(environments, workerapi.VerificationEnvironmentHostConfined); hostConfined != (runtime.GOOS == "darwin") {
		t.Fatalf("environments = %q on %s", environments, runtime.GOOS)
	}
	if environments == nil {
		t.Fatal("a reporting worker must send an empty list, not nil, when it can verify nowhere")
	}
	// On the wire an empty list stays a list: the control plane reads absence as an older worker.
	wire, err := json.Marshal(workerapi.Project{ID: "p", VerificationEnvironments: []string{}})
	if err != nil || !strings.Contains(string(wire), `"verification_environments":[]`) {
		t.Fatalf("project on the wire = %s, %v", wire, err)
	}
}

// #873: the worker reports what its operator-declared verify groups require, so the control plane can refuse a policy
// that cannot meet them before a producer runs. Plain verify commands declare nothing.
func TestVerificationRequirementsReportTheDeclaredGroups(t *testing.T) {
	config := &workerConfig{Repositories: map[string]repositoryConfig{
		"github.com/acme/groups": {VerifyGroups: []verifyGroup{{Name: "lint", Commands: [][]string{{"true"}}},
			{Name: "tests", Commands: [][]string{{"true"}}, Requires: []string{requirementLoopbackListener}},
			{Name: "e2e", Commands: [][]string{{"true"}}, Requires: []string{requirementLoopbackListener}}}},
		"github.com/acme/plain": {Verify: [][]string{{"true"}}},
	}}
	if got := config.verificationRequirements("github.com/acme/groups"); !slices.Equal(got,
		[]string{workerapi.VerificationRequirementLoopbackListener}) {
		t.Fatalf("declared requirements = %q", got)
	}
	if got := config.verificationRequirements("github.com/acme/plain"); len(got) != 0 {
		t.Fatalf("plain verify commands declared %q", got)
	}
	var unconfigured *workerConfig
	if got := unconfigured.verificationRequirements("github.com/acme/plain"); got != nil {
		t.Fatalf("a worker without worker.json declared %q", got)
	}
}
