package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// finishedBatch queues a batch for issues 7 and 9 and finishes both runs; their candidates both change shop.go.
func finishedBatch(t *testing.T, harness *graphHarness) (string, []agentRun) {
	t.Helper()
	response := harness.call(http.MethodPost, "/api/v1/issue-batches",
		`{"agent_id":"`+harness.profile.ID+`","project_id":"`+testProjectID+`","issue_numbers":[7,9]}`)
	var batch issueBatchStatus
	if err := json.NewDecoder(response.Body).Decode(&batch); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("batch = %d %v", response.Code, err)
	}
	if code := harness.call(http.MethodPost, "/api/v1/issue-batches/"+batch.ID+"/admit", `{}`).Code; code != http.StatusConflict {
		t.Fatalf("admitting an unfinished batch = %d, want 409", code)
	}
	var runs []agentRun
	for index, file := range []string{"shop.go", "shop.go"} {
		command := harness.claim()
		result := strings.NewReplacer(testCommit, commit(5+index), "diff --git a/a b/a\\n+bound\\n",
			"diff --git a/"+file+" b/"+file+"\\n+++ b/"+file+"\\n+change\\n").Replace(pushedResult)
		run, code := harness.finish(command.ID, strings.Replace(result, `"branch_pushed":true`, `"branch_pushed":false`, 1))
		if code != http.StatusOK {
			t.Fatalf("finish = %d", code)
		}
		runs = append(runs, run)
	}
	return batch.ID, runs
}

// #723: a finished batch becomes governed Tasks linked to their issues, naming the candidate each admits, and an
// issue whose candidate changes a file an earlier one changed waits for that one.
func TestAdmittingABatchCreatesOrderedGovernedTasks(t *testing.T) {
	harness := newGraphHarness(t)
	batchID, _ := finishedBatch(t, harness)
	response := harness.call(http.MethodPost, "/api/v1/issue-batches/"+batchID+"/admit", `{}`)
	var admitted struct {
		ObjectiveID string         `json:"objective_id"`
		Tasks       []admittedTask `json:"tasks"`
	}
	if err := json.NewDecoder(response.Body).Decode(&admitted); err != nil || response.Code != http.StatusCreated || len(admitted.Tasks) != 2 {
		t.Fatalf("admit = %d %#v %v", response.Code, admitted, err)
	}
	first, second := admitted.Tasks[0], admitted.Tasks[1]
	if len(first.DependsOn) != 0 || len(second.DependsOn) != 1 || second.DependsOn[0] != first.TaskID ||
		strings.Join(second.Files, ",") != "shop.go" {
		t.Fatalf("tasks = %#v", admitted.Tasks)
	}
	objectives := harness.store.graphs.objectives
	for _, task := range admitted.Tasks {
		item, _ := objectives.get(task.TaskID)
		if item.Kind != kindTask || item.ParentID != admitted.ObjectiveID || item.AdmittedRun != task.RunID ||
			item.GitHubIssue == nil || item.GitHubIssue.Number != task.IssueNumber || item.GitHubIssue.CreatedByZenchron {
			t.Fatalf("task %#v", item)
		}
	}
	if code := harness.call(http.MethodPost, "/api/v1/issue-batches/"+batchID+"/admit", `{}`).Code; code != http.StatusConflict {
		t.Fatalf("admitting the batch twice = %d, want 409", code)
	}
	// A task created to admit one run may not admit another.
	harness.objectiveID = first.TaskID
	other := strings.Replace(unitJSON("api", unitProduce, harness.profile.ID), `"capabilities"`, `"from_run":"`+second.RunID+`","capabilities"`, 1)
	if _, response := harness.propose(harness.planBody(other)); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("a task admitting another task's run = %d, want 400", response.StatusCode)
	}
	// The dependent task cannot be planned until the first is delivered.
	harness.objectiveID = second.TaskID
	if _, planned := harness.propose(harness.reviewedPlan()); planned.StatusCode != http.StatusConflict {
		t.Fatalf("planning a task whose dependency is open = %d, want 409", planned.StatusCode)
	}
}

// #723: a produce unit admits a finished candidate: its first run continues that branch, and reviews judge it.
func TestProduceUnitAdmitsAFinishedCandidate(t *testing.T) {
	harness := newGraphHarness(t)
	_, runs := finishedBatch(t, harness)
	source := runs[0]
	review := unitJSON("api", unitProduce, harness.profile.ID)
	if _, response := harness.propose(harness.planBody(strings.Replace(unitJSON("check", unitReview, harness.reviewer.ID),
		`"capabilities"`, `"from_run":"`+source.ID+`","capabilities"`, 1))); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("from_run on a review unit = %d, want 400", response.StatusCode)
	}
	unknown := strings.Replace(review, `"capabilities"`, `"from_run":"`+strings.Repeat("e", 32)+`","capabilities"`, 1)
	if _, response := harness.propose(harness.planBody(unknown)); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("from_run of an unknown run = %d, want 400", response.StatusCode)
	}
	admitted := strings.Replace(review, `"capabilities"`, `"from_run":"`+source.ID+`","capabilities"`, 1)
	harness.start(harness.planBody(admitted, unitJSON("integrate", unitIntegrate, "", "api"),
		unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	// A worker that does not apply admit_commit would silently drop the candidate, so it is not handed the run.
	harness.nothingToClaim()
	body := `{"name":"worker","features":["admit_commit"],"providers":[{"id":"codex-cli","version":"1.2.3","ready":true}],` +
		`"projects":[{"id":"` + testProjectID + `","name":"platform","branch":"main","git_remote":"github.com/acme/platform",` +
		`"head":"` + commit(9) + `"}]}`
	if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
		t.Fatalf("heartbeat = %d", response.Code)
	}
	// The run starts on the graph's pinned base, like any root producer, and the worker applies the candidate.
	command := harness.claimUnit("api")
	if command.BaseBranch != "main" || command.AdmitCommit != source.CommitSHA || !strings.Contains(command.Prompt, source.CommitSHA) {
		t.Fatalf("admitted produce run = base %q admit %q, want main and %s", command.BaseBranch, command.AdmitCommit, source.CommitSHA)
	}
}
