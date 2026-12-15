package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// remediationReadyToPublish publishes a WorkGraph pull request, routes a trusted change request on it to the producer,
// and takes the remediation through integration and an accepting review. It returns the run that opened the pull
// request and the remediation's integration run.
func remediationReadyToPublish(t *testing.T) (*graphHarness, agentRun, workerapi.AgentRunCommand) {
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
	harness.handOff(harness.claimUnit("api"), commit(2), "api")
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: commit(5), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(5), `{"review":{"verdict":"accept"}}`)
	return harness, opener, integration
}

// #988: the remediation of a change request updates the pull request under review. The integration starts from what
// that pull request shows, the worker pushes the reviewed candidate to its branch, and GitHub is never asked for a
// second pull request. A push GitHub does not show yet is a retryable failure, not a new pull request.
func TestRemediationUpdatesTheReviewedPullRequest(t *testing.T) {
	harness, opener, integration := remediationReadyToPublish(t)
	remediation, _ := harness.store.get(integration.ID)
	if remediation.ID == opener.ID || remediation.DeliveryRunID != opener.ID || remediation.DeliveryHead != commit(4) ||
		len(integration.Merge) != 2 || integration.Merge[0] != (workerapi.MergeInput{Branch: opener.Branch, Commit: commit(4)}) {
		t.Fatalf("the remediation integration does not continue the published pull request: %#v merging %#v", remediation, integration.Merge)
	}
	harness.authorizePublication(integration.ID, commit(5))
	harness.nothingToClaim()
	harness.heartbeatWithFeatures(workerapi.FeaturePublishBranch)
	publish := harness.claimUnit("integrate")
	if publish.ID != integration.ID || publish.PublishBranch != opener.Branch || publish.PublishCommit != commit(5) {
		t.Fatalf("publication command = branch %q commit %q, want %q at %s", publish.PublishBranch, publish.PublishCommit, opener.Branch, commit(5))
	}
	harness.report(publish, workerapi.AgentRunResult{CommitSHA: commit(5), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	if pending, _ := harness.store.get(integration.ID); pending.Publication == publicationPublished || pending.PullRequestURL != "" ||
		!strings.Contains(pending.PullRequestError, "does not show the candidate") {
		t.Fatalf("a push GitHub does not show was recorded as %#v", pending)
	}
	harness.pullHead = commit(5)
	harness.call(http.MethodPost, "/api/v1/agent-runs/"+integration.ID+"/publish", `{"candidate_sha":"`+commit(5)+`"}`)
	published, _ := harness.store.get(integration.ID)
	if published.Publication != publicationPublished || published.PullRequestNumber != opener.PullRequestNumber ||
		published.PullRequestURL != opener.PullRequestURL || harness.pullCreates != 1 {
		t.Fatalf("remediation published %#v after %d pull request creations, want #%d updated", published, harness.pullCreates, opener.PullRequestNumber)
	}
	if graph := harness.graph(); graph.Status != graphCompleted || graph.unit("integrate").PullRequestURL != opener.PullRequestURL {
		t.Fatalf("graph after remediation = %s with pull request %q", graph.Status, graph.unit("integrate").PullRequestURL)
	}
	if current, _ := harness.store.runForPullRequest("github.com/acme/platform", opener.PullRequestNumber); current.ID != integration.ID {
		t.Fatalf("pull request #%d resolves to run %s, want the remediation %s", opener.PullRequestNumber, current.ID, integration.ID)
	}
}

// A pull request changed outside Zenchron, closed or merged is never updated, and no second one is opened for it.
func TestRemediationRefusesAPullRequestItMayNoLongerUpdate(t *testing.T) {
	harness, _, integration := remediationReadyToPublish(t)
	publish := func() string {
		response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+integration.ID+"/publish", `{"candidate_sha":"`+commit(5)+`"}`)
		if response.Code != http.StatusConflict {
			t.Fatalf("publication returned HTTP %d: %s", response.Code, response.Body.String())
		}
		return response.Body.String()
	}
	harness.pullHead = commit(7)
	if refusal := publish(); !strings.Contains(refusal, "changed outside Zenchron") {
		t.Fatalf("an externally changed pull request = %q", refusal)
	}
	harness.pullHead, harness.pullMerged = commit(4), true
	if refusal := publish(); !strings.Contains(refusal, "closed or merged") {
		t.Fatalf("a merged pull request = %q", refusal)
	}
	if run, _ := harness.store.get(integration.ID); run.publicationAuthorized(commit(5)) || harness.pullCreates != 1 {
		t.Fatalf("a refused continuation was authorized or opened a pull request: %d creations", harness.pullCreates)
	}
}

// #988, two rounds: after a remediation updated the pull request, a second change request on its new head is
// admitted (the pull request still comes from the opener's branch, not the newest run's), routed, remediated from that
// head and published onto the same pull request again.
func TestASecondChangeRequestOnTheUpdatedPullRequestIsRemediatedOnIt(t *testing.T) {
	harness, opener, first := remediationReadyToPublish(t)
	harness.heartbeatWithFeatures(workerapi.FeaturePublishBranch)
	harness.authorizePublication(first.ID, commit(5))
	harness.pullHead = commit(5)
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(5), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.reviews = `[{"id":31,"state":"CHANGES_REQUESTED","commit_id":"` + commit(5) +
		`","body":"Bound the export size.","author_association":"OWNER","user":{"login":"owner"}}]`
	response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+first.ID+"/sync-reviews", "")
	if body := response.Body.String(); response.Code != http.StatusOK || !strings.Contains(body, "review 31: finding routed") {
		t.Fatalf("second change request on the updated pull request = %d %s", response.Code, body)
	}
	harness.handOff(harness.claimUnit("api"), commit(3), "api")
	second := harness.claimUnit("integrate")
	if run, _ := harness.store.get(second.ID); run.DeliveryRunID != opener.ID || run.DeliveryHead != commit(5) ||
		second.Merge[0] != (workerapi.MergeInput{Branch: workerapi.AgentRunBranch(first.ID), Commit: commit(5)}) {
		t.Fatalf("second round does not continue from the updated head: %#v merging %#v", run, second.Merge)
	}
	harness.report(second, workerapi.AgentRunResult{CommitSHA: commit(6), BaseCommit: commit(9), Output: "Merged.",
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(6), `{"review":{"verdict":"accept"}}`)
	harness.authorizePublication(second.ID, commit(6))
	publish := harness.claimUnit("integrate")
	harness.pullHead = commit(6)
	harness.report(publish, workerapi.AgentRunResult{CommitSHA: commit(6), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	published, _ := harness.store.get(second.ID)
	if publish.PublishBranch != opener.Branch || published.Publication != publicationPublished ||
		published.PullRequestNumber != opener.PullRequestNumber || harness.pullCreates != 1 {
		t.Fatalf("second round published to %q as %#v after %d creations", publish.PublishBranch, published, harness.pullCreates)
	}
}

// #992: a graph that published a pull request and then failed can be closed, so its objective can be recovered through
// the governed recovery path; the pull request is left untouched. An unfinished published graph still cannot be closed.
func TestAFailedPublishedGraphCanBeClosedForRecovery(t *testing.T) {
	harness, _, _ := remediationReadyToPublish(t)
	graphID := harness.graph().ID
	cancel := func() int { return harness.call(http.MethodPost, "/api/v1/work-graphs/"+graphID+"/cancel", "").Code }
	if code := cancel(); code != http.StatusConflict {
		t.Fatalf("closing an unfinished graph with a pull request = HTTP %d, want 409", code)
	}
	// A unit failure the graph cannot retry past, as when the integrate unit used all of its runs.
	harness.store.graphs.mu.Lock()
	graph := harness.store.graphs.graphs[graphID]
	graph.unit("integrate").Failure = "Verification of the combined candidate failed."
	harness.store.graphs.mu.Unlock()
	harness.store.graphs.reconcileAll()
	if failed := harness.graph(); failed.Status != graphFailed {
		t.Fatalf("graph = %s, want failed", failed.Status)
	}
	if code := cancel(); code != http.StatusOK {
		t.Fatalf("closing a failed graph with a pull request = HTTP %d, want 200", code)
	}
	if closed := harness.graph(); closed.Status != graphCancelled || harness.pullCloseCalls != 0 {
		t.Fatalf("closed graph = %s after %d pull request closes, want cancelled and the pull request untouched", closed.Status, harness.pullCloseCalls)
	}
	if response := harness.call(http.MethodGet, "/api/v1/work-graphs/"+graphID+"/recovery-plan", ""); response.Code != http.StatusOK {
		t.Fatalf("recovery plan of the closed graph = HTTP %d: %s", response.Code, response.Body.String())
	}
}

// #1039: a remediation pushed under recorded authority is recorded on its pull request by the control plane's own
// background pass once GitHub shows it. Nobody signs in to call publish again, nothing is authorized anew, and a repeated
// pass records nothing twice.
func TestPushedRemediationIsRecordedWithoutAPersonOnceGitHubShowsIt(t *testing.T) {
	harness, opener, integration := remediationReadyToPublish(t)
	harness.authorizePublication(integration.ID, commit(5))
	harness.heartbeatWithFeatures(workerapi.FeaturePublishBranch)
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(5), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	ctx := context.Background()
	harness.store.observePushedContinuations(ctx)
	if pending, _ := harness.store.get(integration.ID); pending.Publication != publicationPullRequestFailed || pending.Publishing {
		t.Fatalf("a push GitHub does not show yet was recorded as %#v", pending)
	}
	harness.pullHead = commit(5)
	harness.store.observePushedContinuations(ctx)
	harness.store.observePushedContinuations(ctx)
	published, _ := harness.store.get(integration.ID)
	if published.Publication != publicationPublished || published.PullRequestNumber != opener.PullRequestNumber ||
		published.PullRequestURL != opener.PullRequestURL || published.Publishing || harness.pullCreates != 1 ||
		len(published.PublicationAuthorizations) != 1 {
		t.Fatalf("observed remediation = %#v after %d pull request creations", published, harness.pullCreates)
	}
	if graph := harness.graph(); graph.Status != graphCompleted || graph.unit("integrate").PullRequestURL != opener.PullRequestURL {
		t.Fatalf("graph after the observed remediation = %s with pull request %q", graph.Status, graph.unit("integrate").PullRequestURL)
	}
	observed, recorded := 0, 0
	for _, event := range harness.events(integration.ID, "") {
		if strings.HasPrefix(event.Message, "Zenchron service observed pull request") &&
			strings.Contains(event.Message, localOperator+" authorized pull request creation for candidate "+commit(5)) {
			observed++
		}
		if strings.HasPrefix(event.Message, "Publication: "+publicationPublished) {
			recorded++
		}
	}
	if observed != 1 || recorded != 1 {
		t.Fatalf("service observation events = %d, publication events = %d, want 1 each", observed, recorded)
	}
}

func TestCancelledBackgroundPassReleasesEveryLeasedContinuation(t *testing.T) {
	harness, _, integration := remediationReadyToPublish(t)
	harness.authorizePublication(integration.ID, commit(5))
	harness.heartbeatWithFeatures(workerapi.FeaturePublishBranch)
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(5), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})

	run, _ := harness.store.get(integration.ID)
	ids := []string{run.ID}
	for index := 1; index < 3; index++ {
		copy := run
		copy.ID = fmt.Sprintf("%032x", index)
		harness.store.mu.Lock()
		harness.store.items[copy.ID] = copy
		harness.store.mu.Unlock()
		ids = append(ids, copy.ID)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	controlPlane{objectives: harness.store.graphs.objectives}.runBackground(ctx)

	for _, id := range ids {
		current, exists := harness.store.get(id)
		if !exists || current.Publishing || current.Publication != publicationPullRequestFailed {
			t.Errorf("cancelled pass left continuation %q in state %#v, exists=%t", id, current, exists)
		}
	}
}

// #1039: the background pass only observes. A pull request changed outside Zenchron, closed or merged is left for a
// person, exactly as a publish request would refuse it.
func TestBackgroundObservationLeavesAPullRequestItMayNoLongerUpdate(t *testing.T) {
	harness, _, integration := remediationReadyToPublish(t)
	harness.authorizePublication(integration.ID, commit(5))
	harness.heartbeatWithFeatures(workerapi.FeaturePublishBranch)
	harness.report(harness.claimUnit("integrate"), workerapi.AgentRunResult{CommitSHA: commit(5), BranchPushed: true,
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	before := len(harness.events(integration.ID, ""))
	for _, change := range []func(){func() { harness.pullHead = commit(7) }, func() { harness.pullHead, harness.pullMerged = commit(5), true }} {
		change()
		harness.store.observePushedContinuations(context.Background())
		if run, _ := harness.store.get(integration.ID); run.Publication != publicationPullRequestFailed || run.Publishing {
			t.Fatalf("a pull request Zenchron may not update was recorded as %#v", run)
		}
	}
	if after := len(harness.events(integration.ID, "")); after != before || harness.pullCreates != 1 {
		t.Fatalf("refused observations added %d events and made %d pull request creations", after-before, harness.pullCreates)
	}
}
