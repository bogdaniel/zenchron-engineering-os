package main

import (
	"testing"
	"time"
)

// #820: a finished graph records, beyond run success, whether independent review accepted a produce unit and on which
// review, the findings it drew from reviewers and later stages, its remediation passes, and the findings a reviewer
// let through; the evidence survives archiving and reaches the reviewer's and producer's cohorts.
func TestFinishedGraphEvidenceReachesEvaluation(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return start.Add(time.Duration(minutes) * time.Minute) }
	graph := &workGraph{ID: "a0000000000000000000000000000001", Status: graphCompleted, Units: []workUnit{
		{planUnit: planUnit{Key: "api", Kind: unitProduce}, RunIDs: []string{"p1"}, HandoffAt: 6},
		{planUnit: planUnit{Key: "api-review", Kind: unitReview, DependsOn: []string{"api"}}, RunIDs: []string{"r1"},
			Verdict: "accept", Seen: 6},
	}, Messages: []graphMessage{
		{Type: messageHandoff, From: "api", CreatedAt: at(1)},
		{Type: messageFinding, From: "api-review", To: []string{"api"}, CreatedAt: at(2)},
		{Type: messageHandoff, From: "api", CreatedAt: at(4)},
		{Type: messageStateUpdate, From: "api-review", Body: acceptedCandidateNote + "abc.", CreatedAt: at(5)},
		{Type: messageFinding, From: "operator", To: []string{"api"}, CreatedAt: at(6)},
		{Type: messageHandoff, From: "api", CreatedAt: at(8)},
		{Type: messageStateUpdate, From: "api-review", Body: acceptedCandidateNote + "def.", CreatedAt: at(9)},
	}}
	old := start.Add(-2 * archiveIdle)
	producer := evaluationRun("acme/api", "0.173.0", "", []string{"code.write"}, "succeeded", 3)
	producer.AttemptLog = []agentRunAttempt{{Attempt: 1, StartedAt: at(0)}, {Attempt: 2, StartedAt: at(3)},
		{Attempt: 3, StartedAt: at(7)}}
	reviewer := evaluationRun("acme/api", "0.173.0", "", []string{"git.diff"}, "succeeded", 1)
	producer.GraphID, reviewer.GraphID, producer.UpdatedAt, reviewer.UpdatedAt = graph.ID, graph.ID, old, old
	runs := map[string]agentRun{"p1": producer, "r1": reviewer}
	evidence := graph.unitEvidence(runs)
	want := unitEvidence{Kind: unitProduce, Accepted: true, ReviewFindings: 1, LaterFindings: 1, RemediationPasses: 2}
	if evidence["p1"] != want {
		t.Fatalf("producer evidence = %+v, want %+v", evidence["p1"], want)
	}
	if want := (unitEvidence{Kind: unitReview, Verdict: "accept", EscapedFindings: 1}); evidence["r1"] != want {
		t.Fatalf("reviewer evidence = %+v, want %+v", evidence["r1"], want)
	}
	store := &agentRunStore{items: runs}
	if archived, err := store.archiveSettled(map[string]bool{graph.ID: true}, nil, evidence); err != nil || archived != 2 {
		t.Fatalf("archived %d, %v", archived, err)
	}
	evaluation := store.evaluate(requestAccess{})
	produced, reviewed := cohortOf(t, evaluation, "0.173.0", roleProducer, "acme/api"),
		cohortOf(t, evaluation, "0.173.0", roleReviewer, "acme/api")
	if produced.ReviewedUnits != 1 || produced.IndependentlyAccepted != 1 || produced.AcceptedFirstReview != 0 ||
		produced.ReviewFindings != 1 || produced.LaterFindings != 1 || produced.RemediationPasses != 2 {
		t.Fatalf("producer cohort = %+v", produced)
	}
	if reviewed.ReviewVerdicts != 1 || reviewed.ReviewAccepts != 1 || reviewed.ReviewsWithEscapes != 1 ||
		reviewed.EscapedFindings != 1 || reviewed.ReviewedUnits != 0 {
		t.Fatalf("reviewer cohort = %+v", reviewed)
	}
}

// A cancelled graph's producer is not independently accepted, and a reviewer that blocked lets nothing through.
func TestUnfinishedAcceptanceIsNotAcceptance(t *testing.T) {
	graph := &workGraph{Status: graphCancelled, Units: []workUnit{
		{planUnit: planUnit{Key: "api", Kind: unitProduce}, RunIDs: []string{"p1"}},
		{planUnit: planUnit{Key: "api-review", Kind: unitReview, DependsOn: []string{"api"}}, RunIDs: []string{"r1"},
			Verdict: "block"},
		{planUnit: planUnit{Key: "docs", Kind: unitProduce}, RunIDs: []string{"p2"}},
	}, Messages: []graphMessage{
		{Type: messageFinding, From: "api-review", To: []string{"api"}},
		{Type: messageFinding, From: "operator", To: []string{"api"}},
	}}
	evidence := graph.unitEvidence(map[string]agentRun{})
	if evidence["p1"].Accepted || evidence["r1"].EscapedFindings != 0 || evidence["r1"].Verdict != "block" {
		t.Fatalf("evidence = %+v", evidence)
	}
	if _, recorded := evidence["p2"]; recorded {
		t.Fatal("a produce unit without reviewers carries review evidence")
	}
}

// A peer reviewer's finding on the same candidate is that reviewer's judgement, not a defect escaping to a later stage.
func TestPeerReviewFindingIsNotAnEscape(t *testing.T) {
	graph := &workGraph{Status: graphCompleted, Units: []workUnit{
		{planUnit: planUnit{Key: "api", Kind: unitProduce}, RunIDs: []string{"p1"}},
		{planUnit: planUnit{Key: "first", Kind: unitReview, DependsOn: []string{"api"}}, RunIDs: []string{"r1"}, Verdict: "accept"},
		{planUnit: planUnit{Key: "second", Kind: unitReview, DependsOn: []string{"api"}}, RunIDs: []string{"r2"}, Verdict: "block"},
	}, Messages: []graphMessage{
		{Type: messageStateUpdate, From: "first", Body: acceptedCandidateNote + "abc."},
		{Type: messageFinding, From: "second", To: []string{"api"}},
		{Type: messageFinding, From: "operator", To: []string{"api"}},
	}}
	if escaped := graph.unitEvidence(map[string]agentRun{})["r1"].EscapedFindings; escaped != 1 {
		t.Fatalf("escaped findings = %d, want only the operator's", escaped)
	}
}
