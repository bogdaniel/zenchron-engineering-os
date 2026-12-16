package main

import (
	"cmp"
	"context"
	"errors"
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

// obligationVerdict is the decision held for one integrated candidate and the obligations it was asked about. It lives in
// memory on its graph under the store lock. ponytail: a restart forgets it, so the candidate stays blocked until the next
// decision; persist it with the graph if restarts must not ask the decider again.
type obligationVerdict struct {
	Candidate string
	// Requested are the obligation lineages the decision was asked about; a later obligation makes the verdict stale.
	Requested []string
	// Cleared are the carried lineages the decision cleared; Blocked are its blocking and contradicted lineages.
	Cleared []string
	Blocked []string
	// Reason says why no decision stands; when set, the candidate stays blocked.
	Reason string
}

// decideObligations asks the decider about the integrated candidate of graphID when that candidate carries finding
// obligations (#1087). The review is snapshotted under the store lock, the decider runs with no lock held, and the verdict
// is stored only if the graph still integrates the same candidate.
func (store *workGraphStore) decideObligations(ctx context.Context, graphID string, frameFor frameForCandidate) error {
	store.mu.Lock()
	candidate, review, frame, due := store.obligationReviewLocked(graphID, frameFor)
	store.mu.Unlock()
	if !due {
		return nil
	}
	verdict := store.decideReview(ctx, candidate, review, frame)
	store.mu.Lock()
	defer store.mu.Unlock()
	graph := store.graphs[graphID]
	if graph == nil || graph.integrateUnit() == nil || graph.integrateUnit().Candidate != candidate {
		return errObligationCandidateChanged
	}
	graph.obligation = verdict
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
	chronwarden.Review, chronwardenFrame, bool) {
	graph := store.graphs[graphID]
	if graph == nil || graph.integrateUnit() == nil || graph.integrateUnit().Candidate == "" {
		return "", chronwarden.Review{}, chronwardenFrame{}, false
	}
	candidate := graph.integrateUnit().Candidate
	frame := chronwardenFrame{}
	if frameFor != nil {
		frame = frameFor(candidate)
	}
	review := obligationReview(graph, candidate, frame)
	requested := requestedLineages(review)
	if len(requested) == 0 {
		return "", chronwarden.Review{}, chronwardenFrame{}, false
	}
	current := graph.obligation
	if current != nil && current.Candidate == candidate && slices.Equal(current.Requested, requested) {
		return "", chronwarden.Review{}, chronwardenFrame{}, false
	}
	return candidate, review, frame, true
}

// decideReview turns the decider's answer on review into the verdict for candidate. It runs with no store lock held.
func (store *workGraphStore) decideReview(ctx context.Context, candidate string, review chronwarden.Review,
	frame chronwardenFrame) *obligationVerdict {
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
