# Objective v2 UI reference proposals (#631)

These are proposed reference designs for the screens added by the Objective v2 stack (#633–#645). They are captures of
the implemented Live screens, taken on the isolated control plane with a seeded e-commerce example, at the two review
sizes (1672×941 desktop, 390×844 mobile, full page on mobile). They are **proposals for owner approval**; no approved
mock exists for these screens. Mock mode does not show Stories and does not run agent passes.

| Screen | Desktop | Mobile | Notes |
|---|---|---|---|
| Product Workspace → Stories (coverage, conversation, requirements, proposals) | ![](stories-requirements-proposals-desktop.png) | ![](stories-requirements-proposals-mobile.png) | Live-only tab; coverage above the story list. |
| Objective detail → Structure card | ![](objective-structure-desktop.png) | ![](objective-structure-mobile.png) | Shown only for linked items so plain objectives keep the approved overview. |
| Objectives → Tree view | ![](objective-tree-desktop.png) | ![](objective-tree-mobile.png) | Live-only fourth view; Mock keeps three views. |
| Objective → Plan → Child delivery | ![](child-delivery-desktop.png) | ![](child-delivery-mobile.png) | Per-child state, evidence, cost and budget share. |
| Decompose into Tasks dialog | ![](decomposition-dialog-desktop.png) | ![](decomposition-dialog-mobile.png) | Read-only agent, product checkout, optional decomposition workflow. |

## Known design issues found while capturing (not yet fixed)

1. When the Structure card is shown, the six overview cards below it are compressed at 1672×941 and their text is
   clipped (Acceptance Criteria, Related PRs, Activity Feed). Proposal: move Structure into its own detail tab or let the
   overview scroll.
2. The "Run AI acceptance check" toggle renders at the default Mantine size, larger than the surrounding 10.5 px rows.
3. The Acceptance Criteria overview card still says "Unavailable" even when the item's approved requirements carry
   acceptance criteria; it should list them.
4. Stories exist only in Live; showing them in Mock would add a tab to the approved Mock frame and needs approval.

## Decisions requested

- Approve these screens as references, or mark changes.
- #618: confirm a dedicated mobile WorkGraph detail opened from the Objective Plan tab (reviewer's recommendation).
- Whether Stories should appear in Mock with fixture data.
