package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const buildOnScript = `cat > /dev/null
test -f a.txt && test -f b.txt && echo "ui" > ui.txt
echo '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"Built the UI."}}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
`

func TestProducerBuildsOnUpstreamCandidatesAndIntegrationAppliesThemOnce(t *testing.T) {
	harness := newRunHarness(t, buildOnScript, nil)
	first, second := harness.candidate(firstCandidateRun, "a.txt", "from a\n"), harness.candidate(secondCandidateRun, "b.txt", "from b\n")
	harness.command.BuildOn, harness.command.BaseBranch = []workerapi.MergeInput{first, second}, first.Branch
	if err := harness.process(); err != nil {
		t.Fatalf("process dependent run: %v", err)
	}
	result := harness.lastResult()
	combined := strings.TrimSpace(runGit(t, harness.worktree, "rev-parse", "HEAD^"))
	if result.Status != "succeeded" || result.CommitSHA == "" || result.BaseCommit != combined || result.Diff == nil ||
		!strings.Contains(*result.Diff, "+ui") || strings.Contains(*result.Diff, "+from") {
		t.Fatalf("dependent result = %#v\nevents:\n%s", result, harness.eventText())
	}
	// A later attempt on the same worktree merges nothing again and reports the same combined base.
	harness.command.Attempts = 2
	if err := harness.process(); err != nil {
		t.Fatalf("process second attempt: %v", err)
	}
	if retried := harness.lastResult(); retried.Status != "succeeded" || retried.BaseCommit != combined {
		t.Fatalf("second attempt = %#v, want base %s", retried, combined)
	}

	// Integrating the upstream candidates and the dependent one applies each upstream change exactly once.
	dependent := workerapi.MergeInput{Branch: harness.command.Branch, Commit: result.CommitSHA}
	integrationID := strings.Repeat("e", 32)
	harness.command = workerapi.AgentRunCommand{ID: integrationID, ProjectID: harness.command.ProjectID,
		Branch: workerapi.AgentRunBranch(integrationID), BaseBranch: "main", Attempts: 1,
		Merge:   []workerapi.MergeInput{first, second, dependent},
		Profile: workerapi.AgentProfile{Provider: "zenchron-merge", Model: "none"}}
	if err := harness.process(); err != nil {
		t.Fatalf("process integration: %v", err)
	}
	integrated := harness.lastResult()
	if integrated.Status != "succeeded" || integrated.Diff == nil || strings.Count(*integrated.Diff, "+from a") != 1 ||
		strings.Count(*integrated.Diff, "+from b") != 1 || strings.Count(*integrated.Diff, "+ui") != 1 {
		t.Fatalf("integration result = %#v", integrated)
	}
}

func TestProducerStopsWithoutStartingWhenUpstreamCandidatesConflict(t *testing.T) {
	harness := newRunHarness(t, "touch provider-ran\n", nil)
	first := harness.candidate(firstCandidateRun, "shared.txt", "first\n")
	second := harness.candidate(secondCandidateRun, "shared.txt", "second\n")
	harness.command.BuildOn, harness.command.BaseBranch = []workerapi.MergeInput{first, second}, first.Branch
	if err := harness.process(); err != nil {
		t.Fatalf("process dependent run: %v", err)
	}
	result := harness.lastResult()
	if result.Status != "failed" || result.TerminationReason != workerapi.TerminationMergeConflict || result.CommitSHA != "" ||
		!strings.Contains(result.Result, `"conflict_branch":"`+second.Branch+`"`) || !strings.Contains(result.Result, "shared.txt") {
		t.Fatalf("conflict result = %#v", result)
	}
	if _, err := os.Stat(filepath.Join(harness.worktree, "provider-ran")); !os.IsNotExist(err) {
		t.Fatalf("the provider started on a conflicting combination: %v", err)
	}
}
