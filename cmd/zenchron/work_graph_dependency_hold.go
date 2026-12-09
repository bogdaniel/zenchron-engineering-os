package main

// heldGraphsLocked returns the unfinished graphs whose item has a dependency that is not completed, or whose plan froze
// knowledge withdrawn for security (securityHoldLocked, #824). Their queued runs
// are not leased and their frontier is not dispatched until the dependency completes again; running work finishes.
// The caller holds store.mu; objectives are read under it, keeping the graphs-then-objectives lock order.
func (store *workGraphStore) heldGraphsLocked() map[string]struct{} {
	held := map[string]struct{}{}
	for id, graph := range store.graphs {
		if graph.Status == graphCompleted || graph.Status == graphCancelled || graph.Status == graphFailed {
			continue
		}
		if item, exists := store.objectives.get(graph.ObjectiveID); exists && store.unresolvedDependency(item) != "" ||
			store.securityHoldLocked(graph) != "" {
			held[id] = struct{}{}
		}
	}
	return held
}
