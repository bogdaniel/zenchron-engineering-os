package main

import (
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// obligationMapGraph is a graph whose review unit check and producer api have raised and received the messages below.
func obligationMapGraph(messages ...graphMessage) *workGraph {
	return &workGraph{ID: "g", Units: []workUnit{{planUnit: planUnit{Key: "api", Kind: unitProduce}},
		{planUnit: planUnit{Key: "check", Kind: unitReview}}}, Messages: messages}
}

func TestObligationReviewMapsEachOrigin(t *testing.T) {
	graph := obligationMapGraph(
		graphMessage{ID: "f-1", Type: messageFinding, From: "check", To: []string{"api"}, Severity: "medium", Commit: commit(5)},
		graphMessage{ID: "f-2", Type: messageFinding, From: "operator", To: []string{"api"}, Commit: commit(5)},
		graphMessage{ID: "f-3", Type: messageFinding, From: "github:reviewer", To: []string{"api"}, Commit: commit(5)},
		graphMessage{ID: "f-4", Type: messageFinding, From: "check", Lineage: "f-0", To: []string{"api"}, Commit: commit(4)},
		graphMessage{ID: "f-5", Type: messageFinding, From: "check", Lineage: "f-0", To: []string{"api"}, Commit: commit(5)},
		graphMessage{ID: "f-6", Type: messageFinding, From: "check", To: []string{"api"}, Commit: commit(4)},
		graphMessage{ID: "v-1", Type: messageFinding, From: zenchronSender, Title: verificationFindingTitle, OutputDigest: "dig"},
		graphMessage{ID: "p-1", Type: messageFinding, From: zenchronSender, Title: admissibleResultMissingTitle},
		graphMessage{ID: "m-1", Type: messageFinding, From: zenchronSender, Title: "Merge conflict with work that api builds on"},
		graphMessage{ID: "d-1", Type: messageDecisionRequest, From: "check"},
		graphMessage{ID: "a-1", Type: messageFinding, From: "api"},
	)
	review := obligationReview(graph, commit(5), chronwardenFrame{})
	if got := review.Subject.Head; got != commit(5) {
		t.Fatalf("subject head = %q, want the candidate", got)
	}
	if len(review.Findings) != 3 || review.Findings[0].Origin != "review-role" || review.Findings[1].Origin != "person-raised" ||
		review.Findings[2].Origin != "external-reviewer" {
		t.Fatalf("findings = %#v", review.Findings)
	}
	if review.Findings[0].Severity != "medium" || review.Findings[1].Severity != "high" {
		t.Fatalf("severities = %q, %q; a finding without one counts as high", review.Findings[0].Severity, review.Findings[1].Severity)
	}
	if len(review.Carried) != 2 || review.Carried[0].ID != "f-0" || review.Carried[1].ID != "f-6" ||
		review.Carried[0].Origin != "carried-lineage" || review.Carried[1].Origin != "carried-lineage" {
		t.Fatalf("carried = %#v, want lineages f-0 and f-6 (raised on an earlier candidate)", review.Carried)
	}
	if len(review.Claims) != 6 || review.Claims[0].Commit != commit(5) {
		t.Fatalf("claims = %#v, want one per new finding on the candidate and one per origin", review.Claims)
	}
	kinds := map[string]string{}
	for _, origin := range review.Origins {
		kinds[origin.ID] = origin.Kind
	}
	want := map[string]string{"v-1": "verification-failure", "p-1": "protocol-failure", "m-1": "merge-conflict"}
	for id, kind := range want {
		if kinds[id] != kind {
			t.Fatalf("origin of %s = %q, want %q (all %v)", id, kinds[id], kind, kinds)
		}
	}
	if len(review.Origins) != len(want) || review.Origins[0].Receipt != "dig" {
		t.Fatalf("origins = %#v", review.Origins)
	}
	if len(review.Executions) != 0 || len(review.Proofs) != 0 || len(review.Observations) != 0 {
		t.Fatalf("execution, proof and observation evidence must stay empty: %#v", review)
	}
}

func TestObligationReviewNamesAnIncompleteFrame(t *testing.T) {
	complete := chronwardenFrame{
		Subject: chronwarden.Subject{Request: "req-1", Repository: "123", Target: "main", Mode: "standalone",
			Base: commit(1), MergeBase: commit(2), Tree: commit(3), ObservedRepository: "123", ObservedTarget: "main",
			ObservedHead: commit(4), ObservedBase: commit(1), ObservedMergeBase: commit(2), ObservedTree: commit(3)},
		Policy:          chronwarden.Policy{PinnedSHA256: "d4a94ce69bf13855b08688b768c6de35911b1b0debf16700a11338c58f7707d2"},
		UnknownBlocksAt: "high", DefectBlocksAt: "medium",
		Producer: &chronwarden.Actor{ID: "p", Kind: "agent"}, Reviewers: []chronwarden.RoleIdentity{{Role: "refutation"}},
	}
	if problem := missingFrameFact(complete); problem != "" {
		t.Fatalf("complete frame reported %q", problem)
	}
	missingBase := complete
	missingBase.Subject.Base = ""
	if problem := missingFrameFact(missingBase); problem != "base" {
		t.Fatalf("frame without a base reported %q", problem)
	}
	unobserved := complete
	unobserved.Subject.ObservedHead = ""
	if problem := missingFrameFact(unobserved); problem != "observed head" {
		t.Fatalf("frame without the observed head reported %q", problem)
	}
}
