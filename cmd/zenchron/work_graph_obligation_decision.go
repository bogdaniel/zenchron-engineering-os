package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// frameForCandidate assembles the review frame for an integrated candidate: the host's observed readings belong to the
// candidate, so the frame is not one value for every candidate. No production assembly exists yet (#1087).
type frameForCandidate func(candidate string) chronwardenFrame

// obligationDecider asks Chronwarden to decide a review (#1087). It is the seam to the external binary (gate clause b):
// production has none yet, so a store without one keeps every candidate that carries obligations blocked.
type obligationDecider func(ctx context.Context, review chronwarden.Review) (chronwarden.Decision, error)

// obligationDecisionTimeout bounds one decision; a decider that misses it fails the candidate closed.
const obligationDecisionTimeout = 30 * time.Second

// errObligationCandidateChanged refuses a decision whose integrated candidate moved while the decider ran.
var errObligationCandidateChanged = errors.New("the integrated candidate changed while Chronwarden decided; decide again")

// obligationVerdict is the decision held for one integrated candidate and the obligations it was asked about. It lives on
// its graph, under the store lock, and is persisted with it.
type obligationVerdict struct {
	Candidate string `json:"candidate"`
	// Requested are the obligation lineages the decision was asked about; a later obligation makes the verdict stale.
	Requested []string `json:"requested,omitempty"`
	// Cleared are the carried lineages the decision cleared; Blocked are its blocking and contradicted lineages.
	Cleared []string `json:"cleared,omitempty"`
	Blocked []string `json:"blocked,omitempty"`
	// Reason says why no decision stands; when set, the candidate stays blocked.
	Reason string `json:"reason,omitempty"`
}

// decideObligations asks the decider about the integrated candidate of graphID when that candidate carries finding
// obligations (#1087). The review is snapshotted under the store lock, the decider runs with no lock held, and the verdict
// is stored only if the graph still integrates the same candidate.
func (store *workGraphStore) decideObligations(ctx context.Context, graphID string, frameFor frameForCandidate) error {
	store.mu.Lock()
	candidate, review, frame, bindings, due := store.obligationReviewLocked(graphID, frameFor)
	store.mu.Unlock()
	if !due {
		return nil
	}
	verdict := store.decideReview(ctx, candidate, review, frame, bindings)
	store.mu.Lock()
	defer store.mu.Unlock()
	graph := store.graphs[graphID]
	if graph == nil || graph.integrateUnit() == nil || graph.integrateUnit().Candidate != candidate {
		return errObligationCandidateChanged
	}
	previous := graph.Obligation
	graph.Obligation = verdict
	if err := store.persistLocked(); err != nil {
		graph.Obligation = previous
		return fmt.Errorf("persist the obligation decision: %w", err)
	}
	return nil
}

// decideDueObligations asks the decider about every integrated candidate that carries finding obligations and holds no
// current verdict (#1087). reconcileAll runs it before it takes the store lock, so the decider never runs under that lock.
func (store *workGraphStore) decideDueObligations() {
	if store == nil {
		return
	}
	store.mu.Lock()
	ids := make([]string, 0, len(store.graphs))
	for id := range store.graphs {
		ids = append(ids, id)
	}
	store.mu.Unlock()
	for _, id := range ids {
		if err := store.decideObligations(context.Background(), id, store.obligationFrame); err != nil {
			log.Printf("could not decide the finding obligations of work graph %s: %s", id, err)
		}
	}
}

// obligationReviewLocked snapshots the review a decision on graphID's integrated candidate needs. It requires the graph
// lock and reports whether a decision is due: the candidate carries an obligation and no current verdict covers it.
func (store *workGraphStore) obligationReviewLocked(graphID string, frameFor frameForCandidate) (string,
	chronwarden.Review, chronwardenFrame, []executionBinding, bool) {
	graph := store.graphs[graphID]
	if graph == nil || graph.integrateUnit() == nil || graph.integrateUnit().Candidate == "" {
		return "", chronwarden.Review{}, chronwardenFrame{}, nil, false
	}
	candidate := graph.integrateUnit().Candidate
	frame := chronwardenFrame{}
	if frameFor != nil {
		frame = frameFor(candidate)
	}
	review := obligationReview(graph, candidate, frame)
	requested := requestedLineages(review)
	if len(requested) == 0 {
		return "", chronwarden.Review{}, chronwardenFrame{}, nil, false
	}
	current := graph.Obligation
	if current != nil && current.Candidate == candidate && slices.Equal(current.Requested, requested) {
		return "", chronwarden.Review{}, chronwardenFrame{}, nil, false
	}
	var bindings []executionBinding
	if store.runs != nil {
		bindings = bindingsOfRuns(store.runs.executionBindings(), store.runs.unitRuns(graph.ID))
	}
	bindCarriedChecks(&review, candidate, bindings)
	return candidate, review, frame, bindings, true
}

// decideReview turns the decider's answer on review into the verdict for candidate. It runs with no store lock held.
func (store *workGraphStore) decideReview(ctx context.Context, candidate string, review chronwarden.Review,
	frame chronwardenFrame, bindings []executionBinding) *obligationVerdict {
	requested := requestedLineages(review)
	if problem := missingFrameFact(frame); problem != "" {
		return &obligationVerdict{Candidate: candidate, Requested: requested, Reason: noDecisionReason(candidate,
			"the review frame has no "+problem)}
	}
	if store.decider == nil {
		return &obligationVerdict{Candidate: candidate, Requested: requested,
			Reason: noDecisionReason(candidate, "no Chronwarden decider is configured")}
	}
	ctx, cancel := context.WithTimeout(ctx, obligationDecisionTimeout)
	defer cancel()
	review, err := applyReceiptEvidence(ctx, store.receipts, review, bindings)
	if err != nil {
		return &obligationVerdict{Candidate: candidate, Requested: requested, Reason: noDecisionReason(candidate, err.Error())}
	}
	decision, err := store.decider(ctx, review)
	if err != nil {
		return &obligationVerdict{Candidate: candidate, Requested: requested, Reason: noDecisionReason(candidate, err.Error())}
	}
	return verdictOf(candidate, requested, decision)
}

// verdictOf reads a decision on requested lineages (#1087). Only an accepted decision clears anything, and it clears
// exactly the lineages its cleared-obligation records name; blocking and contradicted lineages stay open.
func verdictOf(candidate string, requested []string, decision chronwarden.Decision) *obligationVerdict {
	verdict := &obligationVerdict{Candidate: candidate, Requested: requested}
	if decision.Status != "accepted" {
		verdict.Reason = noDecisionReason(candidate, "Chronwarden answered "+cmp.Or(decision.Code, decision.Status))
		return verdict
	}
	for _, record := range decision.Records {
		if record.Key == "cleared-obligation" && len(record.Fields) > 0 {
			verdict.Cleared = append(verdict.Cleared, record.Fields[0])
		}
	}
	verdict.Blocked = slices.Concat(decision.Blocking, decision.Contradictions)
	return verdict
}

// requestedLineages lists the obligation lineages a review asks about, sorted and without repeats.
func requestedLineages(review chronwarden.Review) []string {
	var lineages []string
	for _, finding := range slices.Concat(review.Findings, review.Carried) {
		lineages = append(lineages, finding.ID)
	}
	slices.Sort(lineages)
	return slices.Compact(lineages)
}

// noDecisionReason is the text a candidate shows while no verified decision covers it.
func noDecisionReason(candidate, why string) string {
	return "no verified Chronwarden decision covers " + shortCommit(candidate) + " (" + why + ")."
}
