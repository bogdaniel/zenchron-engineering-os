package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// failAndClose fails a graph's integrate unit as a graph that used its runs would, and cancels it for recovery.
func failAndClose(t *testing.T, harness *graphHarness, graphID string) {
	t.Helper()
	harness.store.graphs.mu.Lock()
	harness.store.graphs.graphs[graphID].unit("integrate").Failure = "The unit used all 6 of its runs."
	harness.store.graphs.mu.Unlock()
	harness.store.graphs.reconcileAll()
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graphID+"/cancel", ""); response.Code != http.StatusOK {
		t.Fatalf("close graph %s = HTTP %d %s (status %s)", graphID, response.Code, response.Body.String(), harness.store.graphs.graphs[graphID].Status)
	}
}

// recoveryProposalOf reads the recovery plan of a closed graph.
func recoveryProposalOf(t *testing.T, harness *graphHarness, graphID string) recoveryProposal {
	t.Helper()
	var proposal recoveryProposal
	if err := json.NewDecoder(harness.call(http.MethodGet, "/api/v1/work-graphs/"+graphID+"/recovery-plan", "").Body).Decode(&proposal); err != nil {
		t.Fatal(err)
	}
	return proposal
}

// approveRecovery proposes a (possibly edited) recovery plan and returns the approval response.
func approveRecovery(t *testing.T, harness *graphHarness, projectID string, plan planProposal) *http.Response {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"project_id": projectID, "plan": plan})
	proposed, response := harness.propose(string(body))
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("propose recovery = HTTP %d", response.StatusCode)
	}
	return harness.call(http.MethodPost, fmt.Sprintf("/api/v1/objectives/%s/plans/%d/approve", harness.objectiveID, proposed.Revision), "").Result()
}

// #992 review 6327899737: a recovery continues the predecessor only on its repository, for a caller who may read it,
// and never drops an unresolved finding by renaming or removing its producer.
func TestRecoveryIsBoundToItsRepositoryAccessAndUnresolvedFindings(t *testing.T) {
	harness, _ := publishedGraphWithRoutedChangeRequest(t)
	failed := harness.graph()
	failAndClose(t, harness, failed.ID)
	proposal := recoveryProposalOf(t, harness, failed.ID)

	const otherProject = "fedcba9876543210fedcba9876543210"
	body := `{"name":"worker","providers":[{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true}],"projects":[` +
		`{"id":"` + testProjectID + `","name":"platform","branch":"main","git_remote":"github.com/acme/platform","head":"` + commit(9) + `"},` +
		`{"id":"` + otherProject + `","name":"billing","branch":"main","git_remote":"github.com/acme/billing","head":"` + commit(9) + `"}]}`
	if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
		t.Fatalf("heartbeat = %d", response.Code)
	}
	other := proposal.Plan
	other.Summary += " (other repository)"
	if response := approveRecovery(t, harness, otherProject, other); response.StatusCode != http.StatusConflict ||
		!strings.Contains(readBody(response), "not the repository of the work graph it recovers") {
		t.Fatalf("a recovery on another repository = HTTP %d", response.StatusCode)
	}

	renamed := proposal.Plan
	renamed.Summary += " (renamed producer)"
	renamed.Units = append([]planUnit(nil), proposal.Plan.Units...)
	for index := range renamed.Units {
		switch renamed.Units[index].Key {
		case "api":
			renamed.Units[index].Key = "api-v2"
		case "integrate":
			renamed.Units[index].DependsOn = []string{"api-v2"}
		}
	}
	response := approveRecovery(t, harness, proposal.ProjectID, renamed)
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("recovery dropping the finding's producer = HTTP %d, want 409", response.StatusCode)
	}

	harness.store.graphs.mu.Lock()
	var recovered *workGraph
	project, _ := harness.store.registry.onlineProject(proposal.ProjectID)
	problem := harness.store.graphs.recoveryProblemLocked(requestAccess{enforced: true, user: "outsider",
		repositories: []string{"github.com/acme/billing"}}, harness.objectiveID, project, proposal.Plan, &recovered)
	harness.store.graphs.mu.Unlock()
	if !strings.Contains(problem, "may not read") || recovered != nil {
		t.Fatalf("recovery by a caller without the repository = %q", problem)
	}
}

// #992 review 6327899737: a second recovery continues the newest head on the same pull request, also when the run
// that opened it is archived; and an unreadable predecessor fails the run closed instead of opening a new pull request.
func TestRecoveryChainsOnTheSamePullRequestAndFailsClosedOnUnreadableAncestry(t *testing.T) {
	harness, opener := publishedGraphWithRoutedChangeRequest(t)
	first := harness.graph()
	failAndClose(t, harness, first.ID)
	proposal := recoveryProposalOf(t, harness, first.ID)
	encoded, _ := json.Marshal(map[string]any{"project_id": proposal.ProjectID, "plan": proposal.Plan})
	second := harness.start(string(encoded))
	harness.handOff(harness.claimUnit("api"), commit(2), "api")
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: commit(5), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(5), `{"review":{"verdict":"accept"}}`)
	harness.heartbeatWithFeatures(workerapi.FeaturePublishBranch)
	harness.resolveFindings(integration.ID, commit(5))
	harness.authorizePublication(integration.ID, commit(5))
	publish := harness.claimUnit("integrate")
	harness.pullHead = commit(5)
	harness.report(publish, workerapi.AgentRunResult{CommitSHA: commit(5), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})

	// The opener is archived; the chain must still resolve it.
	harness.store.mu.Lock()
	harness.store.archiveDir = ""
	harness.store.archive = map[string]agentRun{opener.ID: harness.store.items[opener.ID]}
	harness.store.archived[opener.ID] = archivedRun{GraphID: opener.GraphID}
	delete(harness.store.items, opener.ID)
	harness.store.mu.Unlock()

	routeChangeRequest(t, harness, integration.ID, opener.Branch, 21, "Bound the export size.")
	failAndClose(t, harness, second.ID)
	harness.start(func() string {
		next := recoveryProposalOf(t, harness, second.ID)
		body, _ := json.Marshal(map[string]any{"project_id": next.ProjectID, "plan": next.Plan})
		return string(body)
	}())
	if unit := harness.unit("api"); unit.State != unitQueued {
		t.Fatalf("third graph producer = %s %q (graph %s)", unit.State, unit.Failure+unit.Reason, harness.graph().Status)
	}
	producer := harness.claimUnit("api")
	if producer.BuildOn[0] != (workerapi.MergeInput{Branch: integration.Branch, Commit: commit(5)}) {
		t.Fatalf("third graph producer builds on %#v, want the second graph's published head", producer.BuildOn)
	}
	harness.handOff(producer, commit(3), "api")
	thirdIntegration := harness.claimUnit("integrate")
	if run, _ := harness.store.get(thirdIntegration.ID); run.DeliveryRunID != opener.ID || run.DeliveryHead != commit(5) {
		t.Fatalf("third graph continues %s at %s, want %s at %s", run.DeliveryRunID, run.DeliveryHead, opener.ID, commit(5))
	}
	harness.report(thirdIntegration, workerapi.AgentRunResult{CommitSHA: commit(6), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(6), `{"review":{"verdict":"accept"}}`)
	harness.resolveFindings(thirdIntegration.ID, commit(6))
	harness.authorizePublication(thirdIntegration.ID, commit(6))
	thirdPublish := harness.claimUnit("integrate")
	harness.pullHead = commit(6)
	harness.report(thirdPublish, workerapi.AgentRunResult{CommitSHA: commit(6), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	if published, _ := harness.store.get(thirdIntegration.ID); published.Publication != publicationPublished ||
		published.PullRequestNumber != opener.PullRequestNumber || harness.pullCreates != 1 {
		t.Fatalf("third graph published %#v after %d creations, want #%d updated", published, harness.pullCreates, opener.PullRequestNumber)
	}

	// The second graph's record disappears: the third graph's next integration must fail closed, not start a new
	// delivery.
	routeChangeRequest(t, harness, thirdIntegration.ID, opener.Branch, 31, "Log the export.")
	harness.store.graphs.mu.Lock()
	delete(harness.store.graphs.graphs, second.ID)
	harness.store.graphs.mu.Unlock()
	harness.handOff(harness.claimUnit("api"), commit(7), "api")
	harness.store.graphs.reconcileAll()
	if unit := harness.unit("integrate"); !strings.Contains(unit.Failure, "cannot be read") {
		t.Fatalf("integration with unreadable ancestry = state %s failure %q, want a closed failure", unit.State, unit.Failure)
	}
	if harness.pullCreates != 1 {
		t.Fatalf("unreadable ancestry opened a pull request: %d creations", harness.pullCreates)
	}
}

// routeChangeRequest delivers a trusted change request on the run that last published the pull request.
func routeChangeRequest(t *testing.T, harness *graphHarness, runID, branch string, id int, body string) {
	t.Helper()
	run, _ := harness.store.get(runID)
	var event gitHubWebhookEvent
	if err := json.Unmarshal([]byte(reviewEvent{id: id, body: body, branch: branch}.json(run)), &event); err != nil {
		t.Fatal(err)
	}
	if outcome, _ := harness.store.applyReviewEvent(requestAccess{}, event); !strings.HasPrefix(outcome, "finding routed") {
		t.Fatalf("change request %d outcome = %q", id, outcome)
	}
}

func readBody(response *http.Response) string {
	body, _ := io.ReadAll(response.Body)
	return string(body)
}

// #992 review 6327899737: a delivery run whose archived record cannot be read refuses the recovered producer instead
// of being treated as "no delivery", which would open a second pull request.
func TestRecoveryFailsClosedOnAnUnreadableDeliveryRun(t *testing.T) {
	harness, opener := publishedGraphWithRoutedChangeRequest(t)
	failed := harness.graph()
	failAndClose(t, harness, failed.ID)
	proposal := recoveryProposalOf(t, harness, failed.ID)
	encoded, _ := json.Marshal(map[string]any{"project_id": proposal.ProjectID, "plan": proposal.Plan})
	harness.store.mu.Lock()
	harness.store.archiveDir = ""
	harness.store.archive = map[string]agentRun{}
	harness.store.archived[opener.ID] = archivedRun{GraphID: opener.GraphID}
	delete(harness.store.items, opener.ID)
	harness.store.mu.Unlock()
	harness.start(string(encoded))
	if unit := harness.unit("api"); unit.State != unitFailed || !strings.Contains(unit.Failure, "cannot be read") {
		t.Fatalf("producer over an unreadable delivery run = %s %q, want a closed failure", unit.State, unit.Failure)
	}
	if harness.pullCreates != 1 {
		t.Fatalf("an unreadable delivery run opened a pull request: %d creations", harness.pullCreates)
	}
}
