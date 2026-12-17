# Finding obligations

A blocking WorkGraph finding stays an obligation until a Chronwarden decision clears it on the exact integrated candidate
(#1025, #1087). Zenchron owns the obligation's persistence, its lineage across recoveries, and the publication gate;
Chronwarden owns the clearance. A person's passed finding evidence no longer clears an obligation, and with no verified
decision every obligation stays open. The obligation is derived from the graph's persisted messages, so it survives
restarts, every new head and recoveries. Remediation keeps using the WorkGraph's one loop and its existing attempt limits.

## Feature diagram

```mermaid
flowchart LR
  Reviewer[Review unit] -->|finding message| Messages[(WorkGraph messages)]
  Operator["Person: POST /api/v1/work-graphs/{id}/findings"] -->|finding| Messages
  GitHub[GitHub change request: webhook or sync-reviews] -->|finding| Messages
  Messages -->|frontier requeue within maxAgentRunAttempts| Producer[Producer run]
  Producer -->|handoff, new head| Integrate[Integrate run]
  Person[Person] -->|"POST /api/v1/agent-runs/{id}/evidence kind finding (recorded, clears nothing)"| Evidence[(integrate run evidence)]
  Messages -->|"obligationReview: origins, carried lineages, claims"| Review[chronwarden.Review]
  Runs[("run store: frozen expectations and admitted execution receipts")] -->|"executionBindings: checks bound per carried lineage"| Review
  Review -->|"bindCarriedChecks: one host-gate record and claim per bound check"| Review
  Runs -->|"admitted receipt for this candidate, lineage, check and oracle"| Validate{{"receiptValidator: injected seam, no production binary"}}
  Validate -->|"disproven: host-gate finding + passed execution; confirmed: failed execution"| Review
  Frame["chronwardenFrame per candidate: supplied by the caller, not assembled in production"] --> Review
  Review -->|"decideDueObligations, before the store lock: reconcileAll, publish, delegated merge"| Decider{{"obligationDecider: injected seam, no production binary"}}
  Decider -->|"accepted: cleared-obligation records, blocking, contradictions"| Verdict[("graph.obligation verdict, persisted with the graph")]
  Decider -.->|"nil, error, refused: reason keeps the candidate blocked"| Verdict
  Verdict --> Gate{findingObligationProblem}
  Messages -->|lineages| Gate
  Gate -->|open| Blocked[integrate unit blocked, reason names lineages]
  Blocked -->|"Person: POST /api/v1/work-graphs/{id}/findings on the blocked candidate"| Messages
  Gate -->|clear| Publish["publicationBindingLocked: authorize, publish, delegated merge"]
  Messages -->|"carriedFindings with lineage (approve recovery: person only)"| Successor[Recovery WorkGraph]
```

## Behavior

- **What is an obligation.** A finding raised by a review unit (`review-role`), by a person through
  `POST /api/v1/work-graphs/{id}/findings` (#712, `person-raised`), or by a GitHub reviewer (#272, #986,
  `external-reviewer`), including one held by #731 and a GitHub inline comment later withdrawn. A finding carried from a
  recovered graph is an obligation with origin `carried-lineage`. Zenchron's own verification, protocol and
  merge-conflict findings are not obligations: they are origins of their own (`verification-failure`,
  `protocol-failure`, `merge-conflict`) and the gates that raised them run again on every candidate.
- **Lineage.** A finding's lineage is its message id. A recovery copies the finding with `lineage` set to the original
  id, so one identity survives recoveries.
- **Mapping to Chronwarden (`work_graph_chronwarden.go`).** A finding raised on the integrated candidate is a new
  finding and is claimed on it. A finding raised on an earlier candidate is carried, because Chronwarden clears only
  carried ids. Each origin is claimed on its own commit and carries its output digest, or its message id.
  Agent-run output is never evidence: Executions, proofs and observations come only from admitted independent-execution
  receipts (#1023, `work_graph_receipts.go`), and nothing else.
- **Receipt-backed clearance (#1023).** A carried lineage is bound to every protected check the host holds for it, from
  its frozen or pending expectations. Each bound check gets one carried record naming it and one claim on the candidate,
  so a lineage clears only when every one of its checks is disproven. For each bound check, exactly one admitted receipt
  for this candidate, lineage, check and frozen oracle digest is sent to Chronwarden's `review receipt` through the
  injected validator. Only an accepted `disproven` answer adds a host-gate disproof and a passed execution; an accepted
  `confirmed` answer adds a failed execution; `not-tested`, a rejected or unadmitted receipt, a receipt for another commit,
  lineage, check or oracle, two receipts for one check, a non-protected executor, or a validator error adds nothing. A
  validator error withholds the verdict with its reason. A finding raised on the candidate never takes receipt evidence.
  With no validator (production today), no receipt clears anything.
- **Clearance.** Only an accepted decision clears, and only the carried lineages named by its `cleared-obligation`
  records. Blocking and contradicted lineages stay open, even when also cleared. A decision is held for one candidate and
  for the exact set of obligation lineages it was asked about; an obligation raised later makes it stale, so every
  obligation stays open until a new decision.
- **No verified decision.** With no decider configured, a refused or failed decision, or a review frame missing a fact
  (the frame names which), every candidate with an obligation stays blocked, and its reason says
  `no verified Chronwarden decision covers <candidate>`.
- **Store lock.** The decider never runs under the store lock. The review is snapshotted under the lock, the decision
  is asked outside it, and the verdict is stored only if the graph still integrates the same candidate; otherwise the
  call refuses (`errObligationCandidateChanged`) and the next pass asks again.
- **Recording evidence.** `POST /api/v1/agent-runs/{id}/evidence` with `kind: "finding"`, `result`, `summary`, `commit_sha`
  and `findings` is still validated and recorded: it is refused with 400 without findings, with regression obligations, or
  when another kind cites findings; with 403 from a delivery delegate (#198); with 409 unless the run is its graph's
  current integrate run, every lineage is an obligation of that graph and the commit is the run's current candidate.
  It clears nothing.
- **Gate.** While an obligation is open, the integrate unit is `blocked` with a reason naming up to ten lineages, the graph
  is `blocked`, no publication authorization is asked for or accepted (409), no publication pass runs, and the delegated
  merge check refuses with the same text. This applies also when GitHub publication is not configured.
- **Bounds and escalation.** Remediation passes stay within the producer run's attempts and the review and integrate
  units' runs. When they run out, the unit fails and the graph fails as before. A person returns a blocked candidate
  with `POST /api/v1/work-graphs/{id}/findings`, which accepts a graph blocked exactly by its open finding obligations as
  well as an active one. A recovery plan carries every obligation: one still owed a pass keeps its producer recipients;
  one already answered, withdrawn or held is carried without recipients. A delegate may not approve a recovery whose
  recovered graph has obligations open on its last integrated candidate (403).
- **Intentional behaviour change (#1087).** A person's passed finding evidence no longer clears an obligation. Before
  this change, a graph whose obligations a person had evidenced could publish; now it stays blocked until a Chronwarden
  decision clears them, and with no decider configured no obligation-bearing candidate publishes.
- **Compatibility.** `lineage` on messages and `findings` on evidence are additive fields without a state version bump. The
  verdict (`obligation` on the graph) is persisted with it, bound to its candidate and the lineages it was asked about, so a
  restart neither clears an obligation nor forgets a decision; a stale verdict keeps every obligation open. A binary from before
  #1025 refuses state, archived graphs or archived runs that contain them, so a rollback needs the pre-upgrade state
  files.

## Verification

```sh
go test ./cmd/zenchron -run 'TestObligationReview|TestDecisionIsAskedWithoutTheStoreLock|TestObligationsWithoutADecider|TestVerdictClears|TestDecisionClearsOnlyTheNamed|TestFindingEvidenceDoesNotClear|TestNextHeadNeedsItsOwnDecision|TestDelegatedMergeNamesOpenFindingObligations|TestZenchronFindingsAreNotObligations|TestRecoveryCarriesAnsweredButUnevidencedObligations|TestExhaustedRemediationFailsAndKeepsTheObligation|TestHeldAndWithdrawnFindingsRemainObligations|TestFailedFindingEvidenceStillLetsAPersonReturnTheCandidate|TestABlockedGraphAwaitingADecisionRefusesAnOperatorFinding|TestDelegateMayApproveARecoveryWhoseObligationsWereResolved' -count=1
CHRONWARDEN_BIN=/absolute/path/to/chronwarden CHRONWARDEN_PRODUCT_TREE=<tree> go test -tags chronwarden_integration ./cmd/zenchron -run 'TestRealChronwardenAdmitsEveryObligationOrigin|TestRealChronwardenClearsACarried' -count=1 -v
go test ./cmd/zenchron -run 'TestDisproving|TestEveryBoundCheck|TestFailedRun|TestNotTestedReceipt|TestReceiptsForAnother|TestUnadmittedOr|TestValidatorError|TestFindingRaisedOnTheCandidate|TestExecutionBindings' -count=1
```

## Outstanding

- **Production decider and receipt validator (#1087, #1023).** No pinned, verified Chronwarden binary is opened from
  configuration, and no production `obligationDecider`, `receiptValidator` or `frameForCandidate` is assembled from
  compiled policy, roles, identities and the host's observed repository readings. The seams are injected and nil in
  production, so obligation-bearing candidates stay blocked and no receipt clears until they are wired. Decisions are
  computed on the reconcile pass and on publish and delegated-merge requests.
- **Disproof attribution (#1023).** A host-run disproof is attributed to the `specialist` role, and the decision needs a
  reviewer identity for that role. No production identity for a host-run disproof exists; the tests supply one.
- **Single-check binding (#1023).** A carried lineage is bound only to the checks the host has expectations for. A check
  that no expectation names cannot be bound, so the host must freeze every check a finding needs before it is cleared.
- **Assumption contract (#1085).** External assumptions are not yet mapped to `external-assumption` origins.
- **Operator-raised findings role.** Every obligation is raised under the generic `specialist` role, because review units
  and person-raised findings carry no protocol role. ponytail: upgrade once policy compilation (#1053/#1096) names one
  per unit.
- **Withdrawn state and supersession audit.** A withdrawn GitHub comment still binds the candidate until a decision
  clears it; supersession of finding evidence is not audited against the decision.
- Which protected check may stand in for a person's observation (machine evidence from #1020/#1023) is an owner decision.
- Contradicting `passed` and `failed` finding records keep no meaning in clearance any more; the Go contradiction
  detection (#731/#785) still escalates to a person and is outstanding for migration.
- Duplicate and complementary findings are not reconciled (#1041): a re-raised defect is a new lineage to cite.
- Repetitive futile repairs are not detected before the attempt bound; CI failure classification is #1042.
- Carried obligations count toward the successor's 400-message limit.
- Regression obligations (`regression_obligations.go`) are a separate feature and still clear by evidence in Go; this
  change does not touch them.
