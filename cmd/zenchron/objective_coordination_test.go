package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// coordination is a composite Objective (#629) with two independent child Tasks, Alpha and Beta, each running its own
// WorkGraph, and Gamma, which depends on Alpha and has no plan yet.
type coordination struct {
	*graphHarness
	epic, alpha, beta, gamma objective
	alphaGraph, betaGraph    workGraph
	// claimed holds runs claimed while looking for another one, by unit key.
	claimed map[string]workerapi.AgentRunCommand
}

func newCoordination(t *testing.T) *coordination {
	t.Helper()
	harness := newGraphHarness(t)
	// Persist objectives too, so a restart reopens every store from disk.
	harness.store.graphs.objectives.path = filepath.Join(filepath.Dir(harness.path), "objectives.json")
	create := func(body string) objective {
		t.Helper()
		var item objective
		response := harness.call(http.MethodPost, "/api/v1/objectives", body)
		if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create %s: HTTP %d %v", body, response.Code, err)
		}
		return item
	}
	c := &coordination{graphHarness: harness, claimed: map[string]workerapi.AgentRunCommand{}}
	c.epic = create(`{"title":"Checkout"}`)
	c.alpha = create(`{"title":"Alpha","kind":"task","parent_id":"` + c.epic.ID + `"}`)
	c.beta = create(`{"title":"Beta","kind":"task","parent_id":"` + c.epic.ID + `"}`)
	c.gamma = create(`{"title":"Gamma","kind":"task","parent_id":"` + c.epic.ID + `","depends_on":["` + c.alpha.ID + `"]}`)
	c.alphaGraph = c.startChild(c.alpha.ID, "alpha", harness.profile.ID)
	c.betaGraph = c.startChild(c.beta.ID, "beta", harness.second.ID)
	return c
}

// startChild proposes and approves a two-unit plan for a child. Alpha's work may already be queued when Beta's source
// check is, so claimed runs that are not the source check are kept for take.
func (c *coordination) startChild(childID, prefix, agentID string) workGraph {
	c.t.Helper()
	c.objectiveID = childID
	plan, response := c.propose(c.planBody(unitJSON(prefix+"-work", unitProduce, agentID),
		unitJSON(prefix+"-integrate", unitIntegrate, "", prefix+"-work"),
		unitJSON(prefix+"-review-integrated", unitReview, c.reviewer.ID, prefix+"-integrate")))
	if response.StatusCode != http.StatusCreated {
		c.t.Fatalf("propose %s plan = HTTP %d", prefix, response.StatusCode)
	}
	path := fmt.Sprintf("/api/v1/objectives/%s/plans/%d/approve", childID, plan.Revision)
	approval := c.call(http.MethodPost, path, "")
	if approval.Code == http.StatusAccepted {
		check := c.claimSkipping(func(command workerapi.AgentRunCommand) bool { return command.VerifySource })
		c.report(check, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Verified."})
		approval = c.call(http.MethodPost, path, "")
	}
	var graph workGraph
	if err := json.NewDecoder(approval.Body).Decode(&graph); err != nil || approval.Code != http.StatusCreated {
		c.t.Fatalf("approve %s plan = HTTP %d %v", prefix, approval.Code, err)
	}
	return graph
}

// claimSkipping claims runs until one matches, keeping the others in claimed by unit key.
func (c *coordination) claimSkipping(match func(workerapi.AgentRunCommand) bool) workerapi.AgentRunCommand {
	c.t.Helper()
	for range 4 {
		command := c.claim()
		if match(command) {
			return command
		}
		run, _ := c.store.get(command.ID)
		c.claimed[run.UnitKey] = command
	}
	c.t.Fatal("no matching run was claimable")
	return workerapi.AgentRunCommand{}
}

// take returns the claimed run of the named unit, claiming runs until it is found.
func (c *coordination) take(key string) workerapi.AgentRunCommand {
	c.t.Helper()
	if command, ok := c.claimed[key]; ok {
		delete(c.claimed, key)
		return command
	}
	return c.claimSkipping(func(command workerapi.AgentRunCommand) bool {
		run, _ := c.store.get(command.ID)
		return run.UnitKey == key
	})
}

func (c *coordination) delivery() map[string]childDelivery {
	c.t.Helper()
	rows := decodeList[childDelivery](c.t, c.call(http.MethodGet, "/api/v1/objectives/"+c.epic.ID+"/delivery", ""))
	byID := map[string]childDelivery{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	return byID
}

func (c *coordination) graphByID(id string) workGraph {
	c.t.Helper()
	for _, graph := range decodeList[workGraph](c.t, c.call(http.MethodGet, "/api/v1/work-graphs", "")) {
		if graph.ID == id {
			return graph
		}
	}
	c.t.Fatalf("work graph %s is not listed", id)
	return workGraph{}
}

// unitStates is the state of every unit of a graph, keyed by unit.
func (c *coordination) unitStates(id string) map[string]string {
	c.t.Helper()
	graph := c.graphByID(id)
	states := map[string]string{"": graph.Status}
	for _, unit := range graph.Units {
		states[unit.Key] = unit.State
	}
	return states
}

// requireGammaBlocked asserts the dependent child is still blocked on Alpha and cannot be planned.
func (c *coordination) requireGammaBlocked() {
	c.t.Helper()
	if row := c.delivery()[c.gamma.ID]; row.State != deliveryBlocked || row.Reason != "waits for Alpha" {
		c.t.Fatalf("Gamma = %#v, want blocked waiting for Alpha", row)
	}
	c.objectiveID = c.gamma.ID
	if _, response := c.propose(c.planBody(unitJSON("gamma-work", unitProduce, c.profile.ID),
		unitJSON("gamma-integrate", unitIntegrate, "", "gamma-work"),
		unitJSON("review-gamma-integrate", unitReview, c.reviewer.ID,
			"gamma-integrate"))); response.StatusCode != http.StatusConflict {
		c.t.Fatalf("proposing a plan for blocked Gamma = %d, want 409", response.StatusCode)
	}
}

// claimBoth claims the two queued producers, whichever the queue hands out first.
func (c *coordination) claimBoth() (alpha, beta workerapi.AgentRunCommand) {
	c.t.Helper()
	return c.take("alpha-work"), c.take("beta-work")
}

func TestObjectiveCoordinationResumesIdenticallyAfterRestart(t *testing.T) {
	c := newCoordination(t)
	alpha, beta := c.claimBoth()
	c.handOff(alpha, commit(1), "alpha-work")
	c.handOff(beta, commit(2), "beta-work")
	beforeDelivery := c.delivery()
	beforeAlpha, beforeBeta := c.unitStates(c.alphaGraph.ID), c.unitStates(c.betaGraph.ID)

	objectives := c.store.graphs.objectives
	reopened, err := openObjectiveStore(objectives.path, objectives.products)
	if err != nil {
		t.Fatal(err)
	}
	c.store.graphs.objectives = reopened
	c.restart()

	if after := c.delivery(); !reflect.DeepEqual(after, beforeDelivery) {
		t.Fatalf("delivery after restart = %#v, want %#v", after, beforeDelivery)
	}
	if after := c.unitStates(c.alphaGraph.ID); !reflect.DeepEqual(after, beforeAlpha) {
		t.Fatalf("Alpha graph after restart = %v, want %v", after, beforeAlpha)
	}
	if after := c.unitStates(c.betaGraph.ID); !reflect.DeepEqual(after, beforeBeta) {
		t.Fatalf("Beta graph after restart = %v, want %v", after, beforeBeta)
	}
	c.requireGammaBlocked()
	// Both graphs continue where they stopped: each integration is still claimable exactly once.
	c.take("alpha-integrate")
	c.take("beta-integrate")
	c.nothingToClaim()
}

func TestCancellingOneChildGraphLeavesItsIndependentSiblingRunning(t *testing.T) {
	c := newCoordination(t)
	if response := c.call(http.MethodPost, "/api/v1/work-graphs/"+c.alphaGraph.ID+"/cancel", ""); response.Code != http.StatusOK {
		t.Fatalf("cancel Alpha's graph = HTTP %d", response.Code)
	}
	if status := c.graphByID(c.alphaGraph.ID).Status; status != graphCancelled {
		t.Fatalf("Alpha graph = %s, want cancelled", status)
	}
	if status := c.graphByID(c.betaGraph.ID).Status; status != graphActive {
		t.Fatalf("Beta graph = %s after cancelling Alpha's, want active", status)
	}
	got := c.delivery()
	if got[c.beta.ID].State != deliveryExecuting || got[c.alpha.ID].State != deliveryAttention {
		t.Fatalf("delivery after cancelling Alpha = %#v", got)
	}
	c.requireGammaBlocked()
	c.take("beta-work")
	c.nothingToClaim()
}

func TestFailedChildGraphDoesNotBlockItsIndependentSibling(t *testing.T) {
	c := newCoordination(t)
	alpha, beta := c.claimBoth()
	c.report(alpha, workerapi.AgentRunResult{Status: "failed", Error: "Verification failed.",
		TerminationReason: workerapi.TerminationVerification, Verification: workerapi.VerificationFailed})
	if status := c.graphByID(c.alphaGraph.ID).Status; status != graphFailed {
		t.Fatalf("Alpha graph = %s, want failed", status)
	}
	got := c.delivery()
	if got[c.alpha.ID].State != deliveryAttention || got[c.beta.ID].State != deliveryExecuting {
		t.Fatalf("delivery after Alpha failed = %#v", got)
	}
	c.requireGammaBlocked()
	// Beta continues to its integration.
	c.handOff(beta, commit(2), "beta-work")
	c.take("beta-integrate")
	if status := c.graphByID(c.betaGraph.ID).Status; status != graphActive {
		t.Fatalf("Beta graph = %s after Alpha failed, want active", status)
	}
}

func TestSiblingWorkStaysClaimableWhileAChildWaitsOnADecision(t *testing.T) {
	c := newCoordination(t)
	alpha, beta := c.claimBoth()
	c.report(alpha, workerapi.AgentRunResult{Output: "Need a decision.",
		Result: `{"decision_request":{"question":"Comma or semicolon?","options":["comma","semicolon"]}}`})
	graph := c.graphByID(c.alphaGraph.ID)
	if _, open := graph.openDecision("alpha-work"); !open || graph.unit("alpha-work").State != unitBlocked {
		t.Fatalf("Alpha after its decision request = %s %#v", graph.Status, graph.unit("alpha-work"))
	}
	c.handOff(beta, commit(2), "beta-work")
	c.take("beta-integrate")
	c.requireGammaBlocked()
}
