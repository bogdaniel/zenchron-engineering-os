package main

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	maxUnitOwns      = 32
	maxOwnedPathSize = 200
)

// ownsProblem says why a unit's owned paths are malformed (#797). Owned paths are repository-relative files or
// directories, optionally with path.Match wildcards; only a produce unit changes files, so only it may own any.
func ownsProblem(unit planUnit) string {
	if len(unit.Owns) == 0 {
		return ""
	}
	if unit.Kind != unitProduce {
		return fmt.Sprintf("unit %q: only a produce unit owns paths", unit.Key)
	}
	if len(unit.Owns) > maxUnitOwns {
		return fmt.Sprintf("unit %q may own at most %d paths", unit.Key, maxUnitOwns)
	}
	for _, owned := range unit.Owns {
		trimmed := strings.TrimSuffix(owned, "/")
		_, patternErr := path.Match(trimmed, "")
		if trimmed == "" || len(owned) > maxOwnedPathSize || patternErr != nil || path.Clean(trimmed) != trimmed ||
			strings.HasPrefix(trimmed, "/") || trimmed == ".." || strings.HasPrefix(trimmed, "../") {
			return fmt.Sprintf("unit %q owns %q, which is not a clean repository-relative path or pattern of at most %d bytes",
				unit.Key, owned, maxOwnedPathSize)
		}
	}
	return ""
}

// ownershipProblems refuses two produce units that may run concurrently, neither depending on the other, while
// owning the same path (#797): their candidates would conflict at integration. Undeclared ownership is not checked.
func (proposal *planProposal) ownershipProblems(units map[string]planUnit) []string {
	var problems []string
	for first, a := range proposal.Units {
		for _, b := range proposal.Units[first+1:] {
			if len(a.Owns) == 0 || len(b.Owns) == 0 || reaches(units, a.Key, b.Key) || reaches(units, b.Key, a.Key) {
				continue
			}
			if shared, overlap := sharedOwnedPath(a.Owns, b.Owns); overlap {
				problems = append(problems, fmt.Sprintf("produce units %q and %q may run concurrently and both own %q; "+
					"order them with depends_on or give the path to one of them", a.Key, b.Key, shared))
			}
		}
	}
	return problems
}

// undeclaredOwnershipProblems refuses concurrent producers of a planner's or an operator's plan unless both declare
// what they own: independence that cannot be checked is not assumed, and the planner orders them with depends_on
// instead (#54). Checked when such a plan is proposed and again at approval (currentProposalProblems). Plans compiled
// from a workflow are exempt until the workflow builder can edit a node's owns, so saved workflows keep compiling.
func (proposal *planProposal) undeclaredOwnershipProblems() []string {
	units := make(map[string]planUnit, len(proposal.Units))
	for _, unit := range proposal.Units {
		units[unit.Key] = unit
	}
	var problems []string
	for first, a := range proposal.Units {
		for _, b := range proposal.Units[first+1:] {
			if a.Kind != unitProduce || b.Kind != unitProduce || len(a.Owns) > 0 && len(b.Owns) > 0 ||
				reaches(units, a.Key, b.Key) || reaches(units, b.Key, a.Key) {
				continue
			}
			problems = append(problems, fmt.Sprintf("produce units %q and %q may run concurrently but do not both "+
				"declare owns; declare the paths each changes or order them with depends_on", a.Key, b.Key))
		}
	}
	return problems
}

// currentProposalProblems re-runs, against the rules in force now, the proposal-time checks problems() leaves out,
// so a planner or operator plan proposed before a rule existed cannot bypass it at approval (#817). Plans compiled
// from a workflow are exempt; compiledParallel keeps their undeclared producers from running concurrently instead.
func (plan objectivePlan) currentProposalProblems() []string {
	if plan.WorkflowMode == workflowModeCompiled {
		return nil
	}
	problems := plan.undeclaredOwnershipProblems()
	if problem := plan.shapeProblem(); problem != "" {
		problems = append(problems, problem)
	}
	return problems
}

// approvalProposalProblems is currentProposalProblems at approval; a plan proposed before recommendations were
// recorded is judged against the recommendation its facts give now.
// The caller holds store.mu.
func (store *workGraphStore) approvalProposalProblems(plan objectivePlan, access requestAccess) []string {
	if plan.RecommendedStrategy == "" {
		plan.RecommendedStrategy, plan.RecommendedStrategyReason = recommendStrategy(len(plan.RequirementRefs),
			store.visibleRepositoryOutcomesLocked(access, plan.Repository))
	}
	return plan.currentProposalProblems()
}

// graphParallel is the concurrency a new graph of the plan may use: a compiled plan whose concurrent producers do not
// both declare owns keeps compiling, but runs one unit at a time, so no unchecked producers run in parallel (#817).
func (plan objectivePlan) graphParallel() int {
	if plan.WorkflowMode == workflowModeCompiled && len(plan.undeclaredOwnershipProblems()) > 0 {
		return 1
	}
	return plan.MaxParallel
}

// sharedOwnedPath returns a path of first that overlaps one of second: the same path, one matching the other's
// pattern, or one inside the other's directory.
// ponytail: pattern-against-pattern overlap is only detected when one pattern matches the other literally
// (docs/*.md vs docs/a*.md is missed); intersect the patterns if planners start relying on overlapping wildcards.
func sharedOwnedPath(first, second []string) (string, bool) {
	for _, a := range first {
		for _, b := range second {
			if ownedPathsOverlap(strings.TrimSuffix(a, "/"), strings.TrimSuffix(b, "/")) {
				return a, true
			}
		}
	}
	return "", false
}

func ownedPathsOverlap(a, b string) bool {
	// "." owns the whole repository.
	if a == "." || b == "." {
		return true
	}
	matches := func(pattern, name string) bool {
		// A pattern that is not a prefix of name's directories can still match one of them.
		for candidate := name; candidate != "."; candidate = path.Dir(candidate) {
			if matched, _ := path.Match(pattern, candidate); matched {
				return true
			}
		}
		return false
	}
	return matches(a, b) || matches(b, a)
}

// reviewerWorkspaceProblems refuses a plan whose reviewers could not inspect their candidate on the graph's worker
// (#794): a review runs Git and checks in a run worktree, which needs the reviewer's provider ready and able to run
// sandboxed commands there.
func reviewerWorkspaceProblems(worker workerRecord, proposal planProposal, profiles map[string]agentProfile) []string {
	var problems []string
	for _, unit := range proposal.Units {
		// A producer must be able to change files where it runs. A provider the worker reports as unable, such as a
		// native endpoint not declared tool-capable, is refused; one available model is not an implementer (#256 K6).
		// A native producer must be reported and capable; a CLI producer keeps its earlier, unchecked behaviour.
		if unit.Kind == unitProduce {
			profile := profiles[unit.AgentID]
			capable := slices.ContainsFunc(worker.Providers, func(status workerapi.ProviderStatus) bool {
				return status.ID == profile.Provider && !status.NoFileEdits
			})
			incapable := slices.ContainsFunc(worker.Providers, func(status workerapi.ProviderStatus) bool {
				return status.ID == profile.Provider && status.NoFileEdits
			})
			if incapable || workerapi.IsNativeProvider(profile.Provider) && !capable {
				problems = append(problems, fmt.Sprintf("produce unit %q: %q's provider %s cannot change files on "+
					"worker %s", unit.Key, profile.Name, profile.Provider, worker.Name))
			}
			continue
		}
		if unit.Kind != unitReview {
			continue
		}
		profile := profiles[unit.AgentID]
		if slices.ContainsFunc(worker.Providers, func(status workerapi.ProviderStatus) bool {
			return status.ID == profile.Provider && status.Ready && status.SandboxedCommands
		}) {
			continue
		}
		problems = append(problems, fmt.Sprintf("review unit %q: %q needs provider %s ready with sandboxed commands on "+
			"worker %s to run Git and checks in the candidate's worktree", unit.Key, profile.Name, profile.Provider, worker.Name))
	}
	return problems
}
