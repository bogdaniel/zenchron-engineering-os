package main

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
)

// mergePrerequisite is a work item the merged candidate's item waited for, and how it was met at the merge (#1043).
type mergePrerequisite struct {
	ItemID string `json:"item_id"`
	// PullRequestURL is empty for an item a person completed without a Zenchron pull request.
	PullRequestURL string `json:"pull_request_url,omitempty"`
	// MergeCommit comes from the item's governed delivery, when one is recorded.
	MergeCommit string `json:"merge_commit,omitempty"`
}

// pendingPrerequisite is a completed prerequisite whose only evidence of delivery is the pull request Zenchron
// published for it: opener is the run that opened that pull request.
type pendingPrerequisite struct {
	item   objective
	opener agentRun
}

// maxPrerequisiteReads bounds the GitHub reads one merge makes for its prerequisites' pull requests.
// ponytail: refuses a merge waiting on more than 50 unrecorded prerequisite pull requests; page the reads if a product
// needs wider fan-in.
const maxPrerequisiteReads = 50

// mergePrerequisites checks the pull request Zenchron published as pull.Number before it merges: its candidate is not
// stale (#632), it targets its candidate's base, and every work item its item waits for is completed and, when Zenchron
// published a pull request for it, merged (#1043). It returns the prerequisites met, or a refusal and its HTTP status.
// A pull request Zenchron did not publish has none. It takes store locks itself and reads GitHub with none held.
func (registry *workerRegistry) mergePrerequisites(ctx context.Context, owner, repository string, pull gitHubPullRequest) ([]mergePrerequisite, string, int) {
	if registry.runs == nil {
		return nil, "", 0
	}
	run, found := registry.runs.runForPullRequest("github.com/"+owner+"/"+repository, pull.Number)
	if !found {
		return nil, "", 0
	}
	if problem := registry.runs.staleCandidate(run); problem != "" {
		return nil, problem, http.StatusConflict
	}
	if run.BaseBranch != "" && pull.Base.Ref != run.BaseBranch {
		return nil, fmt.Sprintf("the pull request targets %s, not its candidate's base %s; Zenchron does not merge a stacked or "+
			"retargeted candidate it never verified on that branch", cmp.Or(pull.Base.Ref, "no branch"), run.BaseBranch), http.StatusConflict
	}
	if run.GraphID == "" || registry.runs.graphs == nil {
		return nil, "", 0
	}
	met, pending, problem := registry.runs.graphs.prerequisitesOf(run)
	if problem != "" {
		return nil, problem, http.StatusConflict
	}
	if len(pending) > maxPrerequisiteReads {
		return nil, fmt.Sprintf("%d prerequisite pull requests would have to be read; record their deliveries first", len(pending)), http.StatusConflict
	}
	for _, waiting := range pending {
		prerequisiteOwner, name, _ := githubRepositoryParts(waiting.opener.Repository)
		number := waiting.opener.PullRequestNumber
		state, err := registry.github.pullRequest(ctx, prerequisiteOwner, name, number)
		if err != nil {
			return nil, fmt.Sprintf("the state of prerequisite %s's pull request #%d is unavailable (%s); nothing was merged",
				strconv.Quote(waiting.item.Title), number, gitHubFailureDetail(err)), http.StatusBadGateway
		}
		if state.MergedAt == nil {
			return nil, fmt.Sprintf("prerequisite %s's pull request #%d is not merged", strconv.Quote(waiting.item.Title), number), http.StatusConflict
		}
		// Merged elsewhere, such as into a side or stack branch, its change is not on the base this candidate merges into.
		base := waiting.opener.BaseBranch
		if sameRepository(waiting.opener.Repository, run.Repository) {
			base = run.BaseBranch
		}
		if base == "" || state.Base.Ref != base {
			return nil, fmt.Sprintf("prerequisite %s's pull request #%d was merged into %s, not %s", strconv.Quote(waiting.item.Title),
				number, cmp.Or(state.Base.Ref, "no branch"), cmp.Or(base, "a known base")), http.StatusConflict
		}
		met = append(met, mergePrerequisite{ItemID: waiting.item.ID, PullRequestURL: waiting.opener.PullRequestURL})
	}
	return met, "", 0
}

// prerequisitesOf returns what the item of a WorkGraph run waits for: each item that it or an ancestor depends on, with
// that item's descendants. An item with a governed delivery, or one for which Zenchron published no pull request in its
// current scope, is met; the others are pending until GitHub reports their pull request merged. Anything missing,
// open, unreadable or ambiguous refuses. Locks: graphs, then objectives or runs, as elsewhere.
func (store *workGraphStore) prerequisitesOf(run agentRun) ([]mergePrerequisite, []pendingPrerequisite, string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	graph := store.findGraphLocked(run.GraphID)
	if graph == nil {
		return nil, nil, "the work graph of this candidate cannot be read, so its prerequisites are unknown"
	}
	items, problem := store.objectives.prerequisiteItems(graph.ObjectiveID)
	if problem != "" {
		return nil, nil, problem
	}
	var met []mergePrerequisite
	var pending []pendingPrerequisite
	for _, item := range items {
		if item.Delivery != nil {
			deliveryGraph := store.findGraphLocked(item.Delivery.GraphID)
			if deliveryGraph == nil || deliveryGraph.ObjectiveID != item.ID || deliveryGraph.Repository == "" ||
				deliveryGraph.BaseBranch == "" || run.Repository == "" {
				return nil, nil, "the target branch of prerequisite " + strconv.Quote(item.Title) + "'s delivery is unknown"
			}
			if sameRepository(deliveryGraph.Repository, run.Repository) && deliveryGraph.BaseBranch != run.BaseBranch {
				return nil, nil, fmt.Sprintf("prerequisite %s was delivered to %s, not candidate target %s", strconv.Quote(item.Title),
					deliveryGraph.BaseBranch, cmp.Or(run.BaseBranch, "an unknown branch"))
			}
			met = append(met, mergePrerequisite{ItemID: item.ID, PullRequestURL: item.Delivery.PullRequestURL, MergeCommit: item.Delivery.MergeCommit})
			continue
		}
		opener, problem, published := store.currentPullRequestLocked(item)
		if problem != "" {
			return nil, nil, problem
		}
		if !published {
			met = append(met, mergePrerequisite{ItemID: item.ID})
			continue
		}
		pending = append(pending, pendingPrerequisite{item: item, opener: opener})
	}
	return met, pending, ""
}

// currentPullRequestLocked returns the run that opened the pull request Zenchron published for item in its current
// scope (graphs planned at or after its ScopeRevision, as delivery reconciliation counts them), if any. Two different
// pull requests are ambiguous and refuse. It requires the graph lock.
func (store *workGraphStore) currentPullRequestLocked(item objective) (agentRun, string, bool) {
	var opener agentRun
	found := false
	for _, plan := range store.plans[item.ID] {
		if plan.GraphID == "" || plan.ObjectiveRevision < item.ScopeRevision {
			continue
		}
		graph := store.findGraphLocked(plan.GraphID)
		if graph == nil {
			return agentRun{}, fmt.Sprintf("work graph %s of prerequisite %s cannot be read, so its pull request is unknown",
				plan.GraphID, strconv.Quote(item.Title)), false
		}
		delivery, problem, published := store.deliveryOfLocked(graph, store.runs.unitRuns(graph.ID))
		switch {
		case problem != "":
			return agentRun{}, "prerequisite " + strconv.Quote(item.Title) + ": " + problem, false
		case !published || found && delivery.opener.ID == opener.ID:
			continue
		case found:
			return agentRun{}, fmt.Sprintf("prerequisite %s has two pull requests in its current scope (%s and %s); a governed "+
				"merge of one records which delivered it", strconv.Quote(item.Title), opener.PullRequestURL, delivery.opener.PullRequestURL), false
		}
		opener, found = delivery.opener, true
	}
	if _, _, isGitHub := githubRepositoryParts(opener.Repository); found && !isGitHub {
		return agentRun{}, "prerequisite " + strconv.Quote(item.Title) + "'s pull request is not on GitHub, so its state is unknown", false
	}
	return opener, "", found
}

// prerequisiteItems returns the items id waits for before its delivery merges (#1043): those it and its ancestors
// depend on, each with its descendants, every one of which must exist and be completed.
func (store *objectiveStore) prerequisiteItems(id string) ([]objective, string) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	item, exists := store.items[id]
	if !exists {
		return nil, "the work item of this candidate is unavailable, so its prerequisites are unknown"
	}
	var dependencies []string
	for depth := 0; ; depth++ {
		dependencies = append(dependencies, item.DependsOn...)
		if item.ParentID == "" {
			break
		}
		parent, exists := store.items[item.ParentID]
		if !exists || depth >= maxHierarchyDepth {
			return nil, "an ancestor of this candidate's work item is unavailable, so its prerequisites are unknown"
		}
		item = parent
	}
	var items []objective
	seen := map[string]bool{}
	for _, dependency := range dependencies {
		if problem := store.appendPrerequisiteLocked(dependency, 0, seen, &items); problem != "" {
			return nil, problem
		}
	}
	return items, ""
}

// appendPrerequisiteLocked appends item id and its descendants to items, once each, or names the first one that is
// missing or not completed. It requires the objective lock.
// ponytail: scans every item per level, fine for a product's few thousand items; index children if that grows.
func (store *objectiveStore) appendPrerequisiteLocked(id string, depth int, seen map[string]bool, items *[]objective) string {
	if seen[id] {
		return ""
	}
	seen[id] = true
	item, exists := store.items[id]
	switch {
	case !exists || depth > maxHierarchyDepth:
		return "prerequisite work item " + id + " is unavailable"
	case item.Status != "completed":
		return "prerequisite " + strconv.Quote(item.Title) + " is not completed"
	}
	*items = append(*items, item)
	for _, dependency := range item.DependsOn {
		if problem := store.appendPrerequisiteLocked(dependency, depth+1, seen, items); problem != "" {
			return problem
		}
	}
	var children []string
	for _, child := range store.items {
		if child.ParentID == id {
			children = append(children, child.ID)
		}
	}
	slices.Sort(children)
	for _, child := range children {
		if problem := store.appendPrerequisiteLocked(child, depth+1, seen, items); problem != "" {
			return problem
		}
	}
	return ""
}
