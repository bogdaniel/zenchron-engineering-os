package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// npmEnginesCases are npm semver's satisfies(version, range) results with default options: the compatibility contract
// for the dependency that evaluates engines.node (#870).
var npmEnginesCases = []struct {
	rng, version string
	satisfied    bool
}{
	{">=18", "20.11.0", true}, {">=18", "16.20.2", false},
	{"^18.17.0 || >=20.5.0", "20.11.0", true}, {"^18.17.0 || >=20.5.0", "19.0.0", false},
	{"^18.17.0 || >=20.5.0", "18.19.1", true}, {"18.x", "18.19.0", true}, {"18.x", "19.0.0", false},
	{"~18.17", "18.17.5", true}, {"~18.17", "18.18.0", false}, {"18 - 20", "20.11.0", true},
	{"18 - 20", "21.0.0", false}, {">=18 <21", "20.9.0", true}, {">=18 <21", "21.1.0", false},
	{"*", "20.11.0", true}, {"", "20.11.0", true}, {">= 18", "20.0.0", true},
	{"<=20", "20.11.0", true}, {">20", "20.11.0", false}, {">20", "21.0.0", true},
	{"<20", "20.0.0", false}, {"^20", "20.11.0", true}, {"~20", "21.0.0", false},
	{"20", "20.11.0", true}, {"=20.11.0", "20.11.0", true}, {">=20.0.0", "21.0.0-pre", false},
	{"^16.14.0 || ^18.12.0 || >=20.0.0", "18.11.0", false}, {"16.x || 18.x", "18.20.4", true},
}

func TestNodeEnginesFollowNpmRangeSemantics(t *testing.T) {
	for _, c := range npmEnginesCases {
		err := checkNodeEngines(`{"engines":{"node":"`+c.rng+`"}}`, "v"+c.version)
		if (err == nil) != c.satisfied {
			t.Errorf("engines.node %q with node %s: err = %v, want satisfied %v", c.rng, c.version, err, c.satisfied)
		}
		if err != nil && !errors.Is(err, errVerificationVMUnavailable) {
			t.Errorf("a mismatch is the environment's limit, not the candidate's: %v", err)
		}
	}
}

// What cannot be evaluated is not a mismatch: the guest's npm still reports it as the candidate's own error.
func TestNodeEnginesLeaveWhatTheyCannotEvaluateToTheGuest(t *testing.T) {
	for name, manifest := range map[string]string{
		"no engines": `{"name":"x"}`, "malformed json": `{"engines":`, "malformed range": `{"engines":{"node":">=>18"}}`,
	} {
		if err := checkNodeEngines(manifest, "v24.15.0"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := checkNodeEngines(`{"engines":{"node":">=18"}}`, "unknown"); !errors.Is(err, errVerificationVMUnavailable) {
		t.Fatalf("an unreadable image version = %v", err)
	}
}

// The check reads the candidate commit's package.json and the image's recorded Node; an image without the record
// (before version 4) leaves the requirement unknown rather than failing or passing it.
func TestCandidateNodeEnginesReadTheCommitAndTheImage(t *testing.T) {
	repository := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		output, err := exec.Command("git", append([]string{"-C", repository}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	run("init", "-q")
	manifest := []byte(`{"engines":{"node":">=99"}}`)
	if err := os.WriteFile(filepath.Join(repository, "package.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "package.json")
	run("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "c")
	commit, gitDir := run("rev-parse", "HEAD"), filepath.Join(repository, ".git")
	vm := &verificationVM{Image: t.TempDir()}
	if err := checkCandidateNodeEngines(t.Context(), gitDir, commit, vm); err != nil {
		t.Fatalf("an image without node-version = %v, want unknown", err)
	}
	if err := os.WriteFile(filepath.Join(vm.Image, "node-version"), []byte("v24.15.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkCandidateNodeEngines(t.Context(), gitDir, commit, vm); !errors.Is(err, errVerificationVMUnavailable) {
		t.Fatalf("a candidate needing node >=99 on a v24 image = %v", err)
	}
}

// #870 acceptance in the real guest (skipped without ZENCHRON_TEST_VERIFICATION_IMAGE): a compatible range verifies,
// an incompatible one is the environment's limit before any guest starts, and a malformed or absent range is not
// judged by the worker, so it never blocks the run. (The command is node --version: npm does not run here.)
func TestVerificationVMAppliesNodeEngines(t *testing.T) {
	cases := []struct {
		name, manifest string
		unavailable    bool
	}{
		{"compatible", `{"engines":{"node":">=20 <30"}}`, false},
		{"incompatible", `{"engines":{"node":">=99"}}`, true},
		{"malformed", `{"engines":{"node":">=>18"}}`, false},
		{"unknown", `{"name":"no-engines"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fixture := newVMFixture(t, verificationRunID, map[string]string{"package.json": c.manifest})
			status, err := fixture.verify(context.Background(), 5*time.Minute, []string{"node", "--version"})
			if c.unavailable {
				if status != "" || !errors.Is(err, errVerificationVMUnavailable) || !strings.Contains(err.Error(), "needs node") {
					t.Fatalf("incompatible engines = %q, %v; want the environment reported unavailable", status, err)
				}
			} else if err != nil || status != workerapi.VerificationPassed {
				t.Fatalf("%s engines = %q, %v: %s", c.name, status, err, strings.Join(fixture.events, "\n"))
			}
			fixture.requireGuestGone(t)
		})
	}
}
