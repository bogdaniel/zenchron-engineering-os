package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const acceptVerdict = `{"review":{"verdict":"accept"}}`

// upstreamPlan is the #279 shape: workspace-ui builds on two producers only through their reviews.
func (harness *graphHarness) upstreamPlan() string {
	return harness.planBody(
		unitJSON("repo-intel", unitProduce, harness.profile.ID), unitJSON("knowledge", unitProduce, harness.second.ID),
		unitJSON("review-repo-intel", unitReview, harness.reviewer.ID, "repo-intel"),
		unitJSON("review-knowledge", unitReview, harness.reviewer.ID, "knowledge"),
		unitJSON("workspace-ui", unitProduce, harness.profile.ID, "review-repo-intel", "review-knowledge"),
		unitJSON("integrate", unitIntegrate, "", "workspace-ui"))
}

// acceptedUpstream runs both upstream producers and their reviews to acceptance and returns the producer commands.
func (harness *graphHarness) acceptedUpstream() (workerapi.AgentRunCommand, workerapi.AgentRunCommand) {
	harness.t.Helper()
	repoIntel, knowledge := harness.claimUnit("repo-intel"), harness.claimUnit("knowledge")
	for _, independent := range []workerapi.AgentRunCommand{repoIntel, knowledge} {
		if len(independent.BuildOn) != 0 || independent.StartCommit != commit(9) || independent.BaseBranch != "main" {
			harness.t.Fatalf("independent unit did not start from the graph base: %#v", independent)
		}
	}
	harness.handOff(repoIntel, commit(1), "repo-intel")
	harness.handOff(knowledge, commit(2), "knowledge")
	harness.verdict(harness.claimUnit("review-repo-intel"), commit(1), acceptVerdict)
	harness.verdict(harness.claimUnit("review-knowledge"), commit(2), acceptVerdict)
	return repoIntel, knowledge
}

func TestDependentProducerBuildsOnAcceptedUpstreamCandidatesAndIntegratesThemOnce(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.upstreamPlan())
	repoIntel, knowledge := harness.acceptedUpstream()
	want := []workerapi.MergeInput{{Branch: repoIntel.Branch, Commit: commit(1)}, {Branch: knowledge.Branch, Commit: commit(2)}}
	ui := harness.claimUnit("workspace-ui")
	if !slices.Equal(ui.BuildOn, want) || ui.BaseBranch != repoIntel.Branch || ui.StartCommit != "" ||
		!strings.Contains(ui.Prompt, `"repo-intel" at commit `+commit(1)) || !strings.Contains(ui.Prompt, `"knowledge" at commit `+commit(2)) {
		t.Fatalf("dependent unit command = base %q start %q build on %#v\nprompt %q", ui.BaseBranch, ui.StartCommit, ui.BuildOn, ui.Prompt)
	}

	// A control plane restarted mid-run hands the same run, with the same upstream candidates, out again.
	harness.restart()
	again := harness.claimUnit("workspace-ui")
	if again.ID != ui.ID || !slices.Equal(again.BuildOn, want) || harness.runCount() != 5 {
		t.Fatalf("after restart: run %s build on %#v, runs %d", again.ID, again.BuildOn, harness.runCount())
	}
	harness.handOff(again, commit(3), "workspace-ui")
	// Integration combines each producer's candidate once; the dependent candidate already contains the upstream
	// commits, which Git merges as shared history rather than as new changes.
	integration := harness.claimUnit("integrate")
	inputs := []workerapi.MergeInput{want[0], want[1], {Branch: ui.Branch, Commit: commit(3)}}
	if !slices.Equal(integration.Merge, inputs) || len(integration.BuildOn) != 0 {
		t.Fatalf("integration inputs = %#v, build on %#v", integration.Merge, integration.BuildOn)
	}
}

func TestConflictingUpstreamCandidatesBlockTheDependentUntilRemediated(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.upstreamPlan())
	repoIntel, knowledge := harness.acceptedUpstream()
	ui := harness.claimUnit("workspace-ui")
	harness.report(ui, workerapi.AgentRunResult{Status: "failed", TerminationReason: workerapi.TerminationMergeConflict,
		Error: "Admitted candidates conflict; the conflicting merge was aborted.",
		Result: `{"integration":{"merged":[{"branch":"` + repoIntel.Branch + `","commit":"` + commit(1) +
			`"}],"conflict_branch":"` + knowledge.Branch + `","conflict_files":["shared/index.ts"]}}`})
	harness.restart()
	graph := harness.graph()
	blocked := graph.unit("workspace-ui")
	if blocked.State != unitBlocked || blocked.Failure != "" || !strings.Contains(blocked.Reason, `"knowledge"`) ||
		!strings.Contains(blocked.Reason, "shared/index.ts") || graph.Status == graphFailed {
		t.Fatalf("dependent after an upstream conflict = %#v, graph %s", blocked, graph.Status)
	}
	findings := messagesOf(graph, messageFinding)
	if len(findings) != 1 || !slices.Equal(findings[0].To, []string{"knowledge"}) || findings[0].Commit != commit(2) {
		t.Fatalf("conflict findings = %#v", findings)
	}

	// The conflicting producer remediates; once its new candidate is accepted the dependent starts again on it.
	remediation := harness.claimUnit("knowledge")
	if remediation.ID != knowledge.ID || !strings.Contains(remediation.Prompt, "shared/index.ts") {
		t.Fatalf("remediation = run %s, prompt %q", remediation.ID, remediation.Prompt)
	}
	harness.handOff(remediation, commit(5), "knowledge")
	harness.verdict(harness.claimUnit("review-knowledge"), commit(5), acceptVerdict)
	retried := harness.claimUnit("workspace-ui")
	want := []workerapi.MergeInput{{Branch: repoIntel.Branch, Commit: commit(1)}, {Branch: knowledge.Branch, Commit: commit(5)}}
	if retried.ID == ui.ID || !slices.Equal(retried.BuildOn, want) {
		t.Fatalf("retried dependent = run %s build on %#v", retried.ID, retried.BuildOn)
	}
}
