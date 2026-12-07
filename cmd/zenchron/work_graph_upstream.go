package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// upstreamCandidates returns the accepted candidates a producer builds on, in plan order: those of the produce units
// it depends on directly or through their review. Each one already contains whatever it built on in turn, so the
// integrate unit later merges commits the dependent candidate shares with them instead of applying them twice.
func (graph *workGraph) upstreamCandidates(unit *workUnit, runs map[string]agentRun) []workerapi.MergeInput {
	if unit.Kind != unitProduce {
		return nil
	}
	upstream := map[string]bool{}
	for _, key := range unit.DependsOn {
		dependency := graph.unit(key)
		if dependency.Kind == unitReview {
			dependency = graph.unit(dependency.DependsOn[0])
		}
		if dependency.Kind == unitProduce {
			upstream[dependency.Key] = true
		}
	}
	var inputs []workerapi.MergeInput
	for _, producer := range graph.producers() {
		if !upstream[producer.Key] {
			continue
		}
		run, _ := graph.current(producer, runs)
		inputs = append(inputs, workerapi.MergeInput{Branch: run.Branch, Commit: producer.Candidate})
	}
	return inputs
}

// stoppedOnUpstream reports whether a producer's current run stopped before its provider started because of the
// upstream candidates it builds on: they do not merge, or an upstream branch moved (its producer handed off again)
// after the run was created. Such a unit is blocked, never failed, until the upstream candidates change and are
// accepted again; then it starts a fresh run on the new combination.
func stoppedOnUpstream(unit *workUnit, run agentRun, started bool) bool {
	if unit.Kind != unitProduce || !started || run.Status != "failed" || len(run.BuildOn) == 0 {
		return false
	}
	return run.TerminationReason == workerapi.TerminationMergeConflict || len(upstreamMerge(run).Stale) > 0
}

func upstreamMerge(run agentRun) *workerapi.MergeResult {
	result, _ := parseUnitResult(run.Result)
	return cmp.Or(result.Integration, &workerapi.MergeResult{})
}

// upstreamRebuildDue reports whether a unit stopped on its upstream candidates may start again: they changed.
func (graph *workGraph) upstreamRebuildDue(unit *workUnit, run agentRun, started bool, runs map[string]agentRun) bool {
	return stoppedOnUpstream(unit, run, started) && !slices.Equal(run.BuildOn, graph.upstreamCandidates(unit, runs))
}

// upstreamBlockReason says why a unit stopped on its upstream candidates is blocked, or "" when it may start again.
func (graph *workGraph) upstreamBlockReason(unit *workUnit, run agentRun, started bool, runs map[string]agentRun) string {
	if !stoppedOnUpstream(unit, run, started) {
		return ""
	}
	conflict := run.TerminationReason == workerapi.TerminationMergeConflict
	changed := !slices.Equal(run.BuildOn, graph.upstreamCandidates(unit, runs))
	switch {
	case conflict && !changed:
		return graph.upstreamConflictReason(run)
	case !changed:
		return graph.movedUpstreamReason(run)
	case graph.dependenciesSettled(unit, runs):
		return ""
	case conflict:
		return "Waiting for the remediated upstream candidate to be accepted."
	}
	return graph.movedUpstreamReason(run)
}

// movedUpstreamReason names the upstream units whose branch moved after the run was created.
func (graph *workGraph) movedUpstreamReason(run agentRun) string {
	var owners []string
	for _, branch := range upstreamMerge(run).Stale {
		owner := "an upstream unit"
		if producer := graph.producerOfBranch(branch); producer != nil {
			owner = fmt.Sprintf("%q", producer.Key)
		}
		owners = append(owners, owner)
	}
	return truncateUTF8(fmt.Sprintf("The upstream candidate of %s changed after this run was queued. It starts again on "+
		"the new candidate once that is accepted.", cmp.Or(strings.Join(owners, ", "), "an upstream unit")), 1500)
}

// upstreamConflictReason says which upstream candidate did not merge, in which files, and who must change it.
func (graph *workGraph) upstreamConflictReason(run agentRun) string {
	merge := upstreamMerge(run)
	owner := "an upstream unit"
	if producer := graph.producerOfBranch(merge.ConflictBranch); producer != nil {
		owner = fmt.Sprintf("%q", producer.Key)
	}
	return truncateUTF8(fmt.Sprintf("The accepted upstream candidates this unit builds on do not merge: the candidate of %s "+
		"conflicts in %s. It starts again once that candidate is remediated.", owner,
		cmp.Or(strings.Join(merge.ConflictFiles, ", "), "unreported files")), 1500)
}

// buildsOn tells a producer which accepted upstream candidates its checkout already combines.
func (graph *workGraph) buildsOn(inputs []workerapi.MergeInput) string {
	if len(inputs) == 0 {
		return ""
	}
	var text strings.Builder
	text.WriteString("\nYour checkout already contains these accepted upstream candidates, merged in this order. Build on " +
		"their code; do not re-implement or replace it:\n")
	for _, input := range inputs {
		key := "an upstream unit"
		if producer := graph.producerOfBranch(input.Branch); producer != nil {
			key = fmt.Sprintf("%q", producer.Key)
		}
		fmt.Fprintf(&text, "- %s at commit %s\n", key, input.Commit)
	}
	return text.String()
}

// producerOfBranch returns the produce unit one of whose runs owns branch, or nil.
func (graph *workGraph) producerOfBranch(branch string) *workUnit {
	for _, producer := range graph.producers() {
		if slices.ContainsFunc(producer.RunIDs, func(id string) bool { return workerapi.AgentRunBranch(id) == branch }) {
			return producer
		}
	}
	return nil
}

// admitUpstreamConflict sends the conflict to the producer whose candidate did not merge, as the integrate unit does,
// so its remediation unblocks the dependent unit. A conflict nobody owns fails the unit visibly.
func (graph *workGraph) admitUpstreamConflict(unit *workUnit, result unitResult, origin graphMessage) {
	merge := cmp.Or(result.Integration, &workerapi.MergeResult{})
	owner := graph.producerOfBranch(merge.ConflictBranch)
	if owner == nil || len(merge.ConflictFiles) == 0 {
		unit.Failure = "The upstream candidates this unit builds on could not be combined, and the worker named no conflicting candidate."
		return
	}
	message := origin
	message.Type, message.To, message.Commit = messageFinding, []string{owner.Key}, owner.Candidate
	message.Title, message.Severity = fmt.Sprintf("Merge conflict with work that %q builds on", unit.Key), "high"
	message.Body = "This unit's candidate does not merge with the other accepted candidates " + unit.Key + " builds on. " +
		"Conflicting files: " + truncateUTF8(strings.Join(merge.ConflictFiles, ", "), 1500) + ". Change this unit's work so both changes apply."
	message.File = truncateUTF8(merge.ConflictFiles[0], 300)
	graph.add(message)
}
