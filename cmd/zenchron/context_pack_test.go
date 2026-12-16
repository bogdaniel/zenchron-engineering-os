package main

import (
	"strings"
	"testing"
)

// runContextText is the compiled context of run; a failure to compile fails the test.
func (store *workGraphStore) runContextText(t *testing.T, run agentRun) string {
	t.Helper()
	text, _, err := store.runContext(run, requestAccess{})
	if err != nil {
		t.Fatalf("compile context: %v", err)
	}
	return text
}

// #819: mandatory sections are never shortened, optional ones are left out whole, and mandatory content over the
// limit is refused instead of being cut.
func TestContextPackNeverTruncatesMandatorySections(t *testing.T) {
	large := strings.Repeat("r", maxMandatoryContextSize-10)
	text, digest, mandatory, err := compileContextPack([]contextSection{
		{name: "requirements", source: "approved plan", revision: "plan revision 1", reason: "deliver", mandatory: true, text: large},
		{name: "earlier findings", source: "graphs", revision: "1", reason: "risk", text: strings.Repeat("f", maxEngineeringContextSize+1)},
		{name: "verification", source: "worker", revision: "x", reason: "checks", text: "verify"},
	}, "CONTRACT")
	if err != nil || !strings.Contains(text, large) || strings.Contains(text, "fff") || !strings.Contains(text, "verify") ||
		!strings.Contains(text, "earlier findings]") || !strings.Contains(text, "- requirements: approved plan at plan revision 1; deliver") ||
		!strings.HasSuffix(text, "CONTRACT") || len(digest) != 64 || mandatory != len(large) {
		t.Fatalf("pack = %d bytes, %q, %v", len(text), text[len(text)-300:], err)
	}
	if _, _, _, err := compileContextPack([]contextSection{{name: "requirements", mandatory: true, text: large + strings.Repeat("r", 11)}}, ""); err == nil ||
		!strings.Contains(err.Error(), "split the responsibility or re-plan") {
		t.Fatalf("over-limit mandatory context compiled: %v", err)
	}
}

func (harness *graphHarness) singleProducerPlan() string {
	return harness.planBody(unitJSON("api", unitProduce, harness.profile.ID), unitJSON("review-api", unitReview, harness.reviewer.ID, "api"),
		unitJSON("integrate", unitIntegrate, "", "review-api"), unitJSON("review-integrate", unitReview, harness.reviewer.ID, "integrate"))
}

// #819: a run whose mandatory context is over the limit fails its claim visibly instead of running with less.
func TestClaimFailsRunWhoseMandatoryContextIsTooLarge(t *testing.T) {
	harness := newGraphHarness(t)
	graph := harness.start(harness.singleProducerPlan())
	graphs := harness.store.graphs
	graphs.mu.Lock()
	graphs.graphs[graph.ID].unit("api").Acceptance = []string{strings.Repeat("a", maxMandatoryContextSize+1)}
	graphs.mu.Unlock()
	harness.nothingToClaim()
	run, _ := harness.store.get(harness.unit("api").RunIDs[0])
	if run.Status != "failed" || run.TerminationReason != contextOverflowReason || !strings.Contains(run.Error, "re-plan") ||
		run.AttemptLog[len(run.AttemptLog)-1].TerminationReason != contextOverflowReason {
		t.Fatalf("run = %s %s %q %+v", run.Status, run.TerminationReason, run.Error, run.AttemptLog)
	}
	// The overflow is deterministic: the unit fails at once naming split or re-plan, and no attempt is spent again.
	harness.nothingToClaim()
	if unit := harness.unit("api"); !strings.Contains(unit.Failure, "split the responsibility or re-plan") || len(unit.RunIDs) != 1 ||
		len(run.AttemptLog) != 1 {
		t.Fatalf("unit = %q runs %v attempts %d", unit.Failure, unit.RunIDs, len(run.AttemptLog))
	}
}

// #819: the task prompt is given whole too, so it counts toward the mandatory limit with the pack's sections.
func TestClaimCountsTheTaskPromptTowardTheMandatoryLimit(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.singleProducerPlan())
	runID := harness.unit("api").RunIDs[0]
	harness.store.mu.Lock()
	item := harness.store.items[runID]
	item.Prompt = strings.Repeat("p", maxMandatoryContextSize-100)
	harness.store.items[runID] = item
	harness.store.mu.Unlock()
	harness.nothingToClaim()
	if run, _ := harness.store.get(runID); run.TerminationReason != contextOverflowReason {
		t.Fatalf("run = %s %s %q", run.Status, run.TerminationReason, run.Error)
	}
}

// #819: compiled knowledge is reused while its inputs are unchanged and compiled again when the base commit, the
// repository-model revision or the finished work of the repository changes; a requirement change changes the digest.
func TestContextPackReuseAndInvalidation(t *testing.T) {
	harness := newObligationHarness(t)
	harness.produce("Polish styles", "style.css", "styles look right")
	graphs := harness.store.graphs
	run := agentRun{GraphID: harness.graph().ID, UnitKey: "api"}
	pack := func() contextPackRecord {
		t.Helper()
		_, record, err := graphs.runContext(run, requestAccess{})
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	first, second := pack(), pack()
	if first.Reused || !second.Reused || first.Digest != second.Digest {
		t.Fatalf("unchanged inputs were not reused: %+v %+v", first, second)
	}
	graphs.mu.Lock()
	graphs.graphs[run.GraphID].BaseCommit = commit(7)
	graphs.mu.Unlock()
	if rebased := pack(); rebased.Reused {
		t.Fatal("a new base commit reused the compiled pack")
	}
	products := graphs.objectives.products
	linked := products.items[harness.productID]
	linked.RepositoryModels = append(linked.RepositoryModels, repositoryModel{Status: "admitted", Repository: harness.graph().Repository,
		Commit: commit(5), Model: &repositoryModelResult{}})
	products.items[harness.productID] = linked
	if remodelled, again := pack(), pack(); remodelled.Reused || !again.Reused {
		t.Fatalf("a new repository model revision was not compiled once: %+v %+v", remodelled, again)
	}
	// Another admitted model at the same commit and count (a re-admission in place) is a new identity.
	linked = products.items[harness.productID]
	linked.RepositoryModels[len(linked.RepositoryModels)-1].Provenance = "re-mapped"
	products.items[harness.productID] = linked
	if readmitted := pack(); readmitted.Reused {
		t.Fatal("a re-admitted repository model reused the compiled pack")
	}
	harness.finishedGraph(strings.Repeat("1", 32), harness.objectiveOf(harness.productID), "style.css", "Clamp was lost")
	if learned := pack(); learned.Reused {
		t.Fatal("newly finished work of the repository reused the compiled pack")
	}
	before := pack()
	graphs.mu.Lock()
	graph := graphs.graphs[run.GraphID]
	graphs.plans[graph.ObjectiveID][graph.PlanRevision-1].RequirementContext = "- R1: totals include tax"
	graphs.mu.Unlock()
	if changed := pack(); changed.Digest == before.Digest {
		t.Fatal("a requirement change kept the pack digest")
	}
}

// #819: a remediation pass reads the finding it resolves, with provenance, before requirements and acceptance; a
// reviewer receives the exact candidate and no findings-to-resolve section.
func TestContextPackSelectsByRole(t *testing.T) {
	harness := newGraphHarness(t)
	harness.start(harness.singleProducerPlan())
	harness.handOff(harness.claimUnit("api"), commit(1), "api done")
	review := harness.claimUnit("review-api")
	if !strings.Contains(review.Prompt, "--- candidate diff begins ---") || !strings.Contains(review.Prompt, "- candidate: unit api at commit") ||
		strings.Contains(review.Prompt, "findings to resolve") {
		t.Fatalf("reviewer context:\n%s", review.Prompt)
	}
	harness.verdict(review, commit(1), `{"review":{"verdict":"block","findings":[{"title":"Tax is lost","detail":"keep tax","file":"cart.go","line":3,"severity":"high"}]}}`)
	remediation := harness.claimUnit("api").Prompt
	finding := strings.Index(remediation, "Finding from \"review-api\" (message ")
	if finding < 0 || !strings.Contains(remediation, "Tax is lost (cart.go:3)") || finding > strings.Index(remediation, "Acceptance criteria:") ||
		!strings.Contains(remediation, "- findings to resolve: work graph") || strings.Contains(remediation, "--- candidate diff begins ---") {
		t.Fatalf("remediation context:\n%s", remediation)
	}
}
