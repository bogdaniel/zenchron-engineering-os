package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// classedFinding and classedReport decode the evidence classes of a delivery report (#1022) from its JSON, as a reader
// of GET /api/v1/work-graphs/{id}/report sees them.
type classedFinding struct {
	MessageID     string `json:"message_id"`
	Lineage       string `json:"lineage"`
	Origin        string `json:"origin"`
	Title         string `json:"title"`
	Severity      string `json:"severity"`
	Commit        string `json:"commit"`
	Subject       string `json:"subject"`
	EvidenceClass string `json:"evidence_class"`
	Basis         string `json:"basis"`
	Blocking      bool   `json:"blocking"`
	History       []struct {
		Commit        string `json:"commit"`
		EvidenceClass string `json:"evidence_class"`
	} `json:"history"`
}

type classedReport struct {
	FindingEvidence []classedFinding `json:"finding_evidence"`
	Criteria        []struct {
		Unit     string `json:"unit"`
		Evidence []struct {
			Kind          string `json:"kind"`
			Result        string `json:"result"`
			EvidenceClass string `json:"evidence_class"`
		} `json:"evidence"`
	} `json:"criteria"`
	Units []struct {
		Key        string `json:"key"`
		Executions []struct {
			ReviewVerdict string `json:"review_verdict"`
			ReviewOutcome string `json:"review_outcome"`
		} `json:"executions"`
	} `json:"units"`
}

func decodeClassed(t *testing.T, body []byte) classedReport {
	t.Helper()
	var report classedReport
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("decode report: %v: %s", err, body)
	}
	return report
}

// classedReport reads the graph's report through the API.
func (harness *graphHarness) classedReport() classedReport {
	harness.t.Helper()
	_, body := harness.deliveryReport(harness.graph().ID)
	return decodeClassed(harness.t, []byte(body))
}

// classedBuild builds the report from graph and runs directly, for records the API cannot produce.
func classedBuild(t *testing.T, graph workGraph, runs map[string]agentRun) classedReport {
	t.Helper()
	body, err := json.Marshal(buildDeliveryReport(graph, runs, nil))
	if err != nil {
		t.Fatal(err)
	}
	return decodeClassed(t, body)
}

func classedOf(t *testing.T, report classedReport, match func(classedFinding) bool) classedFinding {
	t.Helper()
	index := slices.IndexFunc(report.FindingEvidence, match)
	if index < 0 {
		t.Fatalf("no finding evidence matches in %#v", report.FindingEvidence)
	}
	return report.FindingEvidence[index]
}

func titled(title string) func(classedFinding) bool {
	return func(finding classedFinding) bool { return finding.Title == title }
}

func ofLineage(lineage string) func(classedFinding) bool {
	return func(finding classedFinding) bool { return finding.Lineage == lineage }
}

// #1022: a reviewer's finding states a claim nothing has checked yet. Its class is UNVERIFIED whatever severity the
// reviewer gave it, and it blocks as a #1025 obligation; severity, class and blocking are reported apart.
func TestReviewFindingIsUnverifiedAndBlockingWhateverItsSeverity(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	harness.integrate(commit(4))
	harness.verdict(harness.claimUnit("check"), commit(4), `{"review":{"verdict":"block","findings":[`+
		`{"title":"Header row is missing","file":"api.go","severity":"high"},{"title":"Typo in a comment","severity":"low"}]}}`)
	report := harness.classedReport()
	for _, want := range []struct{ title, severity string }{{"Header row is missing", "high"}, {"Typo in a comment", "low"}} {
		finding := classedOf(t, report, titled(want.title))
		if finding.Origin != "review" || finding.EvidenceClass != classUnverified || !finding.Blocking ||
			finding.Severity != want.severity || finding.Commit != commit(4) || finding.Lineage != finding.MessageID {
			t.Errorf("%s = %#v, want an unverified blocking review finding of severity %s on %s", want.title, finding,
				want.severity, commit(4))
		}
	}
}

// #1022: a person's finding evidence decides the class on the head it names, and only there. Failed evidence confirms
// the finding; passed evidence on a later head finds no counterexample there, and on the very head the finding named
// disproves it. The next head is unverified again, and the earlier classes stay in the finding's history.
func TestFindingEvidenceClassFollowsAPersonsRecordOnTheExactHead(t *testing.T) {
	harness, runID, lineage := obligationGraph(t)
	if response := harness.findingEvidence(runID, commit(5), "failed", "", lineage); response.Code != http.StatusCreated {
		t.Fatalf("failed finding evidence = HTTP %d: %s", response.Code, response.Body.String())
	}
	if finding := classedOf(t, harness.classedReport(), ofLineage(lineage)); finding.EvidenceClass != classConfirmed ||
		!finding.Blocking || finding.Subject != commit(5) || !strings.Contains(finding.Basis, "failed") {
		t.Fatalf("after failed evidence the finding is %#v, want confirmed and blocking on %s", finding, commit(5))
	}
	correction, _ := json.Marshal(map[string]any{"kind": "finding", "commit_sha": commit(5), "result": "passed",
		"summary": "Re-ran it on a fresh build.", "findings": []string{lineage}, "supersedes": 0, "reason": "The build was stale."})
	if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+runID+"/evidence", string(correction)); response.Code != http.StatusCreated {
		t.Fatalf("correct the failed evidence = HTTP %d: %s", response.Code, response.Body.String())
	}
	if finding := classedOf(t, harness.classedReport(), ofLineage(lineage)); finding.EvidenceClass != classNoCounterexample ||
		!finding.Blocking || finding.Commit != commit(4) {
		t.Fatalf("after passed evidence on a later head the finding is %#v, want no counterexample found and still blocking", finding)
	}
	graph := harness.graph()
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/findings", `{"candidate_sha":"`+commit(5)+
		`","title":"Totals are wrong","body":"The footer sums the wrong column."}`); response.Code != http.StatusOK {
		t.Fatalf("operator finding = HTTP %d: %s", response.Code, response.Body.String())
	}
	operator := classedOf(t, harness.classedReport(), titled("Totals are wrong"))
	if operator.Origin != "operator" || operator.EvidenceClass != classUnverified || !operator.Blocking {
		t.Fatalf("operator finding = %#v, want unverified and blocking", operator)
	}
	if response := harness.findingEvidence(runID, commit(5), "passed", "", operator.Lineage); response.Code != http.StatusCreated {
		t.Fatalf("finding evidence = HTTP %d: %s", response.Code, response.Body.String())
	}
	// A person's passed evidence is recorded and classed, but only a Chronwarden decision clears an obligation (#1087).
	if finding := classedOf(t, harness.classedReport(), ofLineage(operator.Lineage)); finding.EvidenceClass != classDisproven ||
		!finding.Blocking {
		t.Fatalf("after passed evidence on the head it named the operator finding is %#v, want disproven and still blocking", finding)
	}
	harness.handOff(harness.claimUnit("api"), commit(3), "api")
	harness.integrate(commit(6))
	harness.verdict(harness.claimUnit("check"), commit(6), acceptCandidate)
	report := harness.classedReport()
	for lineage, earlier := range map[string]string{lineage: classNoCounterexample, operator.Lineage: classDisproven} {
		finding := classedOf(t, report, ofLineage(lineage))
		if finding.EvidenceClass != classUnverified || !finding.Blocking || finding.Subject != commit(6) ||
			len(finding.History) != 1 || finding.History[0].Commit != commit(5) || finding.History[0].EvidenceClass != earlier {
			t.Errorf("on the next head %s is %#v, want unverified and blocking with %s on %s in its history", lineage, finding,
				earlier, commit(5))
		}
	}
}

// zenchronFindingsGraph raises a verification finding on the api run's first attempt, whose second attempt then passes,
// and a merge-conflict finding against ui. It returns the harness and the api run's id.
func zenchronFindingsGraph(t *testing.T) (*graphHarness, string) {
	t.Helper()
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), unitJSON("ui", unitProduce, harness.second.ID),
		unitJSON("integrate", unitIntegrate, "", "api", "ui"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	api, ui := harness.claimUnit("api"), harness.claimUnit("ui")
	harness.store.appendEvents(api.ID, api.Attempts, workerapi.AgentRunEvent{Kind: "verification", Message: "failed: go test ./..."})
	harness.report(api, workerapi.AgentRunResult{Status: "failed", CommitSHA: commit(1), BaseCommit: commit(9),
		Verification: workerapi.VerificationFailed, TerminationReason: workerapi.TerminationVerification, Error: "Verification failed."})
	harness.handOff(harness.claimUnit("api"), commit(3), "api")
	harness.handOff(ui, commit(2), "ui")
	integration := harness.claimUnit("integrate")
	conflict, _ := json.Marshal(map[string]any{"integration": workerapi.MergeResult{
		Merged: integration.Merge[:1], ConflictBranch: ui.Branch, ConflictFiles: []string{"export.go"}}})
	harness.report(integration, workerapi.AgentRunResult{Status: "failed", Error: "Candidates conflict.",
		TerminationReason: workerapi.TerminationMergeConflict, Result: string(conflict)})
	return harness, api.ID
}

// #1022: Zenchron's own findings are confirmed by the worker's receipt for the attempt that raised them, even after a
// later attempt of the same run moved on and passed; neither is an obligation.
func TestZenchronFindingsAreConfirmedByTheWorkersReceipt(t *testing.T) {
	harness, apiRun := zenchronFindingsGraph(t)
	report := harness.classedReport()
	verification := classedOf(t, report, titled(verificationFindingTitle))
	digest := messagesOf(harness.graph(), messageFinding)[0].OutputDigest
	if verification.Origin != "verification" || verification.EvidenceClass != classConfirmed || verification.Blocking ||
		!strings.Contains(verification.Basis, apiRun) || digest == "" || !strings.Contains(verification.Basis, digest[:12]) {
		t.Fatalf("verification finding = %#v, want confirmed by run %s with output digest %.12s", verification, apiRun, digest)
	}
	if conflict := classedOf(t, report, titled("Merge conflict with work that is already integrated")); conflict.Origin != "merge_conflict" ||
		conflict.EvidenceClass != classConfirmed || conflict.Blocking {
		t.Fatalf("merge-conflict finding = %#v, want confirmed", conflict)
	}
}

// #1022: a receipt confirms only when it is bound to this repository and to the exact attempt, commit and verification
// environment the finding names; anything else leaves the finding unverified, never confirmed.
func TestUnboundReceiptNeverConfirms(t *testing.T) {
	harness, apiRun := zenchronFindingsGraph(t)
	graph := harness.graph()
	attempt := func(run *agentRun) *agentRunAttempt {
		run.AttemptLog = slices.Clone(run.AttemptLog)
		return &run.AttemptLog[0]
	}
	rows := []struct {
		name   string
		mutate func(*agentRun)
	}{
		{"another repository", func(run *agentRun) { run.Repository = "github.com/other/shop" }},
		{"an attempt on another commit", func(run *agentRun) { attempt(run).CommitSHA = commit(8) }},
		{"an attempt that did not fail verification", func(run *agentRun) { attempt(run).TerminationReason = workerapi.TerminationCompleted }},
		{"another verification environment", func(run *agentRun) {
			run.VerificationPreference = verificationVM
			attempt(run).VerificationEnvironment = &workerapi.VerificationEnvironment{Kind: workerapi.VerificationEnvironmentHostConfined}
		}},
		{"missing required verification environment", func(run *agentRun) {
			run.VerificationPreference = verificationVM
			attempt(run).VerificationEnvironment = nil
		}},
		{"a missing run", nil},
	}
	for _, row := range rows {
		runs := harness.store.unitRuns(graph.ID)
		if row.mutate == nil {
			delete(runs, apiRun)
		} else {
			run := runs[apiRun]
			row.mutate(&run)
			runs[apiRun] = run
		}
		finding := classedOf(t, classedBuild(t, graph, runs), titled(verificationFindingTitle))
		if finding.EvidenceClass != classUnverified || !strings.HasPrefix(finding.Basis, "receipt not bound") {
			t.Errorf("with %s the verification finding is %#v, want unverified with an unbound receipt", row.name, finding)
		}
	}
}

func TestReceiptProblemRequiresRecordedRequiredVerificationEnvironment(t *testing.T) {
	run := agentRun{VerificationPreference: verificationVM}
	attempt := agentRunAttempt{Attempt: 1, TerminationReason: workerapi.TerminationVerification, CommitSHA: commit(1)}
	message := graphMessage{Commit: commit(1), OutputDigest: strings.Repeat("a", 64)}
	if problem := receiptProblem("verification", message, run, attempt); problem == "" {
		t.Fatal("verification receipt without an environment was accepted under an explicit VM requirement")
	}
	attempt.VerificationEnvironment = &workerapi.VerificationEnvironment{Kind: workerapi.VerificationEnvironmentVM}
	if problem := receiptProblem("verification", message, run, attempt); problem != "" {
		t.Fatalf("verification receipt with the required environment was rejected: %s", problem)
	}
}

// #1022: an attempt that ended without an admissible result is a protocol failure, not a defect: nothing was tested.
// Without its run record it says nothing at all.
func TestMissingResultFindingIsAProtocolFailureNotADefect(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	api := harness.claimUnit("api")
	harness.report(api, workerapi.AgentRunResult{CommitSHA: commit(1), BaseCommit: commit(9), Output: "Done, no result block."})
	finding := classedOf(t, harness.classedReport(), titled(admissibleResultMissingTitle))
	if finding.Origin != "protocol_failure" || finding.EvidenceClass != classNotTested || finding.Blocking {
		t.Fatalf("missing-result finding = %#v, want a not-tested protocol failure", finding)
	}
	graph := harness.graph()
	runs := harness.store.unitRuns(graph.ID)
	delete(runs, api.ID)
	if finding := classedOf(t, classedBuild(t, graph, runs), titled(admissibleResultMissingTitle)); finding.EvidenceClass != classUnverified {
		t.Fatalf("missing-result finding without its run = %#v, want unverified", finding)
	}
}

// #1022: a provider failure, a malformed or foreign result, an unable reviewer, a modified or stale subject are told
// apart from a valid block and accept. None of them reports a verdict, adds review evidence or a finding, or finds no
// counterexample.
func TestReviewOutcomeSeparatesFailuresFromABlock(t *testing.T) {
	rows := []struct {
		name, outcome, verdict string
		result                 workerapi.AgentRunResult
	}{
		{"a provider failure", "provider_failure", "", workerapi.AgentRunResult{Status: "failed", BaseCommit: commit(1),
			TerminationReason: workerapi.TerminationProviderExit, Error: "The provider exited.", Result: acceptCandidate}},
		{"a block without findings", "protocol_failure", "", workerapi.AgentRunResult{BaseCommit: commit(1), Result: `{"review":{"verdict":"block"}}`}},
		{"a producer's result", "protocol_failure", "", workerapi.AgentRunResult{BaseCommit: commit(1), Result: `{"handoff":{"summary":"Done."}}`}},
		{"an unable reviewer", "unable", "unable", workerapi.AgentRunResult{BaseCommit: commit(1),
			Result: `{"review":{"verdict":"unable","reason":"The checkout was empty."}}`}},
		{"a stale subject", "stale_subject", "", workerapi.AgentRunResult{BaseCommit: commit(7), Result: acceptCandidate}},
		{"a modified subject", "modified_subject", "", workerapi.AgentRunResult{BaseCommit: commit(1), CommitSHA: commit(8), Result: acceptCandidate}},
		{"a valid block", "block", "block", workerapi.AgentRunResult{BaseCommit: commit(1), Result: blockAPI}},
		{"an accept", "accept", "accept", workerapi.AgentRunResult{BaseCommit: commit(1), Result: acceptCandidate}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			harness := newGraphHarness(t)
			harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
				unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
				unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
			harness.handOff(harness.claimUnit("api"), commit(1), "api")
			row.result.Output = "Reviewed."
			harness.report(harness.claimUnit("review-api"), row.result)
			_, body := harness.deliveryReport(harness.graph().ID)
			report := decodeClassed(t, []byte(body))
			index := slices.IndexFunc(report.Units, func(unit struct {
				Key        string `json:"key"`
				Executions []struct {
					ReviewVerdict string `json:"review_verdict"`
					ReviewOutcome string `json:"review_outcome"`
				} `json:"executions"`
			}) bool {
				return unit.Key == "review-api"
			})
			if execution := report.Units[index].Executions[0]; execution.ReviewOutcome != row.outcome || execution.ReviewVerdict != row.verdict {
				t.Fatalf("review execution = %#v, want outcome %q and verdict %q", execution, row.outcome, row.verdict)
			}
			if strings.Contains(body, classNoCounterexample) {
				t.Fatalf("the report finds no counterexample after %s: %s", row.name, body)
			}
			if row.outcome == "block" {
				return
			}
			if len(report.FindingEvidence) != 0 {
				t.Fatalf("%s produced finding evidence %#v", row.name, report.FindingEvidence)
			}
			for _, criterion := range report.Criteria {
				for _, item := range criterion.Evidence {
					if item.Kind == evidenceIndependentReview && row.outcome != "accept" {
						t.Fatalf("%s counted as review evidence for %s: %#v", row.name, criterion.Unit, item)
					}
				}
			}
		})
	}
}

// #1022: a criterion's evidence is classed by what was executed against it. The repository's generic verification did
// not test the criterion and a reviewer's or provider's word is unverified; only a recorded check of the criterion
// confirms it or finds no counterexample.
func TestCriterionEvidenceClassesClaimOnlyWhatWasExecuted(t *testing.T) {
	harness, run, _ := publishedCandidate(t, true)
	classes := func(unit string) []string {
		var found []string
		for _, criterion := range harness.classedReport().Criteria {
			if criterion.Unit != unit {
				continue
			}
			for _, item := range criterion.Evidence {
				found = append(found, item.Kind+"="+item.EvidenceClass)
			}
		}
		return found
	}
	want := map[string][]string{
		"api":   {"provider_reported=UNVERIFIED", "zenchron_verified=NOT_TESTED"},
		"check": {"independent_review=UNVERIFIED"},
	}
	for unit, classes := range map[string][]string{"api": classes("api"), "check": classes("check")} {
		if !slices.Equal(classes, want[unit]) {
			t.Errorf("%s evidence classes = %v, want %v", unit, classes, want[unit])
		}
	}
	for _, result := range []string{"failed", "passed"} {
		if response := harness.call(http.MethodPost, "/api/v1/agent-runs/"+run.ID+"/evidence", `{"kind":"browser","commit_sha":"`+
			commit(4)+`","result":"`+result+`","summary":"Opened / at 390 wide.","as_delegate":"`+delegate+`"}`); response.Code != http.StatusCreated {
			t.Fatalf("record %s browser evidence = %d %s", result, response.Code, response.Body.String())
		}
	}
	if browser := classes("integrate"); !slices.Equal(browser, []string{"browser=CONFIRMED", "browser=NO_COUNTEREXAMPLE_FOUND"}) {
		t.Fatalf("browser evidence classes = %v", browser)
	}
}

// #1022, #907: a review by the producer's own agent profile is not independent evidence for the producer's criteria,
// judged by the profile of the run that produced the reviewed commit, and its BLOCK still fails the criterion.
func TestReviewByTheProducersProfileIsNotIndependentEvidence(t *testing.T) {
	for _, row := range []struct {
		name, verdict, kind, status string
		rerun                       bool
	}{
		{"accept", acceptCandidate, evidenceSameProfileReview, "", false},
		{"block", blockAPI, evidenceSameProfileReview, criterionFailed, false},
		{"block after a rerun under another profile", blockAPI, evidenceSameProfileReview, criterionFailed, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			harness := newGraphHarness(t)
			harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
				unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
				unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
			api := harness.claimUnit("api")
			harness.handOff(api, commit(1), "api")
			harness.verdict(harness.claimUnit("review-api"), commit(1), row.verdict)
			graph := harness.graph()
			runs := harness.store.unitRuns(graph.ID)
			review := runs[graph.unit("review-api").RunIDs[0]]
			review.Profile = runs[api.ID].Profile
			runs[review.ID] = review
			if row.rerun {
				// A later run of the producer, under the reviewer's own profile, produced nothing; the reviewed commit is
				// still the first run's.
				rerun := agentRun{ID: "rerun", Profile: &harness.reviewer}
				runs[rerun.ID] = rerun
				producer := graph.unit("api")
				producer.RunIDs = append(producer.RunIDs, rerun.ID)
			}
			for _, criterion := range criteriaEvidence(graph, runs) {
				if criterion.Unit != "api" {
					continue
				}
				index := slices.IndexFunc(criterion.Evidence, func(item reportEvidence) bool { return strings.HasPrefix(item.Source, "review ") })
				if index < 0 {
					t.Fatalf("%s: no review evidence in %#v", criterion.Criterion, criterion.Evidence)
				}
				item := criterion.Evidence[index]
				wantResult := strings.Fields(row.name)[0]
				if item.Kind != row.kind || item.Result != wantResult || item.EvidenceClass != classUnverified {
					t.Errorf("%s: review evidence = %#v, want kind %s with result %s", criterion.Criterion, item, row.kind, wantResult)
				}
				if row.status != "" && criterion.Status != row.status {
					t.Errorf("%s: status = %s, want %s: a same-profile BLOCK must still fail the criterion", criterion.Criterion,
						criterion.Status, row.status)
				}
			}
		})
	}
}

// #1022, #907: a reviewer whose profile matches only a later producer run, not the one that produced the reviewed
// commit, is independent.
func TestReviewIndependenceFollowsTheRunThatProducedTheCommit(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("review-api", unitReview, harness.reviewer.ID, "api"), unitJSON("integrate", unitIntegrate, "", "review-api"),
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	harness.verdict(harness.claimUnit("review-api"), commit(1), blockAPI)
	graph := harness.graph()
	runs := harness.store.unitRuns(graph.ID)
	rerun := agentRun{ID: "rerun", Profile: runs[graph.unit("review-api").RunIDs[0]].Profile}
	runs[rerun.ID] = rerun
	graph.unit("api").RunIDs = append(graph.unit("api").RunIDs, rerun.ID)
	for _, criterion := range criteriaEvidence(graph, runs) {
		if criterion.Unit != "api" {
			continue
		}
		if !slices.ContainsFunc(criterion.Evidence, func(item reportEvidence) bool {
			return item.Kind == evidenceIndependentReview && item.Result == "block"
		}) || criterion.Status != criterionFailed {
			t.Errorf("%s = %#v, want an independent block that fails it", criterion.Criterion, criterion)
		}
	}
}

// #1022: a reviewer cannot label its own finding with an evidence class; the class is only ever derived.
func TestReviewerCannotSupplyAnEvidenceClass(t *testing.T) {
	if _, err := parseUnitResult(`{"review":{"verdict":"block","findings":[{"title":"Header row is missing","severity":"high",` +
		`"evidence_class":"CONFIRMED"}]}}`); err == nil {
		t.Fatal("a finding carrying evidence_class was admitted")
	}
}

// #1022: passed finding evidence never outweighs failed evidence on the same commit, in either order.
func TestPassedFindingEvidenceNeverOutweighsFailedOnTheSameCommit(t *testing.T) {
	failed := runEvidence{Kind: evidenceFinding, CommitSHA: commit(5), Result: "failed", By: "first", Findings: []string{"f-1"}}
	passed := runEvidence{Kind: evidenceFinding, CommitSHA: commit(5), Result: "passed", By: "second", Findings: []string{"f-1"}}
	for _, records := range [][]runEvidence{{failed, passed}, {passed, failed}} {
		for _, named := range []string{commit(4), commit(5)} {
			subjects := subjectClasses(records, "f-1", named)
			if len(subjects) != 1 || subjects[0].EvidenceClass != classConfirmed || subjects[0].By != "first" {
				t.Errorf("records %s then %s naming %.6s = %#v, want confirmed by the failed record", records[0].Result,
					records[1].Result, named, subjects)
			}
		}
	}
}
