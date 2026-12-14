package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #869: only the repository's own settings reach the guest, without host paths or variables the guest owns.
func TestGuestEnvironmentWithholdsHostPathsAndGuestVariables(t *testing.T) {
	environment, withheld := guestEnvironment(map[string]string{"ZC_MODE": "vm", "LOG_LEVEL": "debug",
		"CACHE": "/Users/someone/cache", "TOOLS": "~/bin", "HOME": "/tmp/h", "GOFLAGS": "-mod=vendor", "npm_config_cache": "x"})
	if want := []string{"LOG_LEVEL=debug", "ZC_MODE=vm"}; !slices.Equal(environment, want) {
		t.Errorf("environment = %q, want %q", environment, want)
	}
	if want := []string{"CACHE (a host path)", "GOFLAGS (set by the guest)", "HOME (set by the guest)",
		"TOOLS (a host path)", "npm_config_cache (set by the guest)"}; !slices.Equal(withheld, want) {
		t.Errorf("withheld = %q, want %q", withheld, want)
	}
}

// The repository's settings reach verify commands in the guest; withheld ones are named in the run's events, and the
// guest's own variables cannot be overridden.
func TestVerificationVMPassesRepositoryEnvironment(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"README.md": "x\n"})
	fixture.workspace.repositoryEnvironment = map[string]string{"ZC_MODE": "vm", "CACHE": "/Users/someone/cache",
		"HOME": "/tmp/elsewhere"}
	status, err := fixture.verify(context.Background(), 2*time.Minute, []string{"sh", "-c",
		`test "$ZC_MODE" = vm && test -z "$CACHE" && test "$HOME" = /home/verify`})
	events := strings.Join(fixture.events, "\n")
	if err != nil || status != workerapi.VerificationPassed ||
		!strings.Contains(events, "Not passed to the verification VM: CACHE (a host path), HOME (set by the guest).") {
		t.Fatalf("verification = %q, %v: %s", status, err, events)
	}
	fixture.requireGuestGone(t)
}
