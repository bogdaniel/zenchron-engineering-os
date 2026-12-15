package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #992: once a graph's pull request exists, a fresh producer run (a retry after its run is exhausted) builds on the
// delivery head, so the integration that follows merges cleanly instead of conflicting with work the producer's
// branch never contained (graph dc90a683, run 27b0907e).
func TestRemediationProducerBuildsOnTheDeliveryHead(t *testing.T) {
	harness, opener := publishedGraphWithRoutedChangeRequest(t)
	graphID := harness.graph().ID
	// The routed finding requeues the producer's run; it fails until it has used all of its attempts.
	for harness.unit("api").Failure == "" {
		harness.report(harness.claimUnit("api"), workerapi.AgentRunResult{Status: "failed", TerminationReason: workerapi.TerminationProviderExit})
	}
	if code := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graphID+"/units/api/retry", "").Code; code != http.StatusOK {
		t.Fatalf("retry = HTTP %d", code)
	}
	remediation := harness.claimUnit("api")
	if len(remediation.BuildOn) == 0 || remediation.BuildOn[0] != (workerapi.MergeInput{Branch: opener.Branch, Commit: commit(4)}) {
		t.Fatalf("remediation producer builds on %#v, want the delivery head %s at %s first", remediation.BuildOn, opener.Branch, commit(4))
	}
}

// #992: recovering a failed published graph keeps its pull request and its unresolved findings. The recovery plan
// names the graph it recovers; the new graph carries the unresolved finding with its provenance (also after a
// restart), its producer builds on the delivery head, and its integration publishes onto the same pull request.
func TestRecoveryContinuesThePullRequestAndItsUnresolvedFindings(t *testing.T) {
	harness, opener := publishedGraphWithRoutedChangeRequest(t)
	failed := harness.graph()
	harness.store.graphs.mu.Lock()
	harness.store.graphs.graphs[failed.ID].unit("integrate").Failure = "The unit used all 6 of its runs."
	harness.store.graphs.mu.Unlock()
	harness.store.graphs.reconcileAll()
	if code := harness.call(http.MethodPost, "/api/v1/work-graphs/"+failed.ID+"/cancel", "").Code; code != http.StatusOK {
		t.Fatalf("close the failed published graph = HTTP %d", code)
	}
	var proposal recoveryProposal
	if err := json.NewDecoder(harness.call(http.MethodGet, "/api/v1/work-graphs/"+failed.ID+"/recovery-plan", "").Body).Decode(&proposal); err != nil ||
		proposal.Plan.RecoversGraphID != failed.ID {
		t.Fatalf("recovery plan = %+v, %v", proposal, err)
	}
	encoded, _ := json.Marshal(map[string]any{"project_id": proposal.ProjectID, "plan": proposal.Plan})
	recovery := harness.start(string(encoded))
	if recovery.RecoversGraphID != failed.ID {
		t.Fatalf("recovery graph recovers %q, want %s", recovery.RecoversGraphID, failed.ID)
	}
	// A recovered graph is not recovered twice, and an active graph is not recovered at all: either would continue a
	// stale delivery head and drop the newer graph's findings.
	if response := harness.call(http.MethodGet, "/api/v1/work-graphs/"+failed.ID+"/recovery-plan", ""); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "already recovered by "+recovery.ID) {
		t.Fatalf("second recovery plan = %d %s", response.Code, response.Body.String())
	}
	lineage := messagesOf(failed, messageFinding)[0].ID
	carried := func(graph workGraph) bool {
		for _, message := range graph.Messages {
			// #1025: the carried finding keeps its lineage, which the successor's finding evidence cites.
			if message.Type == messageFinding && strings.Contains(message.Body, "Reject empty CSV rows.") && len(message.Notes) > 0 &&
				message.Lineage == lineage &&
				strings.Contains(message.Notes[0], "Carried from work graph "+failed.ID) && len(message.To) == 1 && message.To[0] == "api" {
				return true
			}
		}
		return false
	}
	if !carried(recovery) {
		t.Fatalf("recovery graph did not carry the unresolved finding: %#v", recovery.Messages)
	}
	reopened, err := openWorkGraphStore(harness.store.graphs.path, harness.store, harness.store.graphs.objectives,
		harness.store.graphs.agents, harness.store.graphs.workflows)
	if err != nil || reopened.findGraphLocked(recovery.ID) == nil || reopened.findGraphLocked(recovery.ID).RecoversGraphID != failed.ID ||
		!carried(*reopened.findGraphLocked(recovery.ID)) {
		t.Fatalf("restart lost the recovery link or the carried finding: %v", err)
	}
	producer := harness.claimUnit("api")
	if len(producer.BuildOn) == 0 || producer.BuildOn[0] != (workerapi.MergeInput{Branch: opener.Branch, Commit: commit(4)}) {
		t.Fatalf("recovered producer builds on %#v, want the delivery head first", producer.BuildOn)
	}
	harness.handOff(producer, commit(2), "api")
	integration := harness.claimUnit("integrate")
	run, _ := harness.store.get(integration.ID)
	if run.DeliveryRunID != opener.ID || run.DeliveryHead != commit(4) || integration.Merge[0] != (workerapi.MergeInput{Branch: opener.Branch, Commit: commit(4)}) {
		t.Fatalf("recovered integration does not continue the pull request: %#v merging %#v", run, integration.Merge)
	}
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
	published, _ := harness.store.get(integration.ID)
	if publish.PublishBranch != opener.Branch || published.Publication != publicationPublished ||
		published.PullRequestNumber != opener.PullRequestNumber || harness.pullCreates != 1 {
		t.Fatalf("recovery published to %q as %#v after %d creations, want #%d updated", publish.PublishBranch, published,
			harness.pullCreates, opener.PullRequestNumber)
	}
	for target, want := range map[string]string{failed.ID: "already recovered by " + recovery.ID, recovery.ID: "not a failed or cancelled graph"} {
		again := proposal.Plan
		again.RecoversGraphID = target
		again.Summary += " (recovering " + target + ")"
		body, _ := json.Marshal(map[string]any{"project_id": proposal.ProjectID, "plan": again})
		plan, response := harness.propose(string(body))
		if response.StatusCode != http.StatusCreated {
			t.Fatalf("propose recovery of %s = HTTP %d", target, response.StatusCode)
		}
		if refused := harness.call(http.MethodPost, fmt.Sprintf("/api/v1/objectives/%s/plans/%d/approve", harness.objectiveID, plan.Revision), ""); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), want) {
			t.Fatalf("approve recovery of %s = %d %s, want %q", target, refused.Code, refused.Body.String(), want)
		}
	}
}

// publishedGraphWithRoutedChangeRequest publishes a graph's pull request and routes a trusted change request on it to
// the producer, leaving the remediation unclaimed. It returns the run that opened the pull request.
func publishedGraphWithRoutedChangeRequest(t *testing.T) (*graphHarness, agentRun) {
	t.Helper()
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	first := harness.claimUnit("integrate")
	harness.report(first, workerapi.AgentRunResult{CommitSHA: commit(4), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(4), `{"review":{"verdict":"accept"}}`)
	harness.authorizePublication(first.ID, commit(4))
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(4), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	opener, _ := harness.store.get(first.ID)
	harness.pullRef = opener.Branch
	var event gitHubWebhookEvent
	if err := json.Unmarshal([]byte(reviewEvent{id: 8, body: "Reject empty CSV rows."}.json(opener)), &event); err != nil {
		t.Fatal(err)
	}
	if outcome, _ := harness.store.applyReviewEvent(requestAccess{}, event); !strings.HasPrefix(outcome, "finding routed") {
		t.Fatalf("change request outcome = %q", outcome)
	}
	return harness, opener
}
