package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// guardEvidence is a worker's risk verification of commitSHA with the given outcome.
func guardEvidence(commitSHA, outcome string) *workerapi.RiskVerification {
	risk := &workerapi.RiskVerification{Commit: commitSHA, Guard: outcome, Reason: "test evidence",
		Domains: []workerapi.RiskDomain{{Name: workerapi.RiskSecurity, Path: "auth/limit.go"}}}
	if outcome == workerapi.GuardKilled {
		risk.Mutants = []workerapi.GuardMutant{{File: "auth/limit.go", Line: 4, Killed: true}}
	}
	return risk
}

// setRunRisk replaces a run's stored risk verification, as a later attempt's report would.
func setRunRisk(harness *graphHarness, runID string, risk *workerapi.RiskVerification) {
	harness.store.mu.Lock()
	defer harness.store.mu.Unlock()
	item := harness.store.items[runID]
	item.RiskVerification = risk
	harness.store.items[runID] = item
}

// #1024: the mutation guard mode is part of the audited verification policy, frozen on an approved plan, and sent
// only to the integrate unit, whose candidate is the one published and merged.
func TestVerificationPolicyFreezesTheMutationGuardMode(t *testing.T) {
	harness := newGraphHarness(t)
	put := func(body string) int { return harness.call(http.MethodPut, "/api/v1/verification-settings", body).Code }
	if code := put(`{"expected_revision":0,"vm_enabled":true,"default_preference":"auto","mutation_guard":"strict"}`); code != http.StatusBadRequest {
		t.Fatalf("unknown mode = %d, want 400", code)
	}
	if code := harness.callFrom("203.0.113.7:41000", http.MethodPut, "/api/v1/verification-settings",
		`{"expected_revision":0,"vm_enabled":true,"default_preference":"auto","mutation_guard":"off"}`).Code; code != http.StatusForbidden {
		t.Fatalf("remote mode change = %d, want 403", code)
	}
	if code := put(`{"expected_revision":0,"vm_enabled":true,"default_preference":"auto","mutation_guard":"required"}`); code != http.StatusOK {
		t.Fatalf("save required = %d", code)
	}
	var read struct {
		Settings verificationSettings `json:"settings"`
	}
	if err := json.NewDecoder(harness.call(http.MethodGet, "/api/v1/verification-settings", "").Body).Decode(&read); err != nil ||
		read.Settings.MutationGuard != workerapi.MutationGuardRequired ||
		!strings.Contains(read.Settings.History[0].Summary, "mutation guard required") {
		t.Fatalf("policy = %#v, %v", read.Settings, err)
	}
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	if graph.VerificationMutationGuard != workerapi.MutationGuardRequired {
		t.Fatalf("approved graph mode = %q", graph.VerificationMutationGuard)
	}
	if code := put(`{"expected_revision":1,"vm_enabled":true,"default_preference":"auto","mutation_guard":"off"}`); code != http.StatusOK {
		t.Fatalf("save off = %d", code)
	}
	produce := harness.claimUnit("api")
	if produce.MutationGuard != workerapi.MutationGuardOff {
		t.Fatalf("produce unit mode = %q, want off", produce.MutationGuard)
	}
	harness.handOff(produce, commit(1), "api")
	if integrate := harness.claimUnit("integrate"); integrate.MutationGuard != workerapi.MutationGuardRequired {
		t.Fatalf("integrate unit mode = %q, want the approved required", integrate.MutationGuard)
	}
}

// #1024: under the required mode, a passed verification without guard evidence for the exact head, as an older worker
// reports it, never publishes, merges or evidences a criterion.
func TestRequiredMutationGuardWithoutEvidenceIsNotVerified(t *testing.T) {
	harness := newGraphHarness(t)
	if code := harness.call(http.MethodPut, "/api/v1/verification-settings",
		`{"expected_revision":0,"vm_enabled":true,"default_preference":"auto","mutation_guard":"required"}`).Code; code != http.StatusOK {
		t.Fatalf("save policy = %d", code)
	}
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	integration := harness.claimUnit("integrate")
	harness.report(integration, workerapi.AgentRunResult{CommitSHA: commit(4), BaseCommit: commit(9),
		Verification: workerapi.VerificationPassed, Result: `{"integration":{}}`})
	harness.verdict(harness.claimUnit("check"), commit(4), `{"review":{"verdict":"accept"}}`)
	publish := func() *http.Response {
		return harness.call(http.MethodPost, "/api/v1/agent-runs/"+integration.ID+"/publish",
			`{"candidate_sha":"`+commit(4)+`"}`).Result()
	}
	zenchronVerified := func() string {
		graph := harness.graph()
		harness.store.mu.Lock()
		defer harness.store.mu.Unlock()
		for _, criterion := range criteriaEvidence(graph, harness.store.items) {
			if criterion.Unit != "integrate" {
				continue
			}
			for _, evidence := range criterion.Evidence {
				if evidence.Kind == evidenceZenchronVerified {
					return evidence.Result
				}
			}
		}
		return ""
	}
	for name, risk := range map[string]*workerapi.RiskVerification{
		"no evidence":                 nil,
		"evidence of a commit before": guardEvidence(commit(3), workerapi.GuardKilled),
		"a surviving mutant":          guardEvidence(commit(4), workerapi.GuardUnsupported),
	} {
		setRunRisk(harness, integration.ID, risk)
		if response := publish(); response.StatusCode != http.StatusConflict {
			t.Fatalf("%s: publish = %d, want 409", name, response.StatusCode)
		}
		if result := zenchronVerified(); result == workerapi.VerificationPassed {
			t.Fatalf("%s: the criteria report counts verification as passed", name)
		}
	}
	setRunRisk(harness, integration.ID, guardEvidence(commit(4), workerapi.GuardKilled))
	if result := zenchronVerified(); result != workerapi.VerificationPassed {
		t.Fatalf("with killed evidence the criteria report says %q", result)
	}
	harness.authorizePublication(integration.ID, commit(4))
}

func TestDelegatedMergeRequiresTheRequiredMutationGuard(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	check := func() string {
		_, _, problem := harness.store.delegatedMergeCheck(requestAccess{}, delegate, run.Repository, run.PullRequestNumber,
			commit(4))
		return problem
	}
	harness.store.mu.Lock()
	item := harness.store.items[run.ID]
	item.VerificationMutationGuard = workerapi.MutationGuardRequired
	harness.store.items[run.ID] = item
	harness.store.mu.Unlock()
	if problem := check(); !strings.Contains(problem, "mutation guard") {
		t.Fatalf("a merge without guard evidence = %q, want refused", problem)
	}
	setRunRisk(harness, run.ID, guardEvidence(commit(4), workerapi.GuardNotSelected))
	if problem := check(); problem != "" {
		t.Fatalf("a merge with guard evidence was refused: %s", problem)
	}
}

func TestFinishRecordsRiskVerificationForItsCommit(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	command := harness.claimUnit("api")
	result := workerapi.AgentRunResult{Status: "succeeded", TerminationReason: workerapi.TerminationCompleted,
		Attempts: command.Attempts, CommitSHA: commit(1), Verification: workerapi.VerificationPassed,
		RiskVerification: guardEvidence(commit(2), workerapi.GuardKilled), Result: `{"handoff":{"summary":"api"}}`}
	body, _ := json.Marshal(result)
	if _, status := harness.finish(command.ID, string(body)); status != http.StatusBadRequest {
		t.Fatalf("evidence of another commit = %d, want 400", status)
	}
	result.RiskVerification = guardEvidence(commit(1), workerapi.GuardKilled)
	harness.report(command, result)
	if run, _ := harness.store.get(command.ID); run.RiskVerification == nil || run.RiskVerification.Commit != commit(1) {
		t.Fatalf("stored risk verification = %+v", run.RiskVerification)
	}
}

// #1024: a policy PUT from a client that predates mutation_guard keeps the saved mode instead of relaxing it to off.
func TestVerificationPolicyPutWithoutMutationGuardKeepsIt(t *testing.T) {
	harness := newGraphHarness(t)
	put := func(body string) int { return harness.call(http.MethodPut, "/api/v1/verification-settings", body).Code }
	if code := put(`{"expected_revision":0,"vm_enabled":true,"default_preference":"auto","mutation_guard":"required"}`); code != http.StatusOK {
		t.Fatalf("save required = %d", code)
	}
	if code := put(`{"expected_revision":1,"vm_enabled":false,"default_preference":"auto"}`); code != http.StatusOK {
		t.Fatalf("save without the mode = %d", code)
	}
	settings := harness.store.verificationPolicy().current()
	if settings.MutationGuard != workerapi.MutationGuardRequired || settings.VMEnabled ||
		!strings.Contains(settings.History[len(settings.History)-1].Summary, "mutation guard required") {
		t.Fatalf("policy = %#v, want required kept", settings)
	}
}

// #1024: under the required mode a single run (no WorkGraph) publishes only with guard evidence for its exact head,
// so a worker older than the policy cannot publish around it.
func TestRequiredMutationGuardGatesSingleRunPublication(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	unpublished := strings.Replace(pushedResult, `"branch_pushed":true`, `"branch_pushed":false`, 1)
	if _, status := harness.finish(run.ID, unpublished); status != http.StatusOK {
		t.Fatalf("finish = %d", status)
	}
	harness.store.mu.Lock()
	item := harness.store.items[run.ID]
	item.VerificationMutationGuard = workerapi.MutationGuardRequired
	harness.store.items[run.ID] = item
	harness.store.mu.Unlock()
	if response := harness.authorizePublication(run.ID, testCommit); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "mutation guard") {
		t.Fatalf("publish without guard evidence = %d %s, want 409", response.Code, response.Body.String())
	}
	harness.store.mu.Lock()
	item = harness.store.items[run.ID]
	item.RiskVerification = guardEvidence(testCommit, workerapi.GuardKilled)
	harness.store.items[run.ID] = item
	harness.store.mu.Unlock()
	if response := harness.authorizePublication(run.ID, testCommit); response.Code != http.StatusAccepted {
		t.Fatalf("publish with guard evidence = %d %s, want 202", response.Code, response.Body.String())
	}
}
