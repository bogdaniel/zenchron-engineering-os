# Reviewer stage recovery

WorkGraph review units keep independent reviewer identity and candidate binding. A failed invocation or malformed
review result is not an independent rejection. Nor is a reviewer that cannot inspect the candidate (unreadable
workspace, truncated diff, checks that cannot run): it reports `{"review":{"verdict":"unable","reason":"..."}}`,
which becomes neither a verdict nor a finding against producers (#794) and is recovered like a protocol failure; the
unit failure then names the reason. Agent sandboxes deny loopback listeners deliberately, so the reviewer
contract says a test failing only with "bind/listen ... operation not permitted" is the reviewer's environment: it
reports `unable` with that reason, never `block`. The control plane does not reclassify reviews from their text; any
`block` stays a block. Producers are told such tests run in the worker's verification and must never be rewritten,
skipped or weakened to avoid a listener. The one retry of a refused verdict carries the refusal reason in its
context, marked as untrusted text (#106); later review runs do not repeat it. For a timeout, provider exit, or invalid/missing result, the control
plane may queue one additional stage run using the same frozen assignment and candidate, within the existing run cap.
The run record marks that recovery durably so reconciliation after a crash cannot duplicate it. A second failure,
non-recoverable termination, stale candidate, or exhausted run cap leaves a truthful unit failure and no verdict.

## Feature diagram

```mermaid
flowchart TD
    Finished[Finished reviewer run] --> Admission[WorkGraph admission]
    Admission -->|valid verdict on exact candidate| Verdict[Record accept or block]
    Admission -->|"eligible invocation / protocol failure,<br/>or verdict unable with a reason"| Limit{Recovery unused and run budget remains?}
    Limit -->|yes| Record[Persist recovery marker with same assigned reviewer]
    Record --> Reconcile[Existing WorkGraph frontier]
    Reconcile --> Retry[Queue one review run against same candidate]
    Record -->|"refused verdict: reason in the retry's context"| Retry
    Retry --> Admission
    Limit -->|no| Failure[Persist failure reason; no verdict]
    Admission -->|stale candidate or ineligible failure| Failure
    RunStore[(Existing durable agent run store)] --> Record
    Graph[(Existing durable WorkGraph)] --> Admission
```

## Verification

`go test ./cmd/zenchron -run 'TestReviewerInvocationRecoveryKeepsAssignmentCandidateAndSurvivesRestart|TestReviewerRecoveryExhaustionReportsFailureWithoutInventingVerdict|TestReviewerProtocolFailureGetsOnlyOneRecovery|TestRefusalNoteIsNotRepeatedAfterAnAdmittedVerdict' -count=1`
checks same-assignment candidate binding, restart durability, and the single-retry bound for invocation and protocol
failures.
`go test ./cmd/zenchron -run 'TestReviewerUnableToInspectFailsItsOwnUnitNotTheProducer|TestUnableReviewNeedsAReasonAndNoFindings' -count=1`
checks that an `unable` review is retried once, then fails only the review unit, and never files a finding.
`go test ./cmd/zenchron -run 'TestContractsSendSandboxListenerRefusalsToUnable|TestReviewBlockMentioningABindErrorStaysABlock' -count=1`
checks that the contracts carry the listener guidance and that a block mentioning a bind error still reaches producers.
