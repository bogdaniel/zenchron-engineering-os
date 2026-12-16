package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// obligationTestFrameFor is a review frame complete enough to ask a decision on candidate; the host observed the candidate.
func obligationTestFrameFor(candidate string) chronwardenFrame {
	return chronwardenFrame{
		Subject: chronwarden.Subject{Request: "req-1", Repository: "123", Target: "main", Mode: "standalone", PullRequest: 142,
			Base: commit(9), MergeBase: commit(8), Tree: commit(7), ObservedRepository: "123", ObservedTarget: "main",
			ObservedHead: candidate, ObservedBase: commit(9), ObservedMergeBase: commit(8), ObservedTree: commit(7)},
		Policy:          chronwarden.Policy{PinnedSHA256: "d4a94ce69bf13855b08688b768c6de35911b1b0debf16700a11338c58f7707d2"},
		UnknownBlocksAt: "high", DefectBlocksAt: "medium",
		Producer:  &chronwarden.Actor{ID: "producer-app", Kind: "agent"},
		Reviewers: []chronwarden.RoleIdentity{{Role: "refutation", Actor: chronwarden.Actor{ID: "refutation-app", Kind: "agent"}}},
	}
}

// integratedObligation returns the store and graph of a graph whose integrated candidate commit(5) carries one obligation.
func integratedObligation(t *testing.T) (*graphHarness, string) {
	t.Helper()
	harness, integrationID, _ := obligationGraph(t)
	run, _ := harness.store.get(integrationID)
	return harness, run.GraphID
}

func TestDecisionIsAskedWithoutTheStoreLockAndRefusedWhenTheCandidateMoves(t *testing.T) {
	harness, graphID := integratedObligation(t)
	store := harness.store.graphs
	store.mu.Lock()
	store.graphs[graphID].Obligation = nil
	store.mu.Unlock()
	asked, release := make(chan struct{}), make(chan struct{})
	store.decider = func(context.Context, chronwarden.Review) (chronwarden.Decision, error) {
		close(asked)
		<-release
		return chronwarden.Decision{Status: "accepted", Verdict: "approve"}, nil
	}
	done := make(chan error, 1)
	go func() { done <- store.decideObligations(context.Background(), graphID, obligationTestFrameFor) }()
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the decider was never asked")
	}
	moved := make(chan struct{})
	go func() {
		store.mu.Lock()
		store.graphs[graphID].integrateUnit().Candidate = commit(6)
		store.mu.Unlock()
		close(moved)
	}()
	select {
	case <-moved:
	case <-time.After(5 * time.Second):
		t.Fatal("the store lock is held while the decider runs")
	}
	close(release)
	select {
	case err := <-done:
		if !errors.Is(err, errObligationCandidateChanged) {
			t.Fatalf("decideObligations = %v, want the candidate-changed refusal", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("decideObligations did not return")
	}
	if store.graphs[graphID].Obligation != nil {
		t.Fatalf("a decision on a superseded candidate was stored: %+v", store.graphs[graphID].Obligation)
	}
}

func TestObligationsWithoutADeciderHoldAVerdictThatNamesTheGap(t *testing.T) {
	harness, graphID := integratedObligation(t)
	harness.store.graphs.decider = nil
	harness.store.graphs.graphs[graphID].Obligation = nil
	if err := harness.store.graphs.decideObligations(context.Background(), graphID, obligationTestFrameFor); err != nil {
		t.Fatal(err)
	}
	verdict := harness.store.graphs.graphs[graphID].Obligation
	if verdict == nil || verdict.Candidate != commit(5) || !strings.Contains(verdict.Reason, "no verified Chronwarden decision") {
		t.Fatalf("verdict without a decider = %+v", verdict)
	}
}

func TestVerdictClearsOnlyTheLineagesAnAcceptedDecisionClears(t *testing.T) {
	decision := chronwarden.Decision{Status: "accepted", Verdict: "request-changes", Blocking: []string{"f-2"},
		Contradictions: []string{"f-3"}, Records: []chronwarden.Record{
			{Key: "cleared-obligation", Fields: []string{"f-1", "f-1", "independent-test", "x", "h"}},
		}}
	verdict := verdictOf(commit(5), []string{"f-1", "f-2", "f-3"}, decision)
	if len(verdict.Cleared) != 1 || verdict.Cleared[0] != "f-1" || len(verdict.Blocked) != 2 || verdict.Reason != "" {
		t.Fatalf("verdict = %+v", verdict)
	}
	refused := verdictOf(commit(5), []string{"f-1"}, chronwarden.Decision{Status: "error", Code: "bad-request",
		Records: decision.Records})
	if len(refused.Cleared) != 0 || !strings.Contains(refused.Reason, "bad-request") {
		t.Fatalf("a refused decision cleared %+v with reason %q", refused.Cleared, refused.Reason)
	}
}

// clearedRecord-based clearance: only the named lineage clears, and a contested or contradicted one stays open (#1087).
func TestDecisionClearsOnlyTheNamedLineageAndContestedOnesStayOpen(t *testing.T) {
	graph := obligationMapGraph(
		graphMessage{ID: "f-1", Type: messageFinding, From: "check", To: []string{"api"}, Commit: commit(4)},
		graphMessage{ID: "f-2", Type: messageFinding, From: "check", To: []string{"api"}, Commit: commit(4)},
		graphMessage{ID: "f-3", Type: messageFinding, From: "check", To: []string{"api"}, Commit: commit(4)},
	)
	graph.Obligation = verdictOf(commit(5), []string{"f-1", "f-2", "f-3"}, chronwarden.Decision{Status: "accepted",
		Verdict: "escalate", Blocking: []string{"f-2", "f-3"}, Contradictions: []string{"f-3"},
		Records: []chronwarden.Record{clearedRecord("f-1"), clearedRecord("f-3")}})
	problem := graph.findingObligationProblem(commit(5))
	if !strings.HasPrefix(problem, "Finding obligations f-2, f-3 stay open") {
		t.Fatalf("problem = %q, want only f-2 and the contested f-3 open", problem)
	}
	if problem := graph.findingObligationProblem(commit(6)); !strings.Contains(problem, "f-1, f-2, f-3") {
		t.Fatalf("a decision on another candidate cleared obligations: %q", problem)
	}
	graph.Messages = append(graph.Messages, graphMessage{ID: "f-4", Type: messageFinding, From: "operator", To: []string{"api"},
		Commit: commit(5)})
	if problem := graph.findingObligationProblem(commit(5)); !strings.Contains(problem, "f-1, f-2, f-3, f-4") {
		t.Fatalf("an obligation raised after the decision was not held open: %q", problem)
	}
}
