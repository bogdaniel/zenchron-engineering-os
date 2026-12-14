package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #276: a worker's measured phases are kept on the attempt they belong to; an unknown phase is refused.
func TestAttemptPhasesArePersistedOnTheirAttempt(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	unknown := strings.Replace(pushedResult, `"attempts":1`, `"attempts":1,"phases":[{"name":"thinking","seconds":1}]`, 1)
	if _, status := harness.finish(run.ID, unknown); status != http.StatusBadRequest {
		t.Fatalf("unknown phase = HTTP %d, want 400", status)
	}
	measured := strings.Replace(strings.Replace(pushedResult, `"branch_pushed":true`, `"branch_pushed":false`, 1),
		`"attempts":1`, `"attempts":1,"phases":[{"name":"provider_execution","seconds":41.5},`+
			`{"name":"verification","seconds":6.4}]`, 1)
	if _, status := harness.finish(run.ID, measured); status != http.StatusOK {
		t.Fatalf("finish = HTTP %d", status)
	}
	stored, _ := harness.store.get(run.ID)
	phases := stored.AttemptLog[0].Phases
	if len(phases) != 2 || phases[0].Name != workerapi.PhaseProviderExecution || phases[0].Seconds != 41.5 ||
		phases[1].Seconds != 6.4 {
		t.Fatalf("attempt phases = %#v", phases)
	}
}

// The delivery report sums phases per stage, adds each run's first-claim queue wait, and names partial coverage.
func TestDeliveryReportSumsAttemptStages(t *testing.T) {
	created := time.Unix(1_800_000_000, 0)
	finished := created.Add(time.Minute)
	runs := map[string]agentRun{
		"a": {CreatedAt: created, AttemptLog: []agentRunAttempt{
			{StartedAt: created.Add(4 * time.Second), FinishedAt: &finished, Phases: []workerapi.AttemptPhase{
				{Name: workerapi.PhaseProviderExecution, Seconds: 30}, {Name: workerapi.PhaseVerification, Seconds: 5}}},
			{StartedAt: created.Add(time.Minute), FinishedAt: &finished}, // an older worker: no phases
		}},
		"b": {CreatedAt: created, AttemptLog: []agentRunAttempt{{StartedAt: created.Add(6 * time.Second),
			Phases: []workerapi.AttemptPhase{{Name: workerapi.PhaseProviderExecution, Seconds: 12}}}}},
	}
	graph := workGraph{Units: []workUnit{{RunIDs: []string{"a"}}, {RunIDs: []string{"b", "missing"}}}}
	var measured deliveryMeasurements
	measured.sumStages(graph, runs)
	want := map[string]float64{queueWaitStage: 10, workerapi.PhaseProviderExecution: 42, workerapi.PhaseVerification: 5}
	if measured.AttemptsWithPhases != 2 || len(measured.StageSeconds) != len(want) ||
		!strings.Contains(strings.Join(measured.Unknown, ","), "attempt_phase_seconds_for_some_attempts") {
		t.Fatalf("measured = %#v", measured)
	}
	for stage, seconds := range want {
		if measured.StageSeconds[stage] != seconds {
			t.Errorf("%s = %v, want %v", stage, measured.StageSeconds[stage], seconds)
		}
	}
	// Queue wait alone, from runs whose workers reported no phases, is not a stage breakdown.
	unmeasured := map[string]agentRun{"a": {CreatedAt: created, AttemptLog: []agentRunAttempt{
		{StartedAt: created.Add(time.Second), FinishedAt: &finished}}}}
	var older deliveryMeasurements
	if older.sumStages(workGraph{Units: []workUnit{{RunIDs: []string{"a"}}}}, unmeasured); older.StageSeconds != nil ||
		len(older.Unknown) != 1 || older.Unknown[0] != "attempt_phase_seconds" {
		t.Fatalf("older workers = %#v, want stage seconds unknown", older)
	}
	var empty deliveryMeasurements
	if empty.sumStages(workGraph{}, nil); empty.StageSeconds != nil || len(empty.Unknown) != 1 {
		t.Fatalf("no attempts = %#v, want stage seconds unknown", empty)
	}
}

// #873: the reported verification environment is kept on its attempt; one naming a host path is refused.
func TestVerificationEnvironmentIsPersistedOnItsAttempt(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	unpublished := strings.Replace(pushedResult, `"branch_pushed":true`, `"branch_pushed":false`, 1)
	leaky := strings.Replace(unpublished, `"attempts":1`, `"attempts":1,"verification_environment":{"kind":"isolated_vm",`+
		`"platform":"darwin/arm64","image":"/Users/me/img","cpus":2,"memory_mib":2048}`, 1)
	if _, status := harness.finish(run.ID, leaky); status != http.StatusBadRequest {
		t.Fatalf("an environment naming a host path = HTTP %d, want 400", status)
	}
	reported := strings.Replace(unpublished, `"attempts":1`, `"attempts":1,"verification_environment":{"kind":"isolated_vm",`+
		`"platform":"darwin/arm64","image":"zenchron-verify-3","cpus":2,"memory_mib":2048}`, 1)
	if _, status := harness.finish(run.ID, reported); status != http.StatusOK {
		t.Fatalf("finish = HTTP %d", status)
	}
	stored, _ := harness.store.get(run.ID)
	if environment := stored.AttemptLog[0].VerificationEnvironment; environment == nil ||
		environment.Kind != workerapi.VerificationEnvironmentVM || environment.Image != "zenchron-verify-3" {
		t.Fatalf("attempt environment = %#v", environment)
	}
}

// #873: a delivery report row shows the environment of the attempt behind its verification status, never an earlier
// attempt's.
func TestLastVerificationEnvironmentBelongsToTheLastAttempt(t *testing.T) {
	vm := &workerapi.VerificationEnvironment{Kind: workerapi.VerificationEnvironmentVM, Platform: "darwin/arm64",
		Image: "zenchron-verify-3", CPUs: 2, MemoryMiB: 2048}
	if got := lastVerificationEnvironment(agentRun{AttemptLog: []agentRunAttempt{{VerificationEnvironment: vm}, {}}}); got != nil {
		t.Fatalf("a last attempt that did not verify = %#v, want none", got)
	}
	if got := lastVerificationEnvironment(agentRun{AttemptLog: []agentRunAttempt{{}, {VerificationEnvironment: vm}}}); got != vm {
		t.Fatalf("last attempt's environment = %#v", got)
	}
	if got := lastVerificationEnvironment(agentRun{}); got != nil {
		t.Fatalf("no attempts = %#v", got)
	}
}

// #873: a mixed attempt names which verify groups ran on the host and which in the VM; names outside worker.json's
// group syntax, too many names, or placement on a non-mixed attempt are refused.
func TestMixedVerificationPlacementIsPersistedAndValidated(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	run := harness.createIssueRun()
	harness.claim()
	unpublished := strings.Replace(pushedResult, `"branch_pushed":true`, `"branch_pushed":false`, 1)
	with := func(environment string) string {
		return strings.Replace(unpublished, `"attempts":1`, `"attempts":1,"verification_environment":`+environment, 1)
	}
	mixed := func(host, vm string) string {
		return `{"kind":"mixed","platform":"darwin/arm64","image":"zenchron-verify-3","cpus":2,"memory_mib":2048,` +
			`"host_groups":` + host + `,"vm_groups":` + vm + `}`
	}
	for name, environment := range map[string]string{
		"command text": mixed(`["go test ./..."]`, `["journey"]`),
		"path":         mixed(`["lint"]`, `["../etc"]`),
		"too many":     mixed(`[`+strings.Repeat(`"g",`, 32)+`"g"]`, `["journey"]`),
		"not mixed":    `{"kind":"isolated_vm","platform":"darwin/arm64","image":"zenchron-verify-3","cpus":2,"memory_mib":2048,"vm_groups":["journey"]}`,
	} {
		if _, status := harness.finish(run.ID, with(environment)); status != http.StatusBadRequest {
			t.Errorf("%s: HTTP %d, want 400", name, status)
		}
	}
	if _, status := harness.finish(run.ID, with(mixed(`["lint","unit"]`, `["journey"]`))); status != http.StatusOK {
		t.Fatalf("finish = HTTP %d", status)
	}
	stored, _ := harness.store.get(run.ID)
	if environment := stored.AttemptLog[0].VerificationEnvironment; environment == nil ||
		!slices.Equal(environment.HostGroups, []string{"lint", "unit"}) || !slices.Equal(environment.VMGroups, []string{"journey"}) {
		t.Fatalf("attempt environment = %#v", environment)
	}
}
