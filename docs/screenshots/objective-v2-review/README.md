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
- Decision: a conflicting or proposed revision is shown next to the confirmed revision in force (owner decision, #631).

### 03. Objective proposals

- Route: same as 02
- Source: Live (intercepted)
- State: Two open proposals (approve / reject / merge / split), one approved into an existing item. "Checkout payments"
  delivers a requirement with a conflicting revision pending, so its Approve is disabled with the reason shown.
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

Visual defects noticed while reading each image, and how each was resolved. The images above were recaptured after
the fixes.

1. **02 requirements**: a `conflicting` requirement shows only the new AI wording; the history lists status and author,
   not each revision's statement. **Fixed in fd6f03a5** (owner decision): the confirmed revision in force and the
   pending one are shown side by side with revision, wording, criteria and who confirmed or proposed them; the history
   quotes each revision and marks the one in force. 03 lists a pending revision as "not in force", and agent context
   uses the revision in force (f7868bbd).
2. **02/04 requirements**: the `proposed` status badge had almost no background. **Fixed in 61f72ed3** (blue tone).
3. **04 and 09 decision waits**: the run button read "Agent pass running…" while no agent ran. **Fixed in 3233be68**
   ("Waiting for your decision").
4. **04, 09 badges**: pass status rendered as the raw enum `WAITING_FOR_DECISION`. **Fixed in 3233be68**
   ("waiting for decision").
5. **04 discovery**: two stacked empty notes in the proposals section. **Fixed in ff079513** (only "Confirm a
   requirement…" shows until a requirement is confirmed).
6. **03 proposals**: disabled Merge / Split look like enabled ones apart from grey text; Merge wraps at 390.
   **Deliberate**: Mantine's standard disabled styling, used for every disabled control in the dashboard; the wrap
   keeps the row inside 390 px without horizontal scroll.
7. **05 Structure (390)**: child chips truncated to "TA…". **Fixed in b2b48fad** (the kind badge no longer shrinks;
   only the title ellipsises).
8. **05/07 Mock Structure**: the GitHub conflict illustration read as a real conflict. **Fixed in b2b48fad** (it now
   says "Mock illustration only, not a real conflict"). It stays on every Mock objective so the state can be
   reviewed from any sample.
9. **08, 11, 12 Structure (Live)**: "Run AI acceptance check", "Import GitHub issues…" and "Refresh" read as bold
   text, and the AI check was offered after acceptance. **Fixed in 2a820e76** (light buttons; the check is hidden
   once accepted).
10. **08 / 13 desktop**: the Structure card and the delivery report end at the panel edge. **Deliberate**: the desktop
    detail panel has a fixed height and both scroll inside it (`overflow-y: auto`); 13 and the
    `objective-structure-mock-1672` baseline show the scrolled content.
11. **11 acceptance (1672)**: the evidence input was narrow with a cut placeholder. **Fixed in 2a820e76** (the input
    grows). The disabled Accept button's low contrast is **deliberate** (standard disabled styling until evidence is
    entered).
12. **09/10 decomposition dialog (1672)**: the three selects and the button shared one row, cutting placeholders.
    **Fixed in 87ea5a2a** (two columns in the dialog).
13. **10 decomposition**: "Approve 1 selected Tasks" did not singularise. **Fixed in 3233be68**.
14. **14 WorkGraph (1672)**: "Cancel work" is low contrast. **Deliberate**: it is disabled in Mock (read-only) and
    uses the standard disabled styling.
15. **15 access denied / 16 loading**: the detail panel offered "Create objective" while access was denied or
    loading. **Fixed in 9020b470**.
16. **19 stories error**: "Could not load stories." used the note colour. **Fixed in 9020b470** (shared error colour).
17. **18–20 (390)**: the Delivery Metrics card truncates "Observed feature PR li…". **Fixed in 9819633d** (the caption
    wraps under the value).
18. **01, 18, 19 (1672)**: empty area beside the product list. **Fixed in 9819633d** (tabs without primary cards place
    their panel beside the product list).
19. **Live fixtures**: the ID chip shows `DDDDDDDD`. **Deliberate**: fixture artefact, not a product defect.
20. **11 acceptance (390)**: the evidence input was clipped in the narrow value column. **Fixed in 9819633d** (an
    autosizing evidence box on its own line).

## Owner review (#631) and per-image verification

The owner inspected ten images and approved the direction: Requirement revisions (02), Stories desktop (01),
decomposition batch approval (10), mobile WorkGraph (14), mobile access denied (15) and desktop delivery evidence (13)
were approved; mobile proposals (03), mobile GitHub conflict (08) and mobile acceptance (11) got the focused
corrections below, applied on `fix/631-mobile-usability`:

- **03 mobile proposals**: actions wrap with an 8 px gap and the Merge / Split selects take the full card width. A
  proposal whose requirement has a proposed or conflicting revision pending (or is no longer confirmed) cannot be
  approved: the server returns 409 naming the requirement and the card disables Approve and Approve into it with the
  reason. Recaptured: 03 desktop and mobile.
- **08 mobile GitHub conflict**: Keep GitHub version, Re-apply Zenchron version and Refresh are at least 44 px high,
  and Keep / Re-apply span the conflict block. Run AI acceptance check and Import GitHub issues… are 44 px too (at
  760 px and below). Recaptured: 08, 05, 07 and 11 mobile (the Mock conflict illustration uses the same buttons).
- **11 mobile acceptance**: the evidence box, the attestation and Accept span the Structure card. Recaptured: 11 mobile.

Every one of the 40 images was opened and checked after the recapture. "Owner" marks an image the owner approved
(02 and 10 were approved without naming a viewport, so both are also verified here); "Verified" marks one checked in
this change.

| Image | Reviewer | Result |
|---|---|---|
| 01 desktop | Owner | Approved |
| 01 mobile | Verified | OK: Mock notice, coverage row, no overflow |
| 02 desktop | Owner + verified | Approved; confirmed and conflicting wording side by side |
| 02 mobile | Owner + verified | Approved; blocks stack |
| 03 desktop | Verified | Recaptured: Approve for "Checkout payments" disabled with the reason; second proposal approvable |
| 03 mobile | Owner correction, verified | Fixed: full-width selects, 8 px gap, disabled Approve with reason. Merge and Split sit on their own lines under their selects (deliberate wrap) |
| 04 desktop | Verified | OK: decision options, "Waiting for your decision" |
| 04 mobile | Verified | OK: fields stack, no overflow |
| 05 desktop | Verified | OK: Mock conflict buttons disabled with Mock notice |
| 05 mobile | Verified | Fixed: 44 px conflict buttons spanning the conflict block; 44 px Import GitHub issues… |
| 06 desktop | Verified | OK: tree with kind badges and dependency note |
| 06 mobile | Verified | OK |
| 07 desktop | Verified | OK: binding history list |
| 07 mobile | Verified | Fixed: 44 px full-width conflict buttons; history wraps inside the card |
| 08 desktop | Verified | OK. Known: Structure scrolls inside the fixed detail panel (finding 10, deliberate) |
| 08 mobile | Owner correction, verified | Fixed: Keep, Re-apply, Refresh, Run AI acceptance check and Import GitHub issues… are 44 px; Keep and Re-apply span the conflict block |
| 09 desktop | Verified | OK |
| 09 mobile | Verified | OK |
| 10 desktop | Owner + verified | Approved |
| 10 mobile | Owner + verified | Approved; diff columns wrap |
| 11 desktop | Verified | OK: evidence box grows. Known: Structure scrolls in the panel (finding 10) |
| 11 mobile | Owner correction, verified | Fixed: evidence box, attestation and Accept span the card; Run AI acceptance check is 44 px |
| 12 desktop | Verified | OK: acceptance summary, no AI check after acceptance |
| 12 mobile | Verified | OK |
| 13 desktop | Owner | Approved |
| 13 mobile | Verified | OK: report sections stack, PR link wraps |
| 14 desktop | Verified | OK. Disabled "Cancel work" in Mock (finding 14, deliberate) |
| 14 mobile | Owner | Approved |
| 15 desktop | Verified | OK: error and hint in one line, no create action |
| 15 mobile | Owner | Approved |
| 16 desktop | Verified | OK: loading placeholders |
| 16 mobile | Verified | OK |
| 17 desktop | Verified | OK: empty filter message with Create objective |
| 17 mobile | Verified | OK |
| 18 desktop | Verified | OK: loading beside the product list |
| 18 mobile | Verified | OK: Delivery Metrics caption wraps |
| 19 desktop | Verified | OK: error colour and Retry |
| 19 mobile | Verified | OK |
| 20 desktop | Verified | OK: empty coverage and story list |
| 20 mobile | Verified | OK |

The recapture also showed small anti-aliasing differences in images this change does not touch; those were left as
they were, so only the six images named above changed.

## Reproducing

The captures were made with a scratch Playwright script outside the repository (no new spec was added because the
images are review material, not baselines). To reproduce: build and serve the dashboard with
`ZENCHRON_DASHBOARD_PORT=4199 sh ./test-server.sh` in `dashboard/`, then open each route above at both viewports
with the same intercepted responses as `dashboard/e2e/objective-v2-live-states.spec.ts`.
