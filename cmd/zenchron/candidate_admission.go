package main

import "fmt"

// admittedSource returns the run whose candidate a produce unit admits (#723). Only a finished run with a commit, in
// the plan's repository and visible to the caller, can be continued; anything else would let a plan build on work
// nobody can inspect.
func (store *agentRunStore) admittedSource(access requestAccess, runID, repository string) (agentRun, string) {
	run, exists := store.get(runID)
	switch {
	case !exists || !access.allows(run.Repository):
		return agentRun{}, fmt.Sprintf("admitted run %s does not exist", shortCommit(runID))
	case !sameRepository(run.Repository, repository):
		return agentRun{}, fmt.Sprintf("admitted run %s belongs to another repository", shortCommit(runID))
	case run.Status != "succeeded" || !fullGitSHA(run.CommitSHA):
		return agentRun{}, fmt.Sprintf("admitted run %s has no finished candidate commit", shortCommit(runID))
	}
	return run, ""
}

// admissionProblems checks every produce unit that admits an existing candidate. A work item created to admit one
// run (admitted is its admitted_run) may admit only that run.
func (store *agentRunStore) admissionProblems(access requestAccess, proposal planProposal, repository, admitted string) []string {
	var problems []string
	for _, unit := range proposal.Units {
		if unit.FromRun == "" {
			continue
		}
		if admitted != "" && unit.FromRun != admitted {
			problems = append(problems, "unit "+unit.Key+": this work item admits run "+shortCommit(admitted)+", not another run")
			continue
		}
		if _, problem := store.admittedSource(access, unit.FromRun, repository); problem != "" {
			problems = append(problems, "unit "+unit.Key+": "+problem)
		}
	}
	return problems
}

// admitCandidate makes a produce unit's first run start from the graph's pinned base with the admitted candidate's
// changes applied by the worker, so finished work is reviewed and remediated on the current base instead of
// regenerated, and a conflict with newer work is resolved by the agent rather than left for integration. It reports
// why the unit cannot start when the candidate is gone.
func (store *workGraphStore) admitCandidate(graph *workGraph, unit *workUnit, item *agentRun) string {
	source, exists := store.runs.get(unit.FromRun)
	if !exists || !sameRepository(source.Repository, graph.Repository) || source.Status != "succeeded" ||
		!fullGitSHA(source.CommitSHA) {
		return "The admitted candidate run is unavailable or has no finished commit in this repository."
	}
	item.AdmitCommit = source.CommitSHA
	item.Prompt = truncateUTF8(item.Prompt+"\n\nThis unit admits the existing candidate "+source.CommitSHA+" (run "+source.ID+
		"). The worker has applied its changes to your branch, on the current base, before you start; a file that "+
		"conflicted with newer work contains Git conflict markers. Resolve them keeping both intents, keep the "+
		"candidate's work, and change only what the acceptance criteria and any findings require.", 5000)
	return ""
}
