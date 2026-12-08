package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func blockWith(title string) string {
	return `{"review":{"verdict":"block","findings":[{"title":"` + title + `","detail":"` + title + `.","file":"api.go","line":1,"severity":"high"}]}}`
}

// #731: a finding from a second reviewer after the producer addressed the first reviewer's is not sent back as another
// remediation pass. It is kept on record and a person decides; the producer resumes with the decision, and reviewers
// see it. Nothing else in the graph waits.
func TestConflictingFindingsAskAPersonInsteadOfSpendingAttempts(t *testing.T) {
	harness := newGraphHarness(t)
	body := harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("ui", unitProduce, harness.second.ID),
		unitJSON("style", unitReview, harness.reviewer.ID, "api"), unitJSON("copy", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "style", "copy", "ui"),
		unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate"))
	if _, response := harness.propose(body); response.StatusCode != http.StatusCreated {
		buffer := new(strings.Builder)
		_, _ = io.Copy(buffer, response.Body)
		t.Fatalf("plan problems: %s", buffer)
	}
	graph := harness.start(body)
	first := harness.claimUnit("api")
	harness.handOff(first, commit(1), "api")
	harness.handOff(harness.claimUnit("ui"), commit(2), "ui")
	harness.verdict(harness.claimUnit("style"), commit(1), blockWith("Clamp descriptions to two lines"))
	harness.handOff(harness.claimUnit("api"), commit(3), "api")
	// Both reviewers now judge the remediated commit: one accepts, the other contradicts the first finding.
	attempts := len(harness.unit("api").RunIDs)
	for range 2 {
		command := harness.claim()
		run, _ := harness.store.get(command.ID)
		verdict := `{"review":{"verdict":"accept"}}`
		if run.UnitKey == "copy" {
			verdict = blockWith("Show descriptions in full, remove the clamp")
		}
		harness.verdict(command, commit(3), verdict)
	}

	after := harness.graph()
	var request graphMessage
	kept := false
	for _, message := range after.Messages {
		if message.Type == messageDecisionRequest && message.From == "api" {
			request = message
		}
		kept = kept || (message.Type == messageFinding && message.From == "copy" && len(message.To) == 0 &&
			strings.Contains(message.Title, "remove the clamp"))
	}
	if request.ID == "" || !kept || !strings.Contains(request.Body, "Clamp descriptions") || !strings.Contains(request.Body, "remove the clamp") ||
		len(request.Notes) != 3 {
		t.Fatalf("decision request %#v, finding kept %t", request, kept)
	}
	// The producer is held: no remediation pass starts and no attempt is spent.
	harness.nothingToClaim()
	if runs := len(harness.unit("api").RunIDs); runs != attempts {
		t.Fatalf("the disagreement spent a producer run: %d, want %d", runs, attempts)
	}
	harness.restart()
	restored := harness.graph()
	if _, open := restored.openDecision("api"); !open {
		t.Fatal("the decision request did not survive a restart")
	}
	path := "/api/v1/work-graphs/" + graph.ID + "/decisions/" + request.ID
	// An agent acting under a delivery delegation cannot settle it, in the body or the query.
	for _, attempt := range []struct{ path, body string }{
		{path, `{"resolution":"Keep the clamp.","as_delegate":"Claude Code (agent)"}`},
		{path + "?as_delegate=Claude%20Code%20(agent)", `{"resolution":"Keep the clamp."}`},
	} {
		if code := harness.call(http.MethodPost, attempt.path, attempt.body).Code; code != http.StatusForbidden {
			t.Fatalf("delegate resolution = %d, want 403", code)
		}
	}
	// Nor can an unauthenticated caller from another machine.
	if code := harness.callFrom("203.0.113.10:41000", http.MethodPost, path, `{"resolution":"Keep the clamp."}`).Code; code != http.StatusForbidden {
		t.Fatalf("remote unauthenticated resolution = %d, want 403", code)
	}
	held := harness.graph()
	if _, open := held.openDecision("api"); !open {
		t.Fatal("a refused caller resolved the decision")
	}
	if code := harness.call(http.MethodPost, path, `{"resolution":"Keep the two-line clamp; the full-text finding does not apply."}`).Code; code != http.StatusOK {
		t.Fatalf("resolve = %d", code)
	}
	resumed := harness.claimUnit("api")
	if !strings.Contains(resumed.Prompt, "Keep the two-line clamp") {
		t.Fatalf("the producer resumed without the decision:\n%s", resumed.Prompt)
	}
	harness.handOff(resumed, commit(5), "api")
	// Both reviewers judge the resumed commit with the decision in view. A repeated finding is an ordinary finding now:
	// the latest pass answered a decision, not the earlier finding, so it is not escalated again.
	for range 2 {
		command := harness.claim()
		run, _ := harness.store.get(command.ID)
		if !strings.Contains(command.Prompt, "Keep the two-line clamp") {
			t.Fatalf("reviewer %s does not see the decision", run.UnitKey)
		}
		verdict := `{"review":{"verdict":"accept"}}`
		if run.UnitKey == "copy" {
			verdict = blockWith("Show descriptions in full, remove the clamp")
		}
		harness.verdict(command, commit(5), verdict)
	}
	requests := 0
	for _, message := range harness.graph().Messages {
		if message.Type == messageDecisionRequest {
			requests++
		}
	}
	if requests != 1 {
		t.Fatalf("%d decision requests, want the one already resolved", requests)
	}
}

// #731, #785: findings from Zenchron's own admission checks, from the same reviewer, about other files, or independent
// findings on the same unit or file are ordinary remediation. Only a finding at the same location, or one asking to
// undo the addressed work, is escalated.
func TestOnlyContradictingFindingsAreEscalated(t *testing.T) {
	graph := workGraph{ID: strings.Repeat("a", 32), Units: []workUnit{{planUnit: planUnit{Key: "api", Kind: unitProduce}}}}
	graph.add(graphMessage{Type: messageFinding, From: zenchronSender, To: []string{"api"}, Title: "No admissible result"})
	graph.add(graphMessage{Type: messageFinding, From: "security", To: []string{"api"}, Title: "Escape output", File: "api.go", Line: 12})
	graph.Units[0].HandoffAt = graph.add(graphMessage{Type: messageHandoff, From: "api"})
	for name, finding := range map[string]graphMessage{
		"other file":     {From: "style", File: "style.css", Title: "Revert the colour"},
		"same reviewer":  {From: "security", File: "api.go", Line: 12},
		"same file only": {From: "style", File: "api.go", Title: "Name the handler"},
		// Graph 8b3a56c2, message -31: different lines and concerns in one file.
		"other line": {From: "review-integrated", File: "api.go", Line: 145, Severity: "high",
			Title: "Regression obligations bypass objective visibility"},
	} {
		if _, conflicting := graph.conflictingFinding("api", finding); conflicting {
			t.Fatalf("%s was escalated", name)
		}
	}
	for name, finding := range map[string]graphMessage{
		"same location": {From: "style", File: "api.go", Line: 12, Title: "Leave output raw"},
		"asks to undo":  {From: "style", File: "api.go", Title: "Revert the output escaping"},
		"undo, no file": {From: "style", Body: "Roll back the escaping change."},
	} {
		if _, conflicting := graph.conflictingFinding("api", finding); !conflicting {
			t.Fatalf("%s was not escalated", name)
		}
	}
}

// #785, graph 0901e207 message -16: an addressed environment finding without a file does not make an unrelated
// finding from another reviewer a contradiction.
func TestFindingWithoutFileIsNotAContradictionByItself(t *testing.T) {
	graph := workGraph{ID: strings.Repeat("a", 32), Units: []workUnit{{planUnit: planUnit{Key: "knowledge", Kind: unitProduce}}}}
	graph.add(graphMessage{Type: messageFinding, From: "review-integrated", To: []string{"knowledge"},
		Title: "Independent review and required checks remain unverified", Body: "The sandbox could not read the checkout."})
	graph.Units[0].HandoffAt = graph.add(graphMessage{Type: messageHandoff, From: "knowledge"})
	finding := graphMessage{From: "review-knowledge", File: "archive.go", Line: 40, Title: "Archived history is incomplete"}
	if _, conflicting := graph.conflictingFinding("knowledge", finding); conflicting {
		t.Fatal("an unrelated finding was escalated against a file-less earlier finding")
	}
}
