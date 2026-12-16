package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/updater"
)

// adoptionGitHub fakes owner/repo whose trusted main is commit(2), a merge into main that requires "go". *conclusion is
// that check's result on commit(2); *changed lists the files commit(2) changes relative to commit(1); *compared counts
// comparison reads.
func adoptionGitHub(conclusion, changed *string, compared *int) func() gitHubClient {
	running, candidate, tree := commit(1), commit(2), commit(3)
	client := updateTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/repos/owner/repo"
		switch r.URL.Path {
		case base + "/branches/main":
			w.Write([]byte(`{"name":"main","protected":true,"commit":{"sha":"` + candidate + `","commit":{"tree":{"sha":"` + tree + `"}}}}`))
		case base + "/commits/" + candidate:
			w.Write([]byte(`{"sha":"` + candidate + `","commit":{"tree":{"sha":"` + tree + `"},"verification":{"verified":true}}}`))
		case base + "/rules/branches/main":
			w.Write([]byte(`[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"go"}]}}]`))
		case base + "/commits/" + candidate + "/statuses":
			w.Write([]byte(`[]`))
		case base + "/commits/" + candidate + "/check-runs":
			w.Write([]byte(`{"check_runs":[{"name":"go","status":"completed","conclusion":"` + *conclusion + `"}]}`))
		case base + "/commits/" + candidate + "/pulls":
			w.Write([]byte(`[{"merged_at":"2026-12-15T00:00:00Z","base":{"ref":"main"}}]`))
		case base + "/compare/" + running + "..." + candidate:
			*compared++
			w.Write([]byte(*changed))
		default:
			http.NotFound(w, r) // includes classic protection: rulesets only
		}
	}))
	return func() gitHubClient { return client }
}

func adoptionRuntime(t *testing.T, github func() gitHubClient) *managedRuntime {
	t.Helper()
	home := t.TempDir()
	// An empty release directory makes a build that gets past the adoption gates fail at verification, offline.
	if err := os.MkdirAll(filepath.Join(home, "releases", commit(2)), 0o700); err != nil {
		t.Fatal(err)
	}
	return &managedRuntime{home: home, statusPath: filepath.Join(home, "system-update.json"), repository: "owner/repo",
		status: updater.Status{RunningRevision: commit(1), State: "idle"}, newGitHub: github}
}

// #1027: a merged revision whose required checks fail on main is never adopted; the previous trusted revision keeps
// running.
func TestFailedT2KeepsThePreviousTrustedRevision(t *testing.T) {
	conclusion, changed, compared := "failure", `{"status":"ahead","files":[]}`, 0
	runtime := adoptionRuntime(t, adoptionGitHub(&conclusion, &changed, &compared))
	if err := runtime.checkAndUpdate(context.Background(), commit(1), false); err == nil {
		t.Fatal("a revision with failed required checks was adopted")
	}
	stored, err := updater.ReadStatus(runtime.statusPath)
	if err != nil || stored.RunningRevision != commit(1) || stored.State != "blocked" || !strings.Contains(stored.BlockReason, `"go"`) {
		t.Fatalf("status after failed T2 = %#v, %v", stored, err)
	}
}

// #1027: an update check cannot authorize adoption of a candidate that changes governance.
func TestGovernanceChangeWaitsForAnAuthorizedPolicyPath(t *testing.T) {
	for name, test := range map[string]struct {
		changed, want string
	}{
		"workflow change":       {`{"status":"ahead","files":[{"filename":".github/workflows/ci.yml"}]}`, "governance (.github/workflows/ci.yml)"},
		"policy renamed away":   {`{"status":"ahead","files":[{"filename":"docs/old.md","previous_filename":"AGENTS.md"}]}`, "governance (AGENTS.md)"},
		"diverged history":      {`{"status":"diverged","files":[]}`, "not a fast-forward"},
		"too many files":        {`{"status":"ahead","files":[` + strings.TrimSuffix(strings.Repeat(`{"filename":"x.go"},`, maxComparedFiles), ",") + `]}`, "too many files"},
		"manual update check":   {`{"status":"ahead","files":[{"filename":".github/workflows/ci.yml"}]}`, "governance (.github/workflows/ci.yml)"},
		"no governance changed": {`{"status":"ahead","files":[{"filename":"cmd/zenchron/main.go"}]}`, "Release build failed"},
	} {
		conclusion, changed, compared := "success", test.changed, 0
		runtime := adoptionRuntime(t, adoptionGitHub(&conclusion, &changed, &compared))
		// The operator's manual check signal is an explicit retry, and it still does not authorize governance.
		_ = runtime.checkAndUpdate(context.Background(), commit(1), name == "manual update check")
		stored, err := updater.ReadStatus(runtime.statusPath)
		if err != nil || stored.RunningRevision != commit(1) || !strings.Contains(stored.BlockReason, test.want) {
			t.Errorf("%s: status = %#v, %v; want reason containing %q", name, stored, err, test.want)
		}
		if compared != 1 {
			t.Errorf("%s: update check made %d governance comparisons, want exactly one", name, compared)
		}
	}
}
