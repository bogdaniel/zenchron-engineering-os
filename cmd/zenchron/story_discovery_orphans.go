package main

import "strings"

// discoveryTask begins the stored prompt of every discovery run; the story context is added when a worker claims it.
const discoveryTask = "Extract structured, sourced requirements and clarification questions from the story: "

// cancelOrphanDiscoveries cancels queued discovery runs that no story pass references. Such a run is left when the
// control plane stops after queueing it and before recording its pass (#651): it would receive no story context and
// its result could never be admitted, so it would only spend worker capacity. Runs already claimed are left alone;
// admission still ignores them. Stories are read before runs, keeping the stories-then-runs lock order.
func (store *storyStore) cancelOrphanDiscoveries() []string {
	if store == nil || store.runs == nil {
		return nil
	}
	recorded := map[string]bool{}
	store.mu.Lock()
	for _, item := range store.items {
		for _, pass := range item.Discoveries {
			recorded[pass.RunID] = true
		}
	}
	store.mu.Unlock()
	var orphans []string
	store.runs.mu.Lock()
	for id, run := range store.runs.items {
		if run.Status == "queued" && run.GraphID == "" && strings.HasPrefix(run.Prompt, discoveryTask) && !recorded[id] {
			orphans = append(orphans, id)
		}
	}
	store.runs.mu.Unlock()
	var cancelled []string
	for _, id := range orphans {
		if _, status, _ := store.runs.cancelRun(id); status == 0 {
			cancelled = append(cancelled, id)
		}
	}
	return cancelled
}
