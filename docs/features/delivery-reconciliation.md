# Delivery reconciliation

A work item is marked delivered when Zenchron merges the pull request of a WorkGraph candidate that delivered its
current scope (#721) and the target branch's required checks passed on the exact merge commit
([post-merge verification](post-merge-verification.md), #1027). Nobody marks delivered work completed by hand, and delivery never implies the owner's business
acceptance, which stays a separate, person-only record.

## Feature diagram

```mermaid
flowchart LR
  Operator[Operator or delegate] -->|"POST /api/v1/projects/{id}/pull-requests/{number}/merge"| Merge[github_merge.go]
  Merge -->|gates: review, verification, exact-head CI, approval or delegation| GitHub[GitHub merge API]
  GitHub -->|merge commit| Record[recordGovernedMerge]
  Record -->|"merge_audit with post_merge pending"| Runs[(agent-runs.json)]
  Record --> Reconcile[reconcileDeliveries]
  Background[controlPlane.runBackground, every minute and at start] --> PM[reconcilePostMerge]
  PM -->|"GET required checks of the base branch, check runs and statuses of the merge commit"| GitHub
  PM -->|post_merge passed, failed or pending| Runs
  Background --> Reconcile
  Runs -->|"audits whose post_merge passed, or recorded before #1027"| Reconcile
  Graphs[(work-graphs.json: graph to objective, plan revision)] --> Reconcile
  Reconcile -->|status completed, delivery record| Objectives[(objectives.json)]
  Objectives -->|GET /api/v1/objectives| Structure[ObjectiveStructure.tsx: Delivery row]
  Person[Person] -->|"POST /api/v1/objectives/{id}/accept"| Objectives
```

## Behavior

- Every merge Zenchron performs for a pull request it published records `merge_audit` on that run: `by` is the
  delegate (`delegate:<name>`, with `delegated_by`) or the signed-in operator, plus the candidate, head and merge
  commit, and the CI checks that passed under a delegation.
- The audit also records `post_merge` as `pending`. Delivery waits until the base branch's required checks passed on
  the exact merge commit; a failed or missing result is listed in Action Required and never delivers.
- `reconcileDeliveries` then marks the run's WorkGraph objective `completed` with a `delivery` record: run, graph,
  pull request URL, merge commit, who merged, when it merged and when it was recorded. It runs right after the merge
  and in the control plane's background loop, so a merge whose reconciliation was interrupted is recorded after a
  restart.
- It is idempotent: an item that already records a delivery is never changed again, so a person who reopens delivered
  work is not overruled. A merge of a graph planned before the item's last scope change does not deliver the current
  scope. A scope change clears the delivery record, as it clears acceptance.
- Delivery never sets `acceptance`. The stages stay distinct: engineering completed and candidate verified (WorkGraph
  units), published (run publication), merged (`merge_audit`), post-merge verified (`merge_audit.post_merge`),
  delivered (`delivery`), accepted (`acceptance`, a person's decision).
- Ancestors lose their acceptance when a descendant is delivered, as with any descendant change.
- A merge made directly on GitHub, outside Zenchron, is not reconciled.

## Verification

- `go test ./cmd/zenchron -run 'TestDelegatedMergeThroughTheEndpointIsAudited' -count=1`: a delegated merge records
  the audit, does not deliver until post-merge verification passes, then delivers the objective without acceptance, and a second reconciliation leaves reopened work alone.
- `go test ./cmd/zenchron -run 'TestOperatorMergeDelivers|TestReconciliationDelivers' -count=1`: an operator's merge
  is audited and delivers once post-merge verification passes; a merge recorded before an interruption is delivered by the next reconciliation; a merge of
  a graph planned before the last scope change does not deliver.
- `cd dashboard && npm run test:e2e -- e2e/requirement-coverage.spec.ts`: an item completed by hand shows "Not
  delivered through a verified governed merge" beside its acceptance control.
