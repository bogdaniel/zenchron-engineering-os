package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// maxConflictFiles bounds how many conflicting paths an integration run reports.
const maxConflictFiles = 50

// typedResult returns the content of the last fenced block labelled with the result fence in an agent's
// final message. The worker does not interpret it; the control plane validates it.
func typedResult(output string) string {
	_, block, found := strings.CutLast(output, "```"+workerapi.ResultFence)
	if !found {
		return ""
	}
	block, _, closed := strings.Cut(block, "```")
	if block = strings.TrimSpace(block); !closed || len(block) > workerapi.MaxResultSize {
		return ""
	}
	return block
}

// integrate executes an integration run: it merges the admitted candidates into the run's worktree in
// the order given, without a model. A combined candidate then goes through the same commit, verification, and push
// as any run.
func (runner *agentRunner) integrate(
	ctx context.Context, command workerapi.AgentRunCommand, project discoveredProject, workspace runWorkspace,
	result workerapi.AgentRunResult, reporter *progressReporter,
) workerapi.AgentRunResult {
	gitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runner.limits.gitStage)
	defer cancel()
	merged, ok := runner.mergeCandidates(gitCtx, workspace.path, command.Merge, &result, reporter)
	if !ok {
		return result
	}
	if cancelled, _ := reporter.state(); cancelled {
		return cancelledRun(result)
	}
	diff, truncated, err := collectAgentRunDiff(gitCtx, workspace.path, cmp.Or(result.BaseCommit, command.BaseBranch))
	if err != nil {
		return failed(result, workerapi.TerminationWorkerError, "Could not collect the integrated diff.")
	}
	result.Diff, result.DiffTruncated = &diff, truncated
	result.Output = fmt.Sprintf("Combined %d admitted candidate(s) with Git.", merged)
	result.TerminationReason = workerapi.TerminationCompleted
	return runner.deliver(ctx, gitCtx, command, project, workspace, result, reporter)
}

// buildOnUpstream merges the accepted upstream candidates a producer builds on before its provider starts, and moves
// the run's base to the commit that combines them, so the run's diff and candidate hold only its own work. A later
// attempt in the same worktree finds them merged already and merges nothing.
func (runner *agentRunner) buildOnUpstream(
	ctx context.Context, worktree string, inputs []workerapi.MergeInput, result *workerapi.AgentRunResult, reporter *progressReporter,
) bool {
	gitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runner.limits.gitStage)
	defer cancel()
	if result.BaseCommit == "" {
		*result = failed(*result, workerapi.TerminationWorkerError, "Could not read the run's base before combining the upstream candidates.")
		return false
	}
	if _, ok := runner.mergeCandidates(gitCtx, worktree, inputs, result, reporter); !ok {
		return false
	}
	combined, err := combiningCommit(gitCtx, worktree, result.BaseCommit, inputs)
	if err != nil {
		*result = failed(*result, workerapi.TerminationWorkerError, "Could not find the commit that combines the upstream candidates.")
		return false
	}
	result.BaseCommit, result.Result = combined, ""
	return true
}

// combiningCommit returns the oldest commit on HEAD's first-parent line after base that contains every input, or
// base itself when it already does.
func combiningCommit(ctx context.Context, worktree, base string, inputs []workerapi.MergeInput) (string, error) {
	line, err := gitOutput(ctx, "-C", worktree, "rev-list", "--first-parent", "--reverse", base+"..HEAD")
	if err != nil {
		return "", err
	}
	for _, commit := range append([]string{base}, strings.Fields(line)...) {
		if containsAll(ctx, worktree, commit, inputs) {
			return commit, nil
		}
	}
	return "", fmt.Errorf("no commit after %s contains every upstream candidate", base)
}

func containsAll(ctx context.Context, worktree, commit string, inputs []workerapi.MergeInput) bool {
	for _, input := range inputs {
		if gitCommand(ctx, "-C", worktree, "merge-base", "--is-ancestor", input.Commit, commit).Run() != nil {
			return false
		}
	}
	return true
}

// mergeCandidates merges inputs into the worktree in order. Every input must still be the exact commit the control
// plane admitted, and a conflict stops with nothing dropped: the conflicting merge is aborted and reported. On
// failure it sets the failed result and returns false; otherwise it returns how many inputs it merged.
func (runner *agentRunner) mergeCandidates(
	gitCtx context.Context, worktree string, inputs []workerapi.MergeInput, result *workerapi.AgentRunResult, reporter *progressReporter,
) (int, bool) {
	var merge workerapi.MergeResult
	report := func() string {
		// A list of branch names, commits, and paths always encodes.
		encoded, _ := json.Marshal(map[string]workerapi.MergeResult{"integration": merge})
		return string(encoded)
	}
	stop := func(reason, message string) (int, bool) {
		*result = failed(*result, reason, message)
		return 0, false
	}
	for _, input := range inputs {
		tip, err := gitOutput(gitCtx, "-C", worktree, "rev-parse", "--verify", "--quiet", "refs/heads/"+input.Branch+"^{commit}")
		if err != nil || strings.TrimSpace(tip) != input.Commit {
			merge.Stale = append(merge.Stale, input.Branch)
		}
	}
	if len(merge.Stale) > 0 {
		result.Result = report()
		return stop(workerapi.TerminationWorkerError, "An input branch no longer points at its admitted commit.")
	}
	// An attempt that was interrupted in the middle of a merge leaves it in the worktree; start clean.
	if _, err := gitOutput(gitCtx, "-C", worktree, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); err == nil {
		if _, err := gitOutput(gitCtx, "-C", worktree, "merge", "--abort"); err != nil {
			return stop(workerapi.TerminationWorkerError, "An interrupted merge could not be cleared from the worktree.")
		}
	}
	for _, input := range inputs {
		arguments := append([]string{"-C", worktree}, agentIdentity...)
		mergeCommand := gitCommand(gitCtx, append(arguments, "merge", "--no-ff", "--no-edit", "-m", "Integrate "+input.Branch, input.Commit)...)
		mergeCommand.Stdout, mergeCommand.Stderr = io.Discard, io.Discard
		if err := mergeCommand.Run(); err != nil {
			conflicts, _ := gitOutput(gitCtx, "-C", worktree, "diff", "--name-only", "-z", "--diff-filter=U")
			merge.ConflictBranch = input.Branch
			if conflicts != "" {
				merge.ConflictFiles = strings.Split(strings.TrimSuffix(conflicts, "\x00"), "\x00")
			}
			merge.ConflictFiles = merge.ConflictFiles[:min(len(merge.ConflictFiles), maxConflictFiles)]
			_, abortErr := gitOutput(gitCtx, "-C", worktree, "merge", "--abort")
			if abortErr != nil || len(merge.ConflictFiles) == 0 {
				// Git failed for another reason than a conflict, such as a timeout; no producer is blamed for it.
				return stop(workerapi.TerminationWorkerError, "Git could not merge an admitted candidate; see the worker log.")
			}
			reporter.emit("error", "Merge conflict in "+input.Branch)
			result.Result = report()
			return stop(workerapi.TerminationMergeConflict, "Admitted candidates conflict; the conflicting merge was aborted.")
		}
		merge.Merged = append(merge.Merged, input)
		reporter.emit("status", fmt.Sprintf("Merged %s from %s", input.Commit[:min(12, len(input.Commit))], input.Branch))
	}
	result.Result = report()
	return len(merge.Merged), true
}
