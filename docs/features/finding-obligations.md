# Finding obligations

A blocking WorkGraph finding stays an obligation until a person records evidence, on the exact integrated candidate,
that it is resolved (#1025). An accepting re-review, a producer's handoff, a missing repeat of the finding or a closed
comment never resolves it. The obligation is derived from the graph's persisted messages and the integrate run's
evidence, so it survives restarts, every new head and recoveries. Remediation keeps using the WorkGraph's one loop and
its existing attempt limits; there is no second store or loop.

## Feature diagram

```mermaid
flowchart LR
  Reviewer[Review unit] -->|finding message| Messages[(WorkGraph messages)]
  Operator["Person: POST /api/v1/work-graphs/{id}/findings"] -->|finding| Messages
  GitHub[GitHub change request: webhook or sync-reviews] -->|finding| Messages
  Messages -->|frontier requeue within maxAgentRunAttempts| Producer[Producer run]
  Producer -->|handoff, new head| Integrate[Integrate run]
  Person[Person] -->|"POST /api/v1/agent-runs/{id}/evidence kind finding, findings, exact commit_sha"| Evidence[(integrate run evidence)]
  Delegate[Delivery delegate] -.->|"same request: 403"| Evidence
  Messages -->|openObligations| Gate{findingObligationProblem}
  Evidence --> Gate
  Gate -->|open| Blocked[integrate unit blocked, reason names lineages]
  Blocked -->|"Person: POST /api/v1/work-graphs/{id}/findings on the blocked candidate"| Messages
  Gate -->|clear| Publish["publicationBindingLocked: authorize, publish, delegated merge"]
  Messages -->|"carriedFindings with lineage (approve recovery: person only)"| Successor[Recovery WorkGraph]
```

## Behavior

- **What is an obligation.** Every finding raised by a review unit, by a person through
  `POST /api/v1/work-graphs/{id}/findings` (#712), or by a GitHub reviewer (#272, #986), including one held by #731
  (sent to nobody until a person decides) and a GitHub inline comment that was later withdrawn. Zenchron's own
  verification and merge-conflict findings are not: the gates that raised them run again on every candidate.
- **Lineage.** A finding's lineage is its message id. A recovery copies the finding with `lineage` set to the original
  id, so evidence cites one identity across recoveries.
- **Resolution.** A lineage is resolved for a candidate only by an effective (not superseded, not withdrawn) `passed`
  record of kind `finding` on the graph's current integrate run, with `commit_sha` equal to that candidate and the
  lineage in `findings`, and no effective `failed` finding record citing it there. Evidence for one head is no proof
  for the next: every new head needs its own record, which may cite up to 200 lineages.
- **Recording evidence.** `POST /api/v1/agent-runs/{id}/evidence` with `kind: "finding"`, `result`, `summary`
  (the observed outcome), `commit_sha` and `findings`. It is refused with 400 without findings, with regression
  obligations, or when another kind cites findings; with 403 from a delivery delegate (#198: no agent resolves a
  finding); with 409 unless the run is its graph's current integrate run, every lineage is an obligation of that graph
  and the commit is the run's current candidate. Corrections follow #733 and must cite the same set.
- **Evidence class.** The delivery report classes each obligation from this evidence, apart from its severity and
  blocking: see [Finding evidence classes](finding-evidence-classes.md) (#1022).
- **Gate.** While an obligation is open, the integrate unit is `blocked` with a reason naming up to ten lineages, the
  graph is `blocked`, no publication authorization is asked for or accepted (409), no publication pass runs, and the
  delegated merge check refuses with the same text. This applies also when GitHub publication is not configured, so a
  local candidate is not reported complete.
- **Bounds and escalation.** Remediation passes stay within the producer run's attempts and the review and integrate
  units' runs. When they run out, the unit fails and the graph fails as before. A `failed` finding record keeps the
  obligation open but starts no pass by itself: the person returns the candidate with
  `POST /api/v1/work-graphs/{id}/findings`, which accepts a graph blocked exactly by its open finding obligations as
  well as an active one (a graph blocked for any other reason is still refused with 409). A recovery plan carries every
  obligation: one still owed a pass keeps its producer recipients; one already answered, withdrawn or held is carried
  without recipients, so a reused (`from_run`) candidate is not sent back. A delegate may not approve a recovery
  whose recovered graph has obligations still open on its last integrated candidate (all of them when it has no
  integration run) (403): spending a fresh attempt budget on them is a person's decision. Obligations a person
  resolved there do not stop a delegate's recovery.
- **Compatibility.** `lineage` on messages and `findings` on evidence are additive fields without a state version
  bump. A binary from before #1025 refuses state, archived graphs or archived runs that contain them, so a rollback
  needs the pre-upgrade state files. A candidate published before the upgrade keeps its `completed` state; its
  delegated merge needs finding evidence like any other.
- **In-flight graphs on upgrade.** Every unpublished graph that ever had a review, operator or GitHub finding moves, at
  its next reconciliation, from `awaiting_publication` (or `completed` with a local candidate) to `blocked`, and a
  delegate can no longer authorize its publication until a person records passed finding evidence through the API;
  the dashboard has no control for it yet (#1029). Operators should expect this before deploying over running state.

## Verification

```sh
go test ./cmd/zenchron -run 'TestOmittedFindingStillBlocksPublicationOfTheNewHead|TestFindingEvidenceOnTheExactCandidateClearsTheObligation|TestNextHeadNeedsItsOwnFindingEvidence|TestDelegatedMergeNamesOpenFindingObligations|TestZenchronFindingsAreNotObligations|TestRecoveryCarriesAnsweredButUnevidencedObligations|TestExhaustedRemediationFailsAndKeepsTheObligation|TestHeldAndWithdrawnFindingsRemainObligations|TestFailedFindingEvidenceStillLetsAPersonReturnTheCandidate|TestABlockedGraphAwaitingADecisionRefusesAnOperatorFinding|TestDelegateMayApproveARecoveryWhoseObligationsWereResolved' -count=1
cd dashboard && ZENCHRON_E2E_DASHBOARD_PORT=4199 npm run test:e2e -- e2e/orchestration.spec.ts --grep 'an objective plan approved in the dashboard runs through decision'
```

## Outstanding

- Which protected check may stand in for a person's observation (machine evidence from #1020/#1023), and whether a
  delivery delegate may resolve agent-reviewer findings, are owner decisions; until then only a person resolves.
  Finding evidence is therefore not yet bound to a protected check (check id, run or output digest), which the owner
  decision of 2026-12-14 requires for carried obligations.
- Contradicting `passed` and `failed` finding records on one candidate keep the obligation open but raise no
  decision request; a person settles it by superseding one record (#733). Escalation through the #731 decision path
  is outstanding.
- Duplicate and complementary findings are not reconciled (#1041): a re-raised defect is a new lineage to cite.
- Repetitive futile repairs are not detected before the attempt bound; CI failure classification is #1042.
- A change request on an archived graph's pull request is recorded but becomes no obligation; a recovery that renames
  or removes a finding's producer is refused rather than mapped.
- Carried obligations count toward the successor's 400-message limit.
