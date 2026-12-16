package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func criterionOf(report deliveryReport, unit, contains string) reportCriterion {
	for _, criterion := range report.Criteria {
		if criterion.Unit == unit && strings.Contains(criterion.Criterion, contains) {
			return criterion
		}
	}
	return reportCriterion{}
}

// #705, #707: every acceptance criterion reports its evidence by kind. A provider's own report only claims, Zenchron
// verification and an independent review evidence, and a required browser check stays outstanding until a browser
// check of the exact candidate is recorded, then follows its result.
func TestDeliveryReportStatesEvidencePerCriterion(t *testing.T) {
	harness, run, _ := publishedCandidate(t, true)
	report, _ := harness.deliveryReport(harness.graph().ID)
	if produced := criterionOf(report, "api", "api works"); produced.Status != criterionEvidenced || len(produced.Evidence) != 2 ||
		produced.Evidence[0].Kind != evidenceProviderReported || produced.Evidence[1].Kind != evidenceZenchronVerified {
		t.Fatalf("producer criterion = %#v", produced)
	}
	// A provider's report alone only claims.
	if status := criterionStatus([]reportEvidence{{Kind: evidenceProviderReported, Result: "reported"}}, false); status != criterionClaimed {
		t.Fatalf("provider-only status = %s", status)
	}
	if reviewed := criterionOf(report, "check", "check works"); reviewed.Status != criterionEvidenced || reviewed.Commit != commit(4) ||
		len(reviewed.Evidence) != 1 || reviewed.Evidence[0].Kind != evidenceIndependentReview || reviewed.Evidence[0].Result != "accept" {
		t.Fatalf("review criterion = %#v", reviewed)
	}
	if browser := criterionOf(report, "integrate", "browser"); browser.Status != criterionOutstanding || len(browser.Evidence) != 0 ||
		!strings.Contains(browser.Owner, "evidence") {
		t.Fatalf("browser criterion before any check = %#v", browser)
	}
	// A check of another commit is not evidence for this candidate.
	harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/evidence",
		`{"kind":"browser","commit_sha":"`+commit(7)+`","result":"passed","summary":"Old build.","as_delegate":"`+delegate+`"}`)
	report, _ = harness.deliveryReport(harness.graph().ID)
	if browser := criterionOf(report, "integrate", "browser"); browser.Status != criterionOutstanding {
		t.Fatalf("browser criterion after a check of another commit = %#v", browser)
	}
	// A review of an older commit is not evidence for the current one.
	if evidence := reviewsOf(harness.graph(), harness.unit("integrate"), commit(7), nil); len(evidence) != 0 {
		t.Fatalf("a review was counted for a commit it did not examine: %#v", evidence)
	}
	for _, result := range []string{"failed", "passed"} {
		response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/evidence",
			`{"kind":"browser","commit_sha":"`+commit(4)+`","result":"`+result+`","summary":"Opened / at 390 wide.","as_delegate":"`+delegate+`"}`)
		if response.Code != http.StatusCreated {
			t.Fatalf("record %s browser evidence = %d %s", result, response.Code, response.Body.String())
		}
		report, _ = harness.deliveryReport(harness.graph().ID)
		browser := criterionOf(report, "integrate", "browser")
		// A failed check of this commit keeps the criterion failed: a later pass does not erase it.
		if browser.Status != criterionFailed || len(browser.Evidence) == 0 {
			t.Fatalf("browser criterion after %s evidence = %#v", result, browser)
		}
	}
}

func TestReviewsOfRecoveredProducerUsesAuthenticatedIdentityWithoutProfiles(t *testing.T) {
	graph := workGraph{Units: []workUnit{
		{planUnit: planUnit{Key: "api", Kind: unitProduce, FromRun: "original"}, RunIDs: []string{"recovered"}},
		{planUnit: planUnit{Key: "review-api", Kind: unitReview, DependsOn: []string{"api"}},
			RunIDs: []string{"review"}, Verdict: "accept"},
	}}
	runs := map[string]agentRun{
		"original":  {ID: "original", AgentID: "profile-a", CommitSHA: commit(7)},
		"recovered": {ID: "recovered", AgentID: "profile-a", CommitSHA: commit(7)},
		"review":    {ID: "review", AgentID: "profile-a", BaseCommit: commit(7)},
	}
	evidence := reviewsOf(graph, *graph.unit("api"), commit(7), runs)
	if len(evidence) != 1 || evidence[0].Kind != evidenceSameProfileReview {
		t.Fatalf("recovered producer review evidence = %#v, want same-profile classification", evidence)
	}
}

func TestReviewsOfIntegratedCandidateIncludesEveryProducer(t *testing.T) {
	graph := workGraph{Units: []workUnit{
		{planUnit: planUnit{Key: "api", Kind: unitProduce}, RunIDs: []string{"api-run"}},
		{planUnit: planUnit{Key: "ui", Kind: unitProduce}, RunIDs: []string{"ui-run"}},
		{planUnit: planUnit{Key: "integrate", Kind: unitIntegrate, DependsOn: []string{"api", "ui"}},
			Inputs: []workerapi.MergeInput{{Branch: "api-branch", Commit: commit(1)}, {Branch: "ui-branch", Commit: commit(2)}}},
		{planUnit: planUnit{Key: "review-integrate", Kind: unitReview, DependsOn: []string{"integrate"}},
			RunIDs: []string{"review"}, Verdict: "accept"},
	}}
	runs := map[string]agentRun{
		"api-run": {ID: "api-run", AgentID: "profile-api", Branch: "api-branch", CommitSHA: commit(1)},
		"ui-run":  {ID: "ui-run", AgentID: "profile-ui", Branch: "ui-branch", CommitSHA: commit(2)},
		"review":  {ID: "review", AgentID: "profile-ui", BaseCommit: commit(9)},
	}
	evidence := reviewsOf(graph, *graph.unit("integrate"), commit(9), runs)
	if len(evidence) != 1 || evidence[0].Kind != evidenceSameProfileReview {
		t.Fatalf("integrated review evidence = %#v, want same-profile classification for one contributing producer", evidence)
	}
}

func TestSameProfileFailsClosedWhenIdentityIsUnknown(t *testing.T) {
	if !sameProfile(agentRun{}, agentRun{AgentID: "profile-a"}) {
		t.Fatal("an unknown reviewer identity was treated as independent")
	}
	if !sameProfile(agentRun{AgentID: "profile-a"}, agentRun{AgentID: "profile-a"}) {
		t.Fatal("matching authenticated agent identities were not treated as the same profile")
	}
}
