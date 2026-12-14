package main

import (
	"slices"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// carriedFindings are a recovered graph's unresolved producer findings, for the graph that recovers it (#992): each
// finding addressed to a producer after that producer's last handoff, not withdrawn, kept verbatim and addressed to
// the same producer keys the recovery plan still has. Their provenance is the first note, so the note bound keeps it.
func carriedFindings(recovered, successor *workGraph) []graphMessage {
	var carried []graphMessage
	for index, message := range recovered.Messages {
		if message.Type != messageFinding || message.ReviewCommentWithdrawn {
			continue
		}
		var to []string
		for _, key := range message.To {
			previous, current := recovered.unit(key), successor.unit(key)
			if previous != nil && current != nil && current.Kind == unitProduce && index >= previous.HandoffAt {
				to = append(to, key)
			}
		}
		if len(to) == 0 {
			continue
		}
		copied := message
		copied.To = to
		copied.Notes = append([]string{"Carried from work graph " + recovered.ID + " message " + message.ID +
			" by its recovery (#992)."}, slices.Clone(message.Notes)...)
		carried = append(carried, copied)
	}
	return carried
}

// integrationUnit is the graph's integrate unit, or nil for a plan without one.
func (graph *workGraph) integrationUnit() *workUnit {
	for index := range graph.Units {
		if graph.Units[index].Kind == unitIntegrate {
			return &graph.Units[index]
		}
	}
	return nil
}

// deliveryOfLocked is the pull request a graph continues (#988): its own, or for a recovery the recovered graph's,
// extended by the runs this graph has already published to it (#992). It requires the graph lock.
func (store *workGraphStore) deliveryOfLocked(graph *workGraph, runs map[string]agentRun) (graphDelivery, bool) {
	integrate := graph.integrationUnit()
	if integrate == nil {
		return graphDelivery{}, false
	}
	if delivery, found := graph.delivery(integrate, runs); found {
		return delivery, true
	}
	if graph.RecoversGraphID == "" {
		return graphDelivery{}, false
	}
	recovered := store.findGraphLocked(graph.RecoversGraphID)
	if recovered == nil {
		return graphDelivery{}, false
	}
	delivery, found := store.deliveryOfLocked(recovered, store.runs.unitRuns(recovered.ID))
	if !found {
		return delivery, false
	}
	for _, id := range integrate.RunIDs {
		if run, exists := runs[id]; exists && run.Publication == publicationPublished && run.DeliveryRunID == delivery.opener.ID {
			delivery.head = run
		}
	}
	return delivery, true
}

// headInput is the published head a run continues, as a merge input.
func (delivery graphDelivery) headInput() workerapi.MergeInput {
	return workerapi.MergeInput{Branch: delivery.head.Branch, Commit: delivery.head.CommitSHA}
}

// recoveryProblemLocked refuses a recovery that would not continue the newest state of its delivery (#992): the
// recovered graph must be a failed or cancelled graph of the objective that no other graph already recovers, so a
// second recovery cannot fall back to a stale delivery head or drop the first recovery's findings. A producer the plan
// reuses through from_run may not be one a carried finding addresses: admitting its older candidate would count the
// finding as resolved. It sets recovered when the recovery is allowed. It requires the graph lock.
func (store *workGraphStore) recoveryProblemLocked(objectiveID string, plan planProposal, recovered **workGraph) string {
	graph := store.findGraphLocked(plan.RecoversGraphID)
	if graph == nil || graph.ObjectiveID != objectiveID || graph.Status != graphFailed && graph.Status != graphCancelled {
		return "the plan recovers a work graph that is not a failed or cancelled graph of this objective"
	}
	if successor := store.successorLocked(graph.ID); successor != "" {
		return "work graph " + graph.ID + " was already recovered by " + successor + "; recover that graph instead"
	}
	successor := &workGraph{ID: graph.ID}
	for _, unit := range plan.Units {
		successor.Units = append(successor.Units, workUnit{planUnit: unit})
	}
	for _, finding := range carriedFindings(graph, successor) {
		for _, key := range finding.To {
			if unit := successor.unit(key); unit != nil && unit.FromRun != "" {
				return "unit " + key + " reuses an earlier candidate through from_run, but an unresolved finding addresses it; run it again"
			}
		}
	}
	*recovered = graph
	return ""
}

// successorLocked is the graph that recovers id, or "" when none does. It requires the graph lock.
func (store *workGraphStore) successorLocked(id string) string {
	for _, graph := range store.graphs {
		if graph.RecoversGraphID == id {
			return graph.ID
		}
	}
	for archivedID, entry := range store.archived {
		if entry.RecoversGraphID == id {
			return archivedID
		}
	}
	return ""
}
