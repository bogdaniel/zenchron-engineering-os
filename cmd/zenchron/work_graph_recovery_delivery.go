package main

import (
	"slices"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// carriedFindings are the findings a recovered graph hands to the graph that recovers it (#992, #1025), kept verbatim:
// every finding addressed to a producer after that producer's last handoff and not withdrawn, addressed to the same
// producer keys the recovery plan still has, and every finding obligation with its lineage. An obligation nobody owes
// a pass for (answered, withdrawn or held by #731) is carried without recipients: it starts no remediation, yet the
// successor's candidate still needs finding evidence citing it. Provenance is the first note, so the note bound keeps it.
func carriedFindings(recovered, successor *workGraph) []graphMessage {
	var carried []graphMessage
	for index, message := range recovered.Messages {
		if message.Type != messageFinding {
			continue
		}
		var to []string
		for _, key := range message.To {
			previous, current := recovered.unit(key), successor.unit(key)
			if !message.ReviewCommentWithdrawn && previous != nil && current != nil && current.Kind == unitProduce &&
				index >= previous.HandoffAt {
				to = append(to, key)
			}
		}
		obligation := recovered.obligationOrigin(message) != ""
		if len(to) == 0 && !obligation {
			continue
		}
		copied := message
		copied.To = to
		if obligation {
			copied.Lineage = message.lineage()
		}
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
// extended by the runs this graph has already published to it (#992). A recovery whose ancestry or delivery runs
// cannot be read returns a problem instead of "no delivery", so a run fails closed rather than opening a second pull
// request. It requires the graph lock.
func (store *workGraphStore) deliveryOfLocked(graph *workGraph, runs map[string]agentRun) (graphDelivery, string, bool) {
	integrate := graph.integrationUnit()
	if integrate == nil {
		return graphDelivery{}, "", false
	}
	for _, id := range integrate.RunIDs {
		if _, readable := runs[id]; !readable {
			return graphDelivery{}, "run " + id + " of work graph " + graph.ID + " cannot be read, so its delivery is unknown", false
		}
	}
	if delivery, found := graph.delivery(integrate, runs); found {
		return delivery, "", true
	}
	if graph.RecoversGraphID == "" {
		return graphDelivery{}, "", false
	}
	recovered := store.findGraphLocked(graph.RecoversGraphID)
	if recovered == nil {
		return graphDelivery{}, "the recovered work graph " + graph.RecoversGraphID + " cannot be read, so its delivery is unknown", false
	}
	delivery, problem, found := store.deliveryOfLocked(recovered, store.runs.unitRuns(recovered.ID))
	if problem != "" || !found {
		return delivery, problem, false
	}
	for _, id := range integrate.RunIDs {
		if run := runs[id]; run.Publication == publicationPublished && run.DeliveryRunID == delivery.opener.ID {
			delivery.head = run
		}
	}
	return delivery, "", true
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
func (store *workGraphStore) recoveryProblemLocked(access requestAccess, objectiveID string, project projectRecord,
	plan planProposal, recovered **workGraph) string {
	graph := store.findGraphLocked(plan.RecoversGraphID)
	if graph == nil || graph.ObjectiveID != objectiveID || graph.Status != graphFailed && graph.Status != graphCancelled {
		return "the plan recovers a work graph that is not a failed or cancelled graph of this objective"
	}
	// The predecessor's findings and pull request belong to its repository: a recovery continues them only there, and
	// only for a caller who may still read that graph and its repository now.
	if !store.mayRead(access, graph) || !access.allows(graph.Repository) {
		return "you may not read the work graph this plan recovers"
	}
	if !sameRepository(graph.Repository, project.GitRemote) {
		return "the plan's project is not the repository of the work graph it recovers; recover it on that repository"
	}
	// Every unresolved finding must reach a producer of the recovery: a plan that renamed or dropped its recipient
	// would discard the obligation silently.
	for index, message := range graph.Messages {
		if message.Type != messageFinding || message.ReviewCommentWithdrawn {
			continue
		}
		for _, key := range message.To {
			previous := graph.unit(key)
			if previous == nil || previous.Kind != unitProduce || index < previous.HandoffAt {
				continue
			}
			if !slices.ContainsFunc(plan.Units, func(unit planUnit) bool { return unit.Key == key && unit.Kind == unitProduce }) {
				return "unresolved finding " + message.ID + " addresses producer " + key +
					", which the recovery plan no longer has; keep that producer so the finding is not dropped"
			}
		}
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
