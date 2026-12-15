# Finding evidence classes

Every WorkGraph finding in the delivery report carries an evidence class: what Zenchron's own records establish about
the finding's claim on an exact commit (#1022, #1003 §19). The class is derived by the control plane from records that
already exist: WorkGraph messages, the integrate run's finding evidence (#1025) and the worker's per-attempt receipts.
It is never read from a model, which cannot submit one, and nothing new is stored. The class is reported apart from
the finding's severity (the claimant's label) and from blocking (an open #1025 obligation). A review run that produced
no admissible verdict reports its outcome instead of a verdict, so a provider or protocol failure never reads as a
block or an approval. The classes are shown in the existing delivery report panel.

## Feature diagram

```mermaid
flowchart LR
  Worker[Worker] -->|"AgentRunResult: commit, termination reason, verification environment"| Runs[(agent runs, attempt log)]
  Reviewer[Review unit] -->|typed review result| Admit["admit / admitReview / admitIntegration"]
  Runs --> Admit -->|finding and state-update messages| Messages[(WorkGraph messages)]
  Person[Person] -->|"POST /api/v1/agent-runs/{id}/evidence kind finding"| Evidence[(integrate run evidence)]
  Messages --> Derive{"findingEvidence: receiptClass, subjectClasses"}
  Evidence --> Derive
  Runs --> Derive
  Runs --> Outcome{reviewOutcome}
  Messages --> Outcome
  Messages --> Gate["obligationsOpenAtLastCandidate (blocking)"]
  Evidence --> Gate
  Derive -->|"GET /api/v1/work-graphs/{id}/report finding_evidence, criteria evidence_class"| Panel[ObjectiveDeliveryReport]
  Outcome -->|"units[].executions[].review_outcome"| Panel
  Gate -->|blocking| Panel
```

## Behavior

- **Classes.** `CONFIRMED`, `DISPROVEN`, `NO_COUNTEREXAMPLE_FOUND`, `UNVERIFIED` and `NOT_TESTED` are derived.
  `PROVEN` and `EXTERNAL_ASSUMPTION` are defined by #1003 §19 but no existing record derives them (see Outstanding).
- **Finding obligations** (review, operator, GitHub and carried findings). The subject is the integrated candidate, or
  the finding's own commit before one exists. On the subject, effective failed `finding` evidence citing the
  finding's lineage makes it `CONFIRMED`; effective passed evidence with no failed evidence makes it `DISPROVEN` on the
  commit the finding named and `NO_COUNTEREXAMPLE_FOUND` on a later one; no evidence leaves it `UNVERIFIED`. Both
  rest on a person's observation, since only a person may record finding evidence (#1025); `basis` names who.
  `history` keeps the class on every commit evidence names, so a confirmation is not lost when the head moves on.
- **Blocking** is exactly the #1025 gate: the lineage is open on the last integrated candidate. A finding's severity
  never changes its class or blocking.
- **Zenchron's verification finding** is `CONFIRMED` only by the receipt of the attempt that raised it: its run exists,
  belongs to this graph and repository, its attempt log has that attempt, the attempt stopped on verification with the
  commit the finding names, the finding records the output digest, and, under a host or VM verification policy, the
  attempt's reported environment is the required one. A later attempt of the same run does not change this.
- **The integration's merge-conflict finding** is `CONFIRMED` when its attempt is bound the same way and stopped on a
  merge conflict.
- **A missing admissible result** ("The attempt ended without an admissible result") is a protocol failure, not a
  defect: `NOT_TESTED` with origin `protocol_failure` when its attempt is bound.
- **Fail closed.** A receipt that is missing, belongs to another graph or repository, names another attempt, commit or
  environment, or stopped for another reason leaves the finding `UNVERIFIED` with a `basis` starting
  `receipt not bound`. A finding no receipt explains (a producer's upstream conflict, any other Zenchron finding) is
  `UNVERIFIED`. Missing or unbound records only ever lower a class.
- **Review outcome.** Each review execution reports `review_outcome`, in admission's order: `cancelled`,
  `provider_failure` (a recoverable provider termination), `run_failure`, `modified_subject`, `stale_subject` (the
  review was discarded for a candidate no longer current), `protocol_failure` (malformed, missing or foreign result),
  or the verdict `unable`, `block` or `accept`. `review_verdict` is set only for those three; before #1022 it showed a
  verdict from the result of a failed, modified or stale run. No failure adds a finding or review evidence.
- **Criterion evidence** (#707) gets `evidence_class` by what was executed against the criterion: a recorded browser
  check `CONFIRMED` (failed) or `NO_COUNTEREXAMPLE_FOUND` (passed), superseded or withdrawn `NOT_TESTED`; Zenchron's
  verification `NOT_TESTED`, because no verify command is linked to a criterion; a provider's report and a reviewer's
  verdict `UNVERIFIED`. The criterion status is unchanged, so "evidenced" next to "unverified" or "not tested" is intended:
  #707 policy accepts an independent review or Zenchron's passed verification of the commit as evidence for its status,
  while the class records that no executed check of the criterion itself stands behind it. Regression evidence
  (#734) is classed the same way.
- **Independence.** A review by the agent profile of a run that produced the reviewed commit (#907) is reported with
  kind `same_profile_review` and its verdict unchanged as `result`. It never counts as independent evidence for the
  producer's criteria, but its `block` still fails the criterion. The producer side is the run whose commit is the
  reviewed one, not the unit's latest run.
- **Counts.** `measurements.findings` still counts every finding message, protocol failures included; `finding_evidence`
  lists the same messages with their class.
- **Compatibility.** All report fields are additive and derived; there is no state change, so a rollback is a binary
  rollback. Archived graphs whose run records are pruned derive `UNVERIFIED` for Zenchron's findings.

## Verification

```sh
go test ./cmd/zenchron -run 'TestReviewFindingIsUnverifiedAndBlockingWhateverItsSeverity|TestFindingEvidenceClassFollowsAPersonsRecordOnTheExactHead|TestZenchronFindingsAreConfirmedByTheWorkersReceipt|TestUnboundReceiptNeverConfirms|TestMissingResultFindingIsAProtocolFailureNotADefect|TestReviewOutcomeSeparatesFailuresFromABlock|TestCriterionEvidenceClassesClaimOnlyWhatWasExecuted|TestReviewByTheProducersProfileIsNotIndependentEvidence|TestReviewIndependenceFollowsTheRunThatProducedTheCommit|TestPassedFindingEvidenceNeverOutweighsFailedOnTheSameCommit|TestReviewerCannotSupplyAnEvidenceClass' -count=1
cd dashboard && ZENCHRON_E2E_DASHBOARD_PORT=4199 npm run test:e2e -- e2e/objective-v2-live-states.spec.ts --grep 'finding evidence'
```

## Outstanding

- `PROVEN`: no record is a checkable static proof yet (#1020, #1023).
- `EXTERNAL_ASSUMPTION`: external assumptions arrive with #1085. Whether a model-labelled assumption may carry this
  class, or stays `UNVERIFIED` with a separate assumption facet, is an owner decision; the class is not derived until
  then.
- Structured `invariant`, `trigger`, `expected`/`actual`, `impact` and `artifact` fields on findings change the
  reviewer result contract (#228); the owner decides whether they land here or with #1037's portable schema. D01 stays
  partial until then.
- Whether machine evidence may stand in for a person's finding evidence (#1020, #1023), multi-reviewer reconciliation
  (#1041), artifact lineage (#1040) and independence dimensions beyond the agent profile (#907 policy) are owned
  elsewhere.
- The class is not shown in the WorkGraph message list, which renders raw graph messages.
