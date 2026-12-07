package main

import (
	"log"
	"maps"
	"time"
)

// objectiveDelivery records the governed merge that delivered an item's current scope (#721). It is separate from
// Acceptance: delivery is a fact Zenchron observed, acceptance is a person's decision.
type objectiveDelivery struct {
	RunID          string    `json:"run_id"`
	GraphID        string    `json:"graph_id"`
	PullRequestURL string    `json:"pull_request_url"`
	MergeCommit    string    `json:"merge_commit"`
	MergedBy       string    `json:"merged_by"`
	MergedAt       time.Time `json:"merged_at"`
	RecordedAt     time.Time `json:"recorded_at"`
}

type mergedCandidate struct {
	run       agentRun
	objective string
	revision  int
}

// reconcileDeliveries marks each item delivered whose current-scope WorkGraph candidate was merged through
// Zenchron. It is idempotent: an item that already records a delivery is never changed again, so a person who
// reopens delivered work is not overruled. It runs after every merge and in the background, so a merge recorded
// before an interruption is reconciled after restart.
//
// ponytail: scans every run on each merge and background tick; fine for thousands of runs, index merged runs by
// graph if this grows.
func (store *objectiveStore) reconcileDeliveries() {
	if store.runs == nil || store.runs.graphs == nil {
		return
	}
	store.markDelivered()
	// #734: every saved delivery's browser-evidenced criteria are regression obligations. They are derived on each pass,
	// with no lock held, from the delivered items themselves, so a failed obligation save is retried and deliveries made
	// before obligations existed are covered; obligations already known are skipped.
	// ponytail: rereads each delivered item's graph and diff every pass; record which deliveries are done if that grows.
	for _, item := range store.deliveredItems() {
		if run, exists := store.runs.get(item.Delivery.RunID); exists {
			store.obligations.add(store.runs.graphs.obligationsFromDelivery(run, item))
		}
	}
}

// deliveredItems returns the items that record a governed delivery.
func (store *objectiveStore) deliveredItems() []objective {
	store.mu.RLock()
	defer store.mu.RUnlock()
	var items []objective
	for _, item := range store.items {
		if item.Delivery != nil {
			items = append(items, item)
		}
	}
	return items
}

type deliveredCandidate struct {
	run  agentRun
	item objective
}

// markDelivered records the deliveries of merged candidates and returns those it saved.
func (store *objectiveStore) markDelivered() []deliveredCandidate {
	store.runs.mu.Lock()
	var merged []agentRun
	for _, run := range store.runs.items {
		if run.MergeAudit != nil && run.GraphID != "" {
			merged = append(merged, run)
		}
	}
	store.runs.mu.Unlock()
	if len(merged) == 0 {
		return nil
	}
	graphs := store.runs.graphs
	var candidates []mergedCandidate
	graphs.mu.Lock()
	for _, run := range merged {
		graph := graphs.graphs[run.GraphID]
		if graph == nil {
			continue
		}
		for _, plan := range graphs.plans[graph.ObjectiveID] {
			if plan.GraphID == graph.ID {
				candidates = append(candidates, mergedCandidate{run: run, objective: graph.ObjectiveID, revision: plan.ObjectiveRevision})
			}
		}
	}
	graphs.mu.Unlock()
	store.mu.Lock()
	defer store.mu.Unlock()
	// The whole map is kept: delivery also clears ancestors' acceptance, which a failed save must restore too.
	snapshot := maps.Clone(store.items)
	var delivered []deliveredCandidate
	now := time.Now().UTC()
	for _, candidate := range candidates {
		item, exists := store.items[candidate.objective]
		// A merge planned before the item's last scope change delivered a different scope.
		if !exists || item.Delivery != nil || candidate.revision < item.ScopeRevision {
			continue
		}
		audit := candidate.run.MergeAudit
		item.Delivery = &objectiveDelivery{RunID: candidate.run.ID, GraphID: candidate.run.GraphID,
			PullRequestURL: candidate.run.PullRequestURL, MergeCommit: audit.MergeCommit, MergedBy: audit.By,
			MergedAt: audit.At, RecordedAt: now}
		item.Status, item.Progress = "completed", 100
		item.Revision++
		item.UpdatedAt = now
		store.items[item.ID] = item
		store.clearAncestorAcceptanceLocked(item.ParentID)
		delivered = append(delivered, deliveredCandidate{run: candidate.run, item: item})
	}
	if len(delivered) == 0 {
		return nil
	}
	if err := store.persistLocked(); err != nil {
		store.items = snapshot
		log.Printf("could not persist reconciled deliveries; will retry: %v", err)
		return nil
	}
	return delivered
}

// recordGovernedMerge stores the audit of a merge Zenchron performed for a pull request it published, then reconciles
// the delivery of the item it belongs to. Failures are logged: the merge on GitHub already happened, and the
// background reconciliation retries the delivery once the audit is stored.
func (registry *workerRegistry) recordGovernedMerge(repository string, number int, operator string, grant *deliveryDelegation,
	delegated agentRun, head, mergeCommit string, passedChecks []string) {
	if registry.runs == nil {
		return
	}
	run, record := delegated, mergeRecord{By: operator, HeadSHA: head, MergeCommit: mergeCommit, Checks: passedChecks, At: time.Now().UTC()}
	if grant != nil {
		record.By, record.DelegatedBy, record.GrantProduct = "delegate:"+grant.Delegate, grant.DelegatedBy, delegated.ProjectID
	} else {
		published, found := registry.runs.runForPullRequest("github.com/"+repository, number)
		if !found {
			log.Printf("merged pull request %s#%d was not published by Zenchron; no delivery to reconcile", repository, number)
			return
		}
		run = published
	}
	record.CandidateSHA = run.CommitSHA
	if err := registry.runs.recordMerge(run.ID, record); err != nil {
		log.Printf("merged pull request %d but could not record the merge audit: %v", number, err)
		return
	}
	if registry.runs.graphs != nil && registry.runs.graphs.objectives != nil {
		registry.runs.graphs.objectives.reconcileDeliveries()
	}
}
