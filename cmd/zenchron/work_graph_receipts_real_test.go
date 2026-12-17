//go:build chronwarden_integration

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// TestRealChronwardenClearsACarriedLineageOnlyThroughADisprovingReceipt runs the receipt-backed review through the real
// binary (#1023): a worker-produced receipt is sent as a candidate-controlled execution, which Chronwarden refuses to clear
// with (#62). No run outcome clears the carried lineage until isolation and authenticity exist.
func TestRealChronwardenNeverClearsACarriedLineageThroughAWorkerReceipt(t *testing.T) {
	binary := openChronwardenBinary(t)
	frame := obligationTestFrameFor(commit(5))
	frame.Policy = chronwarden.Policy{Schema: "1", MutationGuard: "off", SHA256: chronwardenPolicyDigest, PinnedSHA256: chronwardenPolicyDigest}
	frame.RequiredRoles = []string{"code-reviewer", "refutation", "independent-test"}
	frame.CompletedRoles = frame.RequiredRoles
	frame.UnknownBlocksAt, frame.DefectBlocksAt = "high", "medium"
	frame.Producer = &chronwarden.Actor{ID: "producer-app", Kind: "agent", DelegatedBy: "owner"}
	frame.Reviewers = []chronwarden.RoleIdentity{
		{Role: "code-reviewer", Actor: chronwarden.Actor{ID: "code-reviewer-app", Kind: "agent"}},
		{Role: "refutation", Actor: chronwarden.Actor{ID: "refutation-app", Kind: "agent"}},
		{Role: "independent-test", Actor: chronwarden.Actor{ID: "independent-test-app", Kind: "agent"}},
		{Role: obligationRole, Actor: chronwarden.Actor{ID: "specialist-app", Kind: "agent"}},
	}
	for name, tc := range map[string]struct {
		outcome, want string
		cleared       bool
	}{
		"passed run stays open":     {"passed", "", false},
		"failed run stays open":     {"failed", "", false},
		"not-tested run stays open": {"not_tested", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			graph := obligationMapGraph(graphMessage{ID: "carried-1", Type: messageFinding, From: "check", To: []string{"api"}, Commit: commit(4)})
			review := obligationReview(graph, commit(5), frame)
			binding := receiptTestBinding("carried-1", "check-1", "receipt-1",
				admittedExecutionReceipt{Outcome: tc.outcome, Discovered: 3, Executed: 3})
			bindCarriedChecks(&review, commit(5), []executionBinding{binding})
			store := &workGraphStore{
				decider: func(ctx context.Context, review chronwarden.Review) (chronwarden.Decision, error) {
					return chronwarden.Decide(ctx, binary, review)
				},
				receipts: func(ctx context.Context, request chronwarden.ReceiptRequest) (chronwarden.ReceiptResult, error) {
					return chronwarden.ValidateReceipt(ctx, binary, request)
				},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			verdict := store.decideReview(ctx, commit(5), review, frame, []executionBinding{binding})
			if verdict.Reason != "" {
				t.Fatalf("no verdict: %s", verdict.Reason)
			}
			if got := len(verdict.Cleared) == 1 && verdict.Cleared[0] == "carried-1"; got != tc.cleared {
				t.Fatalf("cleared = %v, blocked = %v; want cleared %t", verdict.Cleared, verdict.Blocked, tc.cleared)
			}
			if !tc.cleared && !strings.Contains(strings.Join(verdict.Blocked, ","), "carried-1") {
				t.Fatalf("blocked = %v, want carried-1 open", verdict.Blocked)
			}
		})
	}
}
