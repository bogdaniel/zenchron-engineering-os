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
