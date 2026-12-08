package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func evaluationRun(repository, version, model string, tools []string, status string, attempts int) agentRun {
	started := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	finished := started.Add(time.Duration(attempts) * time.Minute)
	return agentRun{Repository: repository, Provider: workerapi.ProviderCodex, ProviderVersion: version, Status: status,
		Attempts: attempts, Profile: &agentProfile{Provider: workerapi.ProviderCodex, Model: model, Tools: tools},
		AttemptLog: []agentRunAttempt{{Attempt: 1, StartedAt: started, FinishedAt: &finished}}}
}

func cohortOf(t *testing.T, evaluation agentEvaluation, version, role, repository string) agentCohort {
	t.Helper()
	for _, cohort := range evaluation.Cohorts {
		if cohort.ProviderVersion == version && cohort.Role == role && cohort.Repository == repository {
			return cohort
		}
	}
	t.Fatalf("no cohort for %s %s %s in %+v", version, role, repository, evaluation.Cohorts)
	return agentCohort{}
}

// #815 capability 7: producers and reviewers of different repositories form separate profiles, a new provider version
// starts with insufficient evidence instead of inheriting the old one, and sample size is always stated.
func TestAgentEvaluationKeepsTaskClassesAndVersionsApart(t *testing.T) {
	write, read := []string{"code.write"}, []string{"git.diff"}
	var outcomes []runOutcome
	add := func(run agentRun, count int) {
		for range count {
			outcome, settled := outcomeOf(run)
			if !settled {
				t.Fatalf("settled run %+v was not evaluated", run)
			}
			outcomes = append(outcomes, outcome)
		}
	}
	add(evaluationRun("acme/api", "0.172.0", "gpt-5", write, "succeeded", 1), 18)
	add(evaluationRun("acme/api", "0.172.0", "gpt-5", write, "failed", 3), 2)
	add(evaluationRun("acme/web", "0.172.0", "gpt-5", read, "succeeded", 1), 6)
	add(evaluationRun("acme/api", "0.173.0", "gpt-5", write, "succeeded", 1), 1)
	// A run whose only attempt lost its lease has no measured time and stays out of the median.
	lost := evaluationRun("acme/api", "0.172.0", "gpt-5", write, "failed", 1)
	lost.AttemptLog[0].FinishedAt = nil
	add(lost, 1)
	queued := evaluationRun("acme/api", "0.172.0", "gpt-5", write, "queued", 0)
	if _, settled := outcomeOf(queued); settled {
		t.Fatal("a queued run was evaluated")
	}
	evaluation := evaluateAgents(outcomes)
	producer := cohortOf(t, evaluation, "0.172.0", roleProducer, "acme/api")
	if producer.Runs != 21 || producer.Evidence != evidenceModerate || producer.FirstAttemptSucceeded != 18 ||
		producer.Failed != 3 || producer.MedianActiveSeconds != 60 {
		t.Fatalf("producer cohort = %+v", producer)
	}
	if reviewer := cohortOf(t, evaluation, "0.172.0", roleReviewer, "acme/web"); reviewer.Runs != 6 || reviewer.Evidence != evidenceLimited {
		t.Fatalf("reviewer cohort = %+v", reviewer)
	}
	if drifted := cohortOf(t, evaluation, "0.173.0", roleProducer, "acme/api"); drifted.Runs != 1 || drifted.Evidence != evidenceInsufficient {
		t.Fatalf("new provider version cohort = %+v", drifted)
	}
	if len(evaluation.Unknown) == 0 {
		t.Fatal("evaluation names nothing it does not measure")
	}
}

// Runs of repositories the caller may not read influence no cohort; archived outcomes count like live ones.
func TestAgentEvaluationsShowOnlyReadableRepositories(t *testing.T) {
	write := []string{"code.write"}
	visible := evaluationRun("github.com/acme/api", "0.173.0", "", write, "succeeded", 1)
	hidden := evaluationRun("github.com/acme/secret", "0.173.0", "", write, "failed", 1)
	archived, _ := outcomeOf(evaluationRun("github.com/acme/api", "0.173.0", "", write, "failed", 2))
	store := &agentRunStore{items: map[string]agentRun{"a": visible, "b": hidden},
		archived: map[string]archivedRun{"c": {Outcome: &archived}, "d": {}}}
	access := requestAccess{enforced: true, user: "dev", repositories: []string{"github.com/acme/api"}}
	request := withRequestAccess(httptest.NewRequest(http.MethodGet, "/api/v1/agent-evaluations", nil), access)
	response := httptest.NewRecorder()
	store.agentEvaluations(response, request)
	var evaluation agentEvaluation
	if err := json.NewDecoder(response.Body).Decode(&evaluation); err != nil || response.Code != http.StatusOK {
		t.Fatalf("HTTP %d, decode %v", response.Code, err)
	}
	if len(evaluation.Cohorts) != 1 || evaluation.Cohorts[0].Repository != "github.com/acme/api" ||
		evaluation.Cohorts[0].Runs != 2 || evaluation.Cohorts[0].Failed != 1 || evaluation.Cohorts[0].Model != "provider default" {
		t.Fatalf("cohorts = %+v", evaluation.Cohorts)
	}
}
