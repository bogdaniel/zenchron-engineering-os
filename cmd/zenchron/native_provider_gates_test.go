package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func heartbeatWith(providers string) string {
	return `{"name":"worker","providers":[` + providers + `],"projects":[{"id":"` + testProjectID +
		`","name":"platform","branch":"main","git_remote":"github.com/acme/platform","head":"` + commit(9) + `"}]}`
}

// #256 K6: the heartbeat is a trust boundary. A worker may report a coding CLI or a declared local:<name> endpoint,
// never an arbitrary provider name.
func TestWorkerHeartbeatAcceptsOnlyExecutableProviderIDs(t *testing.T) {
	harness := newGraphHarness(t)
	for provider, accepted := range map[string]bool{
		`{"id":"local:coder","version":"openai-chat qwen","ready":true}`: true,
		`{"id":"local:Coder","ready":true}`:                              false,
		`{"id":"local:","ready":true}`:                                   false,
		`{"id":"gpt-6","ready":true}`:                                    false,
		`{"id":"codex-cli","ready":true,"sandboxed_commands":true}`:      true,
	} {
		code := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", heartbeatWith(provider)).Code
		if (code == http.StatusOK) != accepted {
			t.Errorf("heartbeat with %s = %d, accepted %v", provider, code, accepted)
		}
	}
}

// A model being available is not the capability to implement: a producer whose worker reports it cannot change files
// is refused at approval, and the same plan is approved once the worker reports that it can.
func TestPlanApprovalRefusesProducersThatCannotChangeFiles(t *testing.T) {
	for _, capable := range []bool{false, true} {
		harness := newGraphHarness(t)
		harness.store.agents.mu.Lock()
		producer := harness.store.agents.items[harness.profile.ID]
		producer.Provider = "local:coder"
		harness.store.agents.items[harness.profile.ID] = producer
		harness.store.agents.mu.Unlock()
		native := `{"id":"local:coder","version":"openai-chat qwen","ready":true,"no_file_edits":true}`
		if capable {
			native = `{"id":"local:coder","version":"openai-chat qwen","ready":true}`
		}
		reviewer := `{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true}`
		if code := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat",
			heartbeatWith(native+","+reviewer)).Code; code != http.StatusOK {
			t.Fatalf("heartbeat = %d", code)
		}
		plan, _ := harness.propose(harness.reviewedPlan())
		response := harness.call(http.MethodPost, harness.approvePath(plan.Revision), "")
		refused := strings.Contains(response.Body.String(), "cannot change files")
		if refused == capable {
			t.Fatalf("capable %v: approval = %d %s", capable, response.Code, response.Body.String())
		}
	}
}

// Routing applies the same capabilities: a native endpoint that cannot edit is no producer, and one without sandboxed
// commands is no reviewer.
func TestRoutingExcludesNativeProvidersFromRolesTheyCannotPerform(t *testing.T) {
	writer := routingProfile("n1", "Local engineer", "local:coder", "code.write", "tests.run")
	reviewer := routingProfile("n2", "Local reviewer", "local:coder", "git.diff")
	profiles := map[string]agentProfile{writer.ID: writer, reviewer.ID: reviewer}
	worker := workerRecord{Name: "mac", Providers: []workerapi.ProviderStatus{
		{ID: "local:coder", Version: "openai-chat qwen", Ready: true, NoFileEdits: true}}}
	producers := routeAgents(profiles, worker, "github.com/acme/api", roleProducer, nil, "", agentEvaluation{})
	reviewers := routeAgents(profiles, worker, "github.com/acme/api", roleReviewer, nil, "", agentEvaluation{})
	for _, candidate := range append(producers, reviewers...) {
		if candidate.Eligible {
			t.Fatalf("an incapable native provider was eligible: %+v", candidate)
		}
	}
	if !strings.Contains(producers[0].Reason, "cannot change files") ||
		!strings.Contains(reviewers[0].Reason+reviewers[len(reviewers)-1].Reason, "sandbox") {
		t.Fatalf("exclusion reasons = %q / %q", producers[0].Reason, reviewers[0].Reason)
	}
}

// A native producer is approved only when the graph's worker reports it: absent is not capable.
func TestPlanApprovalRefusesANativeProducerItsWorkerDoesNotReport(t *testing.T) {
	harness := newGraphHarness(t)
	harness.store.agents.mu.Lock()
	producer := harness.store.agents.items[harness.profile.ID]
	producer.Provider = "local:coder"
	harness.store.agents.items[harness.profile.ID] = producer
	harness.store.agents.mu.Unlock()
	reviewer := `{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true}`
	if code := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat",
		heartbeatWith(reviewer)).Code; code != http.StatusOK {
		t.Fatalf("heartbeat = %d", code)
	}
	plan, _ := harness.propose(harness.reviewedPlan())
	if response := harness.call(http.MethodPost, harness.approvePath(plan.Revision), ""); !strings.Contains(
		response.Body.String(), "cannot change files") {
		t.Fatalf("an unreported native producer was approved: %d %s", response.Code, response.Body.String())
	}
}
