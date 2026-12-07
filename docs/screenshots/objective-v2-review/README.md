# Objective v2 reference-design review package (#631, #594)

One place for the owner's visual approval of the Objective v2 screens. Every screen is captured at desktop
1672×941 and mobile 390×844 from this branch's dashboard (served locally on `127.0.0.1:4199`, clock fixed at
2026-01-15 12:00 UTC, locale en-US).

- **Mock** captures use the dashboard's illustrative sample data (`?mode=mock`, local hosts only).
- **Live (intercepted)** captures run the Live dashboard with every `/api/v1/...` request answered by Playwright
  route fixtures, the same shapes the specs in `dashboard/e2e/objective-v2-live-states.spec.ts` use. No control
  plane was running and no request wrote anything (each capture recorded zero non-GET requests).
- Every capture also checked that the page has no horizontal overflow (`scrollWidth <= innerWidth`); all passed.
- The captures are not test baselines. The specs listed per screen are the regression checks.

Approval of these designs is the owner's decision; this package only presents them.

## Screens

### 01. Stories (Mock)

- Route: `/?mode=mock#workspace` → Stories
- Source: Mock
- State: Sample story, coverage row, actions disabled
- Images: [desktop](01-stories-mock-1672.png) · [mobile](01-stories-mock-390.png)
- Implemented in: [WorkspaceStories.tsx](../../../dashboard/src/WorkspaceStories.tsx), [RequirementCoverage.tsx](../../../dashboard/src/RequirementCoverage.tsx), [story-preview.ts](../../../dashboard/src/story-preview.ts)
- Covered by: [objective-v2-states.spec.ts](../../../dashboard/e2e/objective-v2-states.spec.ts), [workspace-stories.spec.ts](../../../dashboard/e2e/workspace-stories.spec.ts)
- Decision needed: Is the Mock Stories layout (coverage above, list left, detail right) the approved structure?

### 02. Requirements: revisions and confirm

- Route: `/?mode=live&product=<id>#workspace` → Stories → story
- Source: Live (intercepted)
- State: Confirmed rev 1 with a conflicting AI rev 2, a proposed requirement, a confirmed NFR; history expanded
- Images: [desktop](02-requirements-revisions-live-1672.png) · [mobile](02-requirements-revisions-live-390.png)
- Implemented in: [StoryRequirements.tsx](../../../dashboard/src/StoryRequirements.tsx), [storiesData.ts](../../../dashboard/src/storiesData.ts)
- Covered by: [workspace-stories.spec.ts](../../../dashboard/e2e/workspace-stories.spec.ts)
- Decision needed: Should a conflicting revision show the confirmed wording in force next to the new one?

### 03. Objective proposals

- Route: same as 02
- Source: Live (intercepted)
- State: Two open proposals (approve / reject / merge / split), one approved into an existing item
- Images: [desktop](03-proposals-live-1672.png) · [mobile](03-proposals-live-390.png)
- Implemented in: [StoryProposals.tsx](../../../dashboard/src/StoryProposals.tsx)
- Covered by: [workspace-stories.spec.ts](../../../dashboard/e2e/workspace-stories.spec.ts)
- Decision needed: Approve the proposal card action layout.

### 04. Discovery decision wait

- Route: same as 02
- Source: Live (intercepted)
- State: Discovery pass `waiting_for_decision` with two answers
- Images: [desktop](04-discovery-decision-live-1672.png) · [mobile](04-discovery-decision-live-390.png)
- Implemented in: [StoryRequirements.tsx](../../../dashboard/src/StoryRequirements.tsx), [PassDecision.tsx](../../../dashboard/src/PassDecision.tsx), [ReadOnlyRunRequest.tsx](../../../dashboard/src/ReadOnlyRunRequest.tsx)
- Covered by: [workspace-stories.spec.ts](../../../dashboard/e2e/workspace-stories.spec.ts) (discovery waits for a person decision)
- Decision needed: Accept the decision presentation and the run button label while waiting.

### 05. Hierarchy / Structure tab

- Route: `/?mode=mock&objective=OBJ-1506&tab=structure#objectives`
- Source: Mock
- State: Objective with two child Tasks, GitHub conflict illustration
- Images: [desktop](05-structure-mock-1672.png) · [mobile](05-structure-mock-390.png)
- Implemented in: [ObjectiveStructure.tsx](../../../dashboard/src/ObjectiveStructure.tsx), [ObjectiveDetail.tsx](../../../dashboard/src/ObjectiveDetail.tsx)
- Covered by: [objective-v2-states.spec.ts](../../../dashboard/e2e/objective-v2-states.spec.ts), [objective-hierarchy.spec.ts](../../../dashboard/e2e/objective-hierarchy.spec.ts)
- Decision needed: Approve Structure field order and the child chips.

### 06. Tasks / Subtasks tree

- Route: `/?mode=mock#objectives` → Tree
- Source: Mock
- State: Objective → Task → Subtask nesting with dependency note
- Images: [desktop](06-tree-mock-1672.png) · [mobile](06-tree-mock-390.png)
- Implemented in: [ObjectiveTree.tsx](../../../dashboard/src/ObjectiveTree.tsx)
- Covered by: [objective-v2-states.spec.ts](../../../dashboard/e2e/objective-v2-states.spec.ts), [objective-hierarchy.spec.ts](../../../dashboard/e2e/objective-hierarchy.spec.ts)
- Decision needed: Approve tree indentation and kind badges.

### 07. Workflow bindings and history

- Route: `/?mode=mock&objective=OBJ-1520&tab=structure#objectives`
- Source: Mock
- State: Task with parent, two binding history entries
- Images: [desktop](07-workflow-binding-history-mock-1672.png) · [mobile](07-workflow-binding-history-mock-390.png)
- Implemented in: [ObjectiveStructure.tsx](../../../dashboard/src/ObjectiveStructure.tsx), [productEditor.tsx](../../../dashboard/src/productEditor.tsx) (workflowHistorySchema)
- Covered by: [workflow-binding.spec.ts](../../../dashboard/e2e/workflow-binding.spec.ts)
- Decision needed: Approve the history wording “who: from → to (version)”.

### 08. GitHub conflict resolution

- Route: `/?mode=live&objective=<id>&tab=structure#objectives`
- Source: Live (intercepted)
- State: Linked issue with both versions and Keep / Re-apply actions
- Images: [desktop](08-github-conflict-live-1672.png) · [mobile](08-github-conflict-live-390.png)
- Implemented in: [ObjectiveGitHubIssue.tsx](../../../dashboard/src/ObjectiveGitHubIssue.tsx), [ObjectiveStructure.tsx](../../../dashboard/src/ObjectiveStructure.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts), [objective-github-issue.spec.ts](../../../dashboard/e2e/objective-github-issue.spec.ts)
- Decision needed: Approve the conflict layout and button wording.

### 09. Decomposition decision wait

- Route: `/?mode=live&objective=<id>#objectives` → ⋯ → Decompose into Tasks…
- Source: Live (intercepted)
- State: Pass `waiting_for_decision`
- Images: [desktop](09-decomposition-decision-live-1672.png) · [mobile](09-decomposition-decision-live-390.png)
- Implemented in: [ObjectiveDecomposition.tsx](../../../dashboard/src/ObjectiveDecomposition.tsx), [PassDecision.tsx](../../../dashboard/src/PassDecision.tsx)
- Covered by: [objective-decomposition.spec.ts](../../../dashboard/e2e/objective-decomposition.spec.ts)
- Decision needed: Same decision presentation as discovery: approve?

### 10. Decomposition batch approval, scope diff, estimates

- Route: same as 09
- Source: Live (intercepted)
- State: Proposed pass: scope diff (new / reuse / unchanged), agent estimates, one Task selected
- Images: [desktop](10-decomposition-batch-approval-live-1672.png) · [mobile](10-decomposition-batch-approval-live-390.png)
- Implemented in: [ObjectiveDecomposition.tsx](../../../dashboard/src/ObjectiveDecomposition.tsx)
- Covered by: [objective-decomposition.spec.ts](../../../dashboard/e2e/objective-decomposition.spec.ts)
- Decision needed: Approve scope-diff columns and the estimate line format.

### 11. Acceptance pending

- Route: `/?mode=live&objective=<id>&tab=structure#objectives`
- Source: Live (intercepted)
- State: Merged delivery, evidence box, attestation checkbox, Accept disabled
- Images: [desktop](11-acceptance-pending-live-1672.png) · [mobile](11-acceptance-pending-live-390.png)
- Implemented in: [ObjectiveAcceptance.tsx](../../../dashboard/src/ObjectiveAcceptance.tsx), [ObjectiveStructure.tsx](../../../dashboard/src/ObjectiveStructure.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts), [acceptance-check.spec.ts](../../../dashboard/e2e/acceptance-check.spec.ts)
- Decision needed: Approve the acceptance form.

### 12. Accepted

- Route: same as 11
- Source: Live (intercepted)
- State: Accepted by a person with basis and evidence
- Images: [desktop](12-accepted-live-1672.png) · [mobile](12-accepted-live-390.png)
- Implemented in: [ObjectiveAcceptance.tsx](../../../dashboard/src/ObjectiveAcceptance.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts)
- Decision needed: Approve the accepted summary line.

### 13. Acceptance evidence / delivery report

- Route: `/?mode=live&objective=<id>&tab=plan#objectives` → View delivery report
- Source: Live (intercepted)
- State: Completed WorkGraph, PR, evidenced criterion, measurements
- Images: [desktop](13-delivery-evidence-live-1672.png) · [mobile](13-delivery-evidence-live-390.png)
- Implemented in: [ObjectiveDeliveryReport.tsx](../../../dashboard/src/ObjectiveDeliveryReport.tsx), [ObjectiveDelivery.tsx](../../../dashboard/src/ObjectiveDelivery.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts), [objective-delivery.spec.ts](../../../dashboard/e2e/objective-delivery.spec.ts)
- Decision needed: Approve the report sections and their order.

### 14. WorkGraph detail

- Route: `/?mode=mock&objective=OBJ-1510&tab=plan#objectives` (390: Decisions section)
- Source: Mock
- State: Blocked graph waiting for a person decision; units below
- Images: [desktop](14-workgraph-decision-mock-1672.png) · [mobile](14-workgraph-decision-mock-390.png)
- Implemented in: [WorkGraphView.tsx](../../../dashboard/src/WorkGraphView.tsx), [ObjectivePlanPanel.tsx](../../../dashboard/src/ObjectivePlanPanel.tsx)
- Covered by: [objective-v2-states.spec.ts](../../../dashboard/e2e/objective-v2-states.spec.ts), [orchestration.spec.ts](../../../dashboard/e2e/orchestration.spec.ts)
- Decision needed: Approve the WorkGraph layout and the mobile section tabs.

### 15. Access denied

- Route: `/?mode=live#objectives` (objectives → 403)
- Source: Live (intercepted)
- State: Forbidden message without Retry
- Images: [desktop](15-access-denied-live-1672.png) · [mobile](15-access-denied-live-390.png)
- Implemented in: [objectives.tsx](../../../dashboard/src/objectives.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts)
- Decision needed: Approve the denied wording.

### 16. Loading (objectives)

- Route: `/?mode=live#objectives` → Tree, request held
- Source: Live (intercepted)
- State: Loading text and placeholder KPIs
- Images: [desktop](16-objectives-loading-live-1672.png) · [mobile](16-objectives-loading-live-390.png)
- Implemented in: [objectives.tsx](../../../dashboard/src/objectives.tsx), [ObjectiveTree.tsx](../../../dashboard/src/ObjectiveTree.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts)
- Decision needed: Accept text loading (no skeleton)?

### 17. Empty (objectives)

- Route: `/?mode=live#objectives` → Tree, `[]`
- Source: Live (intercepted)
- State: No objectives
- Images: [desktop](17-objectives-empty-live-1672.png) · [mobile](17-objectives-empty-live-390.png)
- Implemented in: [objectives.tsx](../../../dashboard/src/objectives.tsx), [ObjectiveTree.tsx](../../../dashboard/src/ObjectiveTree.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts)
- Decision needed: Approve the empty wording.

### 18. Loading (stories)

- Route: `/?mode=live&product=<id>#workspace` → Stories, request held
- Source: Live (intercepted)
- State: Loading stories
- Images: [desktop](18-stories-loading-live-1672.png) · [mobile](18-stories-loading-live-390.png)
- Implemented in: [WorkspaceStories.tsx](../../../dashboard/src/WorkspaceStories.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts)
- Decision needed: Accept text loading?

### 19. Error (stories)

- Route: same as 18, stories → 500
- Source: Live (intercepted)
- State: Could not load stories + Retry
- Images: [desktop](19-stories-error-live-1672.png) · [mobile](19-stories-error-live-390.png)
- Implemented in: [WorkspaceStories.tsx](../../../dashboard/src/WorkspaceStories.tsx)
- Covered by: [objective-v2-live-states.spec.ts](../../../dashboard/e2e/objective-v2-live-states.spec.ts)
- Decision needed: Approve error presentation.

### 20. Empty (stories)

- Route: same as 18, stories → `[]`
- Source: Live (intercepted)
- State: No stories, no confirmed requirements
- Images: [desktop](20-stories-empty-live-1672.png) · [mobile](20-stories-empty-live-390.png)
- Implemented in: [WorkspaceStories.tsx](../../../dashboard/src/WorkspaceStories.tsx), [RequirementCoverage.tsx](../../../dashboard/src/RequirementCoverage.tsx)
- Covered by: [workspace-stories.spec.ts](../../../dashboard/e2e/workspace-stories.spec.ts)
- Decision needed: Approve empty wording.

## Findings from reviewing every capture

Visual defects noticed while reading each image. None are fixed in this package.

1. **02 requirements**: a `conflicting` requirement shows only the new AI wording; the confirmed revision still in
   force is not visible on the card, and the history list shows status and author but not each revision's statement.
2. **02/04 requirements**: the `proposed` status badge has almost no background and reads as plain text.
3. **04 and 09 decision waits**: while a pass waits for a person, the run button reads "Agent pass running…",
   although no agent is running.
4. **04, 09 badges**: pass status renders as the raw enum `WAITING_FOR_DECISION`.
5. **04 discovery**: the empty proposals section shows two stacked empty notes ("No proposals yet…" and "Confirm a
   requirement before…").
6. **03 proposals**: the disabled Merge / Split controls look identical to enabled ones apart from grey text; the
   mobile action row wraps the Merge button onto its own line.
7. **05 Structure (390)**: child chips truncate to "TA…" and "Engineering objecti…".
8. **05/07 Mock Structure**: every Mock objective shows the GitHub conflict illustration even though it says "Not
   linked", which reads as a real conflict.
9. **08, 11, 12 Structure (Live)**: "Run AI acceptance check", "Import GitHub issues…" and "Refresh" render as bare
   bold text rather than buttons; "Run AI acceptance check" is still offered after the item is accepted (12).
10. **08 desktop**: the Structure panel's fixed height clips the "Import GitHub issues" row at the bottom edge; 13
    (delivery report) is likewise cut by the panel height and needs inner scrolling.
11. **11 acceptance (1672)**: the evidence input is narrow and its placeholder is truncated ("What did you verify, anc");
    the disabled Accept button is low contrast.
12. **09/10 decomposition dialog (1672)**: the three run selects truncate their placeholders and their labels wrap to
    two lines unevenly.
13. **10 decomposition**: "Approve 1 selected Tasks" does not singularise.
14. **14 WorkGraph (1672)**: "Cancel work" is very low contrast.
15. **15 access denied / 16 loading**: the detail panel still offers "Create objective" and "create the first
    objective for this workspace" while access is denied or objectives are still loading.
16. **19 stories error**: "Could not load stories." uses the normal note colour, not the error colour used by the
    objectives alerts.
17. **18–20 (390)**: the Delivery Metrics card truncates "Observed feature PR li…".
18. **01, 18, 19 (1672)**: a large empty area sits beside the product list before the Stories card.
19. **Live fixtures**: the objective ID chip shows `DDDDDDDD` because the fixtures use a repeated-letter ID; this is
    a fixture artefact, not a product defect.

## Reproducing

The captures were made with a scratch Playwright script outside the repository (no new spec was added because the
images are review material, not baselines). To reproduce: build and serve the dashboard with
`ZENCHRON_DASHBOARD_PORT=4199 sh ./test-server.sh` in `dashboard/`, then open each route above at both viewports
with the same intercepted responses as `dashboard/e2e/objective-v2-live-states.spec.ts`.
