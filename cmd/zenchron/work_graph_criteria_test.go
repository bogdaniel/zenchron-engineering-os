package main

import (
	"net/http"
	"strings"
	"testing"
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
		response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/evidence?as_delegate=x",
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
