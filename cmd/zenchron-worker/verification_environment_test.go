package main

import (
	"path/filepath"
	"runtime"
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
	vm := config.verificationEnvironment("github.com/acme/vm")
	if vm == nil || vm.Kind != workerapi.VerificationEnvironmentVM || vm.Image != "zenchron-verify-3" || vm.CPUs != defaultVMCPUs ||
		vm.MemoryMiB != defaultVMMemoryMiB || vm.Platform != runtime.GOOS+"/"+runtime.GOARCH || !vm.Valid() {
		t.Fatalf("VM environment = %#v", vm)
	}
	host := config.verificationEnvironment("github.com/acme/host")
	want := workerapi.VerificationEnvironmentUnconfined
	if runtime.GOOS == "darwin" {
		want = workerapi.VerificationEnvironmentHostConfined
	}
	if host == nil || host.Kind != want || host.Image != "" || !host.Valid() {
		t.Fatalf("host environment = %#v, want %s", host, want)
	}
	if none := config.verificationEnvironment("github.com/acme/none"); none != nil {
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
