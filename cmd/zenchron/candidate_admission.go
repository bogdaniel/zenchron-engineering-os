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

// admissionProblems checks every produce unit that admits an existing candidate.
func (store *agentRunStore) admissionProblems(access requestAccess, proposal planProposal, repository string) []string {
	var problems []string
	for _, unit := range proposal.Units {
		if unit.FromRun == "" {
			continue
		}
		if _, problem := store.admittedSource(access, unit.FromRun, repository); problem != "" {
			problems = append(problems, "unit "+unit.Key+": "+problem)
		}
	}
	return problems
}

// admitCandidate starts a produce unit's first run on the admitted candidate's branch, so finished work is reviewed
// and remediated instead of regenerated. It reports why the unit cannot start when the candidate is gone.
func (store *workGraphStore) admitCandidate(graph *workGraph, unit *workUnit, item *agentRun) string {
	source, exists := store.runs.get(unit.FromRun)
	if !exists || !sameRepository(source.Repository, graph.Repository) || source.Status != "succeeded" ||
		!fullGitSHA(source.CommitSHA) {
		return "The admitted candidate run is unavailable or has no finished commit in this repository."
	}
	item.BaseBranch = source.Branch
	item.Prompt = truncateUTF8(item.Prompt+"\n\nThis unit admits the existing candidate "+source.CommitSHA+" (run "+source.ID+
		"), already checked out on your branch. Keep its work. Change only what the acceptance criteria and any findings "+
		"require, and hand off the resulting commit.", 5000)
	return ""
}
