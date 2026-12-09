package main

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// proposalStory creates a product story with one confirmed and one proposed requirement.
func proposalStory(t *testing.T, harness *graphHarness) (story, string, string) {
	t.Helper()
	productID := strings.Repeat("e", 32)
	now := time.Now().UTC()
	harness.store.stories.products.items[productID] = product{ID: productID, Name: "Shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	harness.store.graphs.objectives.products.items[productID] = harness.store.stories.products.items[productID]
	created := decodeStory(t, harness.call(http.MethodPost, "/api/v1/products/"+productID+"/stories", `{"title":"Kickoff"}`))
	entry := decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+created.ID+"/entries",
		`{"kind":"conversation","text":"Ten payment methods and courier rates."}`)).Entries[0].ID
	path := "/api/v1/stories/" + created.ID + "/requirements"
	harness.call(http.MethodPost, path, `{"kind":"functional","statement":"Ten payment methods","sources":["`+entry+`"]}`)
	withBoth := decodeStory(t, harness.call(http.MethodPost, path,
		`{"kind":"functional","statement":"Courier rates","sources":["`+entry+`"]}`))
	confirmed, unconfirmed := withBoth.Requirements[0].ID, withBoth.Requirements[1].ID
	decodeStory(t, harness.call(http.MethodPatch, path+"/"+confirmed, `{"status":"confirmed","expected_revision":1}`))
	return withBoth, confirmed, unconfirmed
}

func TestStoryProposalApprovalCreatesTraceableObjectiveOnce(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, unconfirmed := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	if response := harness.call(http.MethodPost, proposals,
		`{"title":"Couriers","requirement_ids":["`+unconfirmed+`"]}`); response.Code != http.StatusBadRequest {
		t.Fatalf("proposal for an unconfirmed requirement = %d, want 400", response.Code)
	}
	withProposals := decodeStory(t, harness.call(http.MethodPost, proposals,
		`{"title":"Payments","description":"Checkout payments.","requirement_ids":["`+confirmed+`"]}`))
	secondConfirmed := decodeStory(t, harness.call(http.MethodPatch, "/api/v1/stories/"+item.ID+"/requirements/"+unconfirmed,
		`{"status":"confirmed","expected_revision":1}`)).Requirements[1].ID
	withProposals = decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Couriers","requirement_ids":["`+secondConfirmed+`"]}`))
	first, second := withProposals.Proposals[0], withProposals.Proposals[1]
	merged := decodeStory(t, harness.call(http.MethodPatch, proposals+"/"+second.ID,
		`{"status":"merged","merged_into":"`+first.ID+`","expected_revision":1}`))
	if merged.Proposals[1].Status != proposalMerged || merged.Proposals[1].MergedInto != first.ID ||
		len(merged.Proposals[0].RequirementIDs) != 2 || merged.Proposals[0].Revision != 2 {
		t.Fatalf("merge must move requirements into its target: %#v", merged.Proposals)
	}
	if response := harness.call(http.MethodPost, proposals+"/"+first.ID+"/approve", `{"expected_revision":1}`); response.Code != http.StatusConflict {
		t.Fatalf("approval of a superseded revision = %d, want 409", response.Code)
	}
	approved := decodeStory(t, harness.call(http.MethodPost, proposals+"/"+first.ID+"/approve", `{"expected_revision":2}`))
	if approved.Proposals[0].Status != proposalApproved || approved.Proposals[0].ObjectiveID != first.ID {
		t.Fatalf("approved proposal = %#v", approved.Proposals[0])
	}
	work, exists := harness.store.graphs.objectives.get(first.ID)
	if !exists || work.Kind != kindObjective || work.ProductID != item.ProductID || len(work.RequirementRefs) != 2 ||
		work.RequirementRefs[0] != (requirementRef{StoryID: item.ID, RequirementID: confirmed, Revision: 2}) {
		t.Fatalf("created objective = %#v (exists %v)", work, exists)
	}
	if response := harness.call(http.MethodPost, proposals+"/"+first.ID+"/approve", `{"expected_revision":3}`); response.Code != http.StatusConflict {
		t.Fatalf("second approval = %d, want 409", response.Code)
	}
}

// #623: a second Story's proposal adds its requirements to an existing Objective instead of creating another; it is a
// scope change that reopens the completed item and clears its acceptance.
func TestSeveralStoriesContributeToOneObjective(t *testing.T) {
	harness := newGraphHarness(t)
	first, firstRequirement, _ := proposalStory(t, harness)
	second, secondRequirement, _ := proposalStory(t, harness)
	propose := func(storyID, requirement string) objectiveProposal {
		saved := decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+storyID+"/proposals",
			`{"title":"Payments","requirement_ids":["`+requirement+`"]}`))
		return saved.Proposals[len(saved.Proposals)-1]
	}
	created := propose(first.ID, firstRequirement)
	decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+first.ID+"/proposals/"+created.ID+"/approve", `{"expected_revision":1}`))
	if response := harness.call(http.MethodPatch, "/api/v1/objectives/"+created.ID, `{"status":"completed"}`); response.Code != http.StatusOK {
		t.Fatalf("complete = %d %s", response.Code, response.Body)
	}
	before, _ := harness.store.graphs.objectives.get(created.ID)

	added := propose(second.ID, secondRequirement)
	approve := "/api/v1/stories/" + second.ID + "/proposals/" + added.ID + "/approve"
	if code := harness.call(http.MethodPost, approve, `{"expected_revision":1,"objective_id":"`+created.ID+`","parent_id":"`+created.ID+`"}`).Code; code != http.StatusBadRequest {
		t.Fatalf("objective_id with a parent = %d, want 400", code)
	}
	approved := decodeStory(t, harness.call(http.MethodPost, approve, `{"expected_revision":1,"objective_id":"`+created.ID+`"}`))
	if proposal := approved.Proposals[len(approved.Proposals)-1]; proposal.Status != proposalApproved || proposal.ObjectiveID != created.ID {
		t.Fatalf("second story's proposal = %#v", proposal)
	}
	if _, exists := harness.store.graphs.objectives.get(added.ID); exists {
		t.Fatal("contributing created a second work item")
	}
	work, _ := harness.store.graphs.objectives.get(created.ID)
	stories := map[string]bool{}
	for _, ref := range work.RequirementRefs {
		stories[ref.StoryID] = true
	}
	if len(work.RequirementRefs) != 2 || !stories[first.ID] || !stories[second.ID] || work.Status != "in_progress" ||
		work.Acceptance != nil || work.ScopeRevision != work.Revision || work.Revision <= before.Revision {
		t.Fatalf("objective after a second story contributed = %#v", work)
	}
	// Another product's item is refused.
	other, now := strings.Repeat("f", 32), time.Now().UTC()
	harness.store.graphs.objectives.products.items[other] = product{ID: other, Name: "Other shop",
		RepositoryIDs: []string{testProjectID}, CreatedAt: now, UpdatedAt: now}
	foreign, _, err := harness.store.graphs.objectives.insert(requestAccess{}, objective{ID: strings.Repeat("9", 32),
		Title: "Elsewhere", ProductID: other, Status: "in_progress", Kind: kindObjective, Revision: 1, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatalf("insert foreign objective: %v", err)
	}
	third := propose(second.ID, secondRequirement)
	if code := harness.call(http.MethodPost, "/api/v1/stories/"+second.ID+"/proposals/"+third.ID+"/approve",
		`{"expected_revision":1,"objective_id":"`+foreign.ID+`"}`).Code; code != http.StatusBadRequest {
		t.Fatalf("contribution across products = %d, want 400", code)
	}
}

// #623: the edges of adding a proposal to an existing work item: kind and cancelled refusals, an identical retry,
// a re-pinned revision, and recovery when the story write failed after the work item was written.
func TestContributionEdgesAndRecovery(t *testing.T) {
	harness := newGraphHarness(t)
	first, firstRequirement, _ := proposalStory(t, harness)
	second, secondRequirement, _ := proposalStory(t, harness)
	propose := func(storyID, requirement, kind string) objectiveProposal {
		saved := decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+storyID+"/proposals",
			`{"title":"Payments","kind":"`+kind+`","requirement_ids":["`+requirement+`"]}`))
		return saved.Proposals[len(saved.Proposals)-1]
	}
	target := propose(first.ID, firstRequirement, "objective")
	decodeStory(t, harness.call(http.MethodPost, "/api/v1/stories/"+first.ID+"/proposals/"+target.ID+"/approve", `{"expected_revision":1}`))
	objectives := harness.store.graphs.objectives
	approveInto := func(proposal objectiveProposal) int {
		return harness.call(http.MethodPost, "/api/v1/stories/"+second.ID+"/proposals/"+proposal.ID+"/approve",
			`{"expected_revision":`+strconv.Itoa(proposal.Revision)+`,"objective_id":"`+target.ID+`"}`).Code
	}
	if code := approveInto(propose(second.ID, secondRequirement, "task")); code != http.StatusBadRequest {
		t.Fatalf("task proposal into an objective = %d, want 400", code)
	}

	// The work item is written but the story write is lost: reading the story finishes the approval, and the proposal
	// can no longer be rejected or approved as a new item.
	interrupted := propose(second.ID, secondRequirement, "objective")
	refs := []requirementRef{{StoryID: second.ID, RequirementID: secondRequirement, Revision: 2}}
	receipt := contributionReceipt{StoryID: second.ID, ProposalID: interrupted.ID, Revision: interrupted.Revision, By: "someone"}
	if _, status, err := objectives.contribute(requestAccess{}, target.ID, kindObjective, first.ProductID, receipt, refs); err != nil {
		t.Fatalf("contribute = %d %v", status, err)
	}
	afterWrite, _ := objectives.get(target.ID)
	recovered := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+second.ID, ""))
	proposal := recovered.Proposals[slices.IndexFunc(recovered.Proposals, func(p objectiveProposal) bool { return p.ID == interrupted.ID })]
	if proposal.Status != proposalApproved || proposal.ObjectiveID != target.ID || proposal.DecidedBy != "someone" {
		t.Fatalf("interrupted contribution not recovered: %#v", proposal)
	}
	// An identical retry changes nothing.
	if _, _, err := objectives.contribute(requestAccess{}, target.ID, kindObjective, first.ProductID, receipt, refs); err != nil {
		t.Fatal(err)
	}
	if retried, _ := objectives.get(target.ID); retried.Revision != afterWrite.Revision {
		t.Fatalf("identical retry changed the item: revision %d -> %d", afterWrite.Revision, retried.Revision)
	}
	// A newer revision of the same requirement re-pins it as a scope change.
	repinned := contributionReceipt{StoryID: second.ID, ProposalID: "other", Revision: 1, By: "someone"}
	updated, _, err := objectives.contribute(requestAccess{}, target.ID, kindObjective, first.ProductID, repinned,
		[]requirementRef{{StoryID: second.ID, RequirementID: secondRequirement, Revision: 3}})
	if err != nil || updated.ScopeRevision != updated.Revision || len(updated.RequirementRefs) != 2 ||
		updated.RequirementRefs[1].Revision != 3 {
		t.Fatalf("re-pinned contribution = %#v, %v", updated, err)
	}
	// A cancelled item takes nothing.
	cancelled := updated
	cancelled.Status = "cancelled"
	objectives.items[target.ID] = cancelled
	if _, status, _ := objectives.contribute(requestAccess{}, target.ID, kindObjective, first.ProductID, receipt, refs); status != http.StatusConflict {
		t.Fatalf("contribution into a cancelled item = %d, want 409", status)
	}
}

func TestStoryDiscoverySuggestsObjectivesOnlyForConfirmedRequirements(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, unconfirmed := proposalStory(t, harness)
	if response := harness.call(http.MethodPost, "/api/v1/stories/"+item.ID+"/discovery",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`); response.Code != http.StatusCreated {
		t.Fatalf("request discovery = %d", response.Code)
	}
	command := harness.claim()
	if !strings.Contains(command.Prompt, "Requirement id "+confirmed+" (confirmed)") {
		t.Fatalf("discovery context lacks requirement ids:\n%s", command.Prompt)
	}
	result := `{"discovery":{"objectives":[
		{"title":"Payments","rationale":"One outcome","kind":"objective","requirements":["` + confirmed + `"]},
		{"title":"Couriers","kind":"objective","requirements":["` + unconfirmed + `"]}]}}`
	harness.report(command, workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.", Result: result})
	admitted := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+item.ID, ""))
	if len(admitted.Proposals) != 1 || admitted.Proposals[0].Title != "Payments" ||
		!strings.HasPrefix(admitted.Proposals[0].ProposedBy, "agent:") || len(admitted.Discoveries[0].Problems) != 1 {
		t.Fatalf("admitted proposals = %#v, problems %v", admitted.Proposals, admitted.Discoveries[0].Problems)
	}
}

// #632: discovery's ordering of objectives survives into the approved objectives, and approval out of order is refused.
func TestSuggestedObjectiveOrderBecomesDependencies(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	stories := harness.store.stories
	stories.mu.Lock()
	stored := stories.items[item.ID]
	problems := stored.admitSuggestions([]objectiveSuggestion{
		{Title: "Checkout", Kind: kindObjective, Requirements: []string{confirmed}, After: []string{"Catalog", "Nowhere"}},
		{Title: "Catalog", Kind: kindObjective, Requirements: []string{confirmed}},
	}, agentRun{AgentName: "Planner"}, storyDiscovery{RequirementRevisions: stored.requirementRevisions()})
	stories.items[item.ID] = stored
	stories.mu.Unlock()
	checkout, catalog := stored.Proposals[0], stored.Proposals[1]
	if len(checkout.After) != 1 || checkout.After[0] != catalog.ID || len(problems) != 1 || !strings.Contains(problems[0], "Nowhere") {
		t.Fatalf("order = %#v, problems = %v", checkout.After, problems)
	}
	proposals := "/api/v1/stories/" + item.ID + "/proposals/"
	if response := harness.call(http.MethodPost, proposals+checkout.ID+"/approve", `{"expected_revision":1}`); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "approve \"Catalog\" first") {
		t.Fatalf("approving out of order = %d %s", response.Code, response.Body.String())
	}
	harness.call(http.MethodPost, proposals+catalog.ID+"/approve", `{"expected_revision":1}`)
	harness.call(http.MethodPost, proposals+checkout.ID+"/approve", `{"expected_revision":1}`)
	if work, exists := harness.store.graphs.objectives.get(checkout.ID); !exists || len(work.DependsOn) != 1 || work.DependsOn[0] != catalog.ID {
		t.Fatalf("checkout objective = %#v", work)
	}
}

// #701: a plan for an objective approved from a story freezes the objective's confirmed requirements, every unit run
// sees them, and the integrated-candidate review must account for each one.
func TestPlanCarriesTheObjectiveConfirmedRequirements(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	withProposal := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`))
	proposal := withProposal.Proposals[0]
	harness.call(http.MethodPost, proposals+"/"+proposal.ID+"/approve", `{"expected_revision":1}`)
	harness.objectiveID = proposal.ID
	harness.store.graphs.objectives.products.stories = harness.store.stories
	graph := harness.start(harness.reviewedPlan())
	plans := harness.store.graphs.plans[proposal.ID]
	if len(plans) != 1 || !strings.Contains(plans[0].RequirementContext, "Ten payment methods") {
		t.Fatalf("plan requirement context = %q", plans[0].RequirementContext)
	}
	if prompt := harness.claimUnit("api").Prompt; !strings.Contains(prompt, "Confirmed requirements this objective delivers") ||
		!strings.Contains(prompt, "Ten payment methods") {
		t.Fatalf("producer prompt lacks the confirmed requirements:\n%s", prompt)
	}
	final := harness.store.graphs.runContextText(t, agentRun{GraphID: graph.ID, UnitKey: "review-all"})
	if !strings.Contains(final, "whether the integrated candidate delivers it") {
		t.Fatalf("final review is not asked to verify the requirements:\n%s", final)
	}
	if review := harness.store.graphs.runContextText(t, agentRun{GraphID: graph.ID, UnitKey: "review-api"}); strings.Contains(review, "As the final review") {
		t.Fatal("a candidate review was given the final-review requirement check")
	}
}

// #710: a later discovery pass can order a new objective after one approved earlier from the same story.
func TestSuggestionCanFollowAnApprovedObjective(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	proposals := "/api/v1/stories/" + item.ID + "/proposals"
	first := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Server foundation","requirement_ids":["`+confirmed+`"]}`)).Proposals[0]
	harness.call(http.MethodPost, proposals+"/"+first.ID+"/approve", `{"expected_revision":1}`)
	stories := harness.store.stories
	stories.mu.Lock()
	stored := stories.items[item.ID]
	problems := stored.admitSuggestions([]objectiveSuggestion{{Title: "Ceramics catalog", Kind: kindObjective,
		Requirements: []string{confirmed}, After: []string{"server foundation"}}}, agentRun{AgentName: "Planner"},
		storyDiscovery{RequirementRevisions: stored.requirementRevisions()})
	stories.items[item.ID] = stored
	stories.mu.Unlock()
	remediation := stored.Proposals[len(stored.Proposals)-1]
	if len(problems) != 0 || len(remediation.After) != 1 || remediation.After[0] != first.ID {
		t.Fatalf("order = %#v, problems %v", remediation.After, problems)
	}
	harness.call(http.MethodPost, proposals+"/"+remediation.ID+"/approve", `{"expected_revision":1}`)
	if work, exists := harness.store.graphs.objectives.get(remediation.ID); !exists || len(work.DependsOn) != 1 || work.DependsOn[0] != first.ID {
		t.Fatalf("remediation objective = %#v", work)
	}
}

// conflictWith has a discovery pass reword a confirmed requirement as conflicting, through the public API.
func conflictWith(t *testing.T, harness *graphHarness, storyID, requirementID, statement string) {
	t.Helper()
	if response := harness.call(http.MethodPost, "/api/v1/stories/"+storyID+"/discovery",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`); response.Code != http.StatusCreated {
		t.Fatalf("request discovery = %d %s", response.Code, response.Body.String())
	}
	source := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+storyID, "")).Entries[0].ID
	result := `{"discovery":{"requirements":[{"statement":"` + statement + `","kind":"functional","sources":["` + source +
		`"],"revises":"` + requirementID + `","conflict":true}]}}`
	harness.report(harness.claim(), workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit(9), Output: "Done.", Result: result})
	stored := decodeStory(t, harness.call(http.MethodGet, "/api/v1/stories/"+storyID, ""))
	index := slices.IndexFunc(stored.Requirements, func(item requirement) bool { return item.ID == requirementID })
	if index < 0 || stored.Requirements[index].current().Status != requirementConflicting {
		t.Fatalf("conflicting revision not admitted: %#v", stored.Requirements)
	}
}

// #631: a discovery agent is given the confirmed wording in force, and a conflicting revision only as pending.
func TestDiscoveryContextKeepsConfirmedRevisionInForce(t *testing.T) {
	harness := newGraphHarness(t)
	item, confirmed, _ := proposalStory(t, harness)
	conflictWith(t, harness, item.ID, confirmed, "Eleven payment methods")
	if response := harness.call(http.MethodPost, "/api/v1/stories/"+item.ID+"/discovery",
		`{"agent_id":"`+harness.reviewer.ID+`","project_id":"`+testProjectID+`"}`); response.Code != http.StatusCreated {
		t.Fatalf("request discovery = %d", response.Code)
	}
	prompt := harness.claim().Prompt
	if !strings.Contains(prompt, "Requirement id "+confirmed+" (confirmed): Ten payment methods (revision 2)") ||
		!strings.Contains(prompt, "Pending revision 3 of "+confirmed+" (conflicting by agent:Reviewer, NOT in force): Eleven payment methods") {
		t.Fatalf("discovery context does not keep the confirmed revision in force:\n%s", prompt)
	}
}

// #631: a plan's requirement context keeps the approved confirmed wording and says what changed since approval: a
// pending revision is not in force, a newer confirmed revision is, a rejected pending revision changes nothing, and
// approved wording a person rejected is no longer agreed.
func TestPlanRequirementContextNamesChangesSinceApproval(t *testing.T) {
	const approved = "- Ten payment methods _(requirement %s, revision 2)_"
	cases := []struct {
		name   string
		change func(harness *graphHarness, path string)
		want   string
	}{
		{"pending conflict", func(*graphHarness, string) {},
			"revision 3 (conflicting by agent:Reviewer) is pending and NOT in force; do not plan for it: Eleven payment methods"},
		{"newer confirmed", func(harness *graphHarness, path string) {
			harness.call(http.MethodPatch, path, `{"status":"confirmed","expected_revision":3}`)
		}, "revision 4 is confirmed and in force; this Objective was approved against revision 2. In force: Eleven payment methods"},
		{"rejected pending", func(harness *graphHarness, path string) {
			harness.call(http.MethodPatch, path, `{"status":"rejected","expected_revision":3}`)
		}, ""},
		{"approved wording rejected", func(harness *graphHarness, path string) {
			harness.call(http.MethodPatch, path, `{"status":"rejected","expected_revision":3}`)
			harness.call(http.MethodPatch, path, `{"status":"rejected","expected_revision":4}`)
		}, "the wording this Objective was approved against (revision 2) is no longer agreed; revision 5 (rejected by local) " +
			"is in force. Do not plan for the approved wording."},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			harness := newGraphHarness(t)
			item, confirmed, _ := proposalStory(t, harness)
			proposals := "/api/v1/stories/" + item.ID + "/proposals"
			proposal := decodeStory(t, harness.call(http.MethodPost, proposals, `{"title":"Payments","requirement_ids":["`+confirmed+`"]}`)).Proposals[0]
			if response := harness.call(http.MethodPost, proposals+"/"+proposal.ID+"/approve", `{"expected_revision":1}`); response.Code >= http.StatusBadRequest {
				t.Fatalf("approve proposal = %d %s", response.Code, response.Body.String())
			}
			conflictWith(t, harness, item.ID, confirmed, "Eleven payment methods")
			test.change(harness, "/api/v1/stories/"+item.ID+"/requirements/"+confirmed)
			harness.objectiveID = proposal.ID
			harness.store.graphs.objectives.products.stories = harness.store.stories
			harness.start(harness.reviewedPlan())
			context := harness.store.graphs.plans[proposal.ID][0].RequirementContext
			if !strings.Contains(context, fmt.Sprintf(approved, confirmed[:8])) {
				t.Fatalf("plan requirement context lost the approved wording: %q", context)
			}
			if test.want == "" && strings.Contains(context, "since approval") || !strings.Contains(context, test.want) {
				t.Fatalf("plan requirement context = %q, want %q", context, test.want)
			}
		})
	}
}
