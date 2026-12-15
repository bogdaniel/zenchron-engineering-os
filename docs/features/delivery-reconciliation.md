# Delivery reconciliation

A work item is marked delivered when Zenchron merges the pull request of a WorkGraph candidate that delivered its
current scope (#721). Nobody marks delivered work completed by hand, and delivery never implies the owner's business
acceptance, which stays a separate, person-only record.

## Feature diagram

```mermaid
flowchart LR
  Operator[Operator or delegate] -->|"POST /api/v1/projects/{id}/pull-requests/{number}/merge"| Merge[github_merge.go]
  Merge -->|gates: review, verification, exact-head CI, approval or delegation| Prereq[pull_request_prerequisites.go]
  Prereq -->|"depends_on of the item and its ancestors, with descendants: completed"| Objectives
  Prereq -->|current-scope graph and the run that opened its pull request| Graphs
  Prereq -->|"GET /repos/{owner}/{repo}/pulls/{n} in the prerequisite's repository: merged_at, base.ref"| GitHubRead[GitHub pull request API]
  Prereq -->|"base = candidate base; every prerequisite met, or 409/502 and nothing merged"| GitHub[GitHub merge API]
  GitHub -->|merge commit| Record[recordGovernedMerge]
  Record -->|merge_audit on the published run| Runs[(agent-runs.json)]
  Record --> Reconcile[reconcileDeliveries]
  Background[controlPlane.runBackground, every minute and at start] --> Reconcile
  Runs --> Reconcile
  Graphs[(work-graphs.json: graph to objective, plan revision)] --> Reconcile
  Reconcile -->|status completed, delivery record| Objectives[(objectives.json)]
  Objectives -->|GET /api/v1/objectives| Structure[ObjectiveStructure.tsx: Delivery row]
  Person[Person] -->|"POST /api/v1/objectives/{id}/accept"| Objectives
```

## Behavior

- Every merge Zenchron performs for a pull request it published records `merge_audit` on that run: `by` is the
  delegate (`delegate:<name>`, with `delegated_by`) or the signed-in operator, plus the candidate, head and merge
  commit, and the CI checks that passed under a delegation.
- `reconcileDeliveries` then marks the run's WorkGraph objective `completed` with a `delivery` record: run, graph,
  pull request URL, merge commit, who merged, when it merged and when it was recorded. It runs right after the merge
  and in the control plane's background loop, so a merge whose reconciliation was interrupted is recorded after a
  restart.
- It is idempotent: an item that already records a delivery is never changed again, so a person who reopens delivered
  work is not overruled. A merge of a graph planned before the item's last scope change does not deliver the current
  scope. A scope change clears the delivery record, as it clears acceptance.
- Delivery never sets `acceptance`. The stages stay distinct: engineering completed and candidate verified (WorkGraph
  units), published (run publication), merged (`merge_audit`), delivered (`delivery`), accepted (`acceptance`, a
  person's decision).
- Ancestors lose their acceptance when a descendant is delivered, as with any descendant change.
- A merge made directly on GitHub, outside Zenchron, is not reconciled.
- Merge order between dependent work (#1043). Before either an operator or a delegate merges a pull request Zenchron
  published, with the head pinned and after every other gate, the merge path checks the work the candidate's item waits
  for: every item that the item or one of its ancestors lists in `depends_on`, together with each such item's
  descendants. The edges are the persisted `depends_on` of `objectives.json`, linked to pull requests through
  `work-graphs.json` and `agent-runs.json`; there is no separate edge store, so they survive a restart and follow
  edits. Each item must exist and be `completed`. It is met when it records a governed `delivery`, or when Zenchron
  published no pull request for it in its current scope (graphs planned at or after its last scope change), which is
  a person's completion. Otherwise its pull request, read from its own repository, must be merged on GitHub into the
  candidate's base branch (in the candidate's repository) or into the base Zenchron published it against (in another
  repository); a merge made directly on GitHub satisfies it. A prerequisite pull request retargeted to a side or stack
  branch and merged there refuses, since its change is not on the candidate's base.
- Policy: the prerequisite's merged head is not compared with the head Zenchron published for it. Commits pushed to
  the prerequisite pull request before a person merged it still satisfy the gate, as AGENTS.md §13.1 only requires the
  predecessor to be merged; that pull request's own review and CI gates on GitHub govern those commits.
- Refusals name the prerequisite and return 409 with nothing merged: not completed, missing, pull request not merged
  (closed included) or merged into another branch, two different pull requests in the item's current scope, or a
  work graph or run that cannot be read. A GitHub read error returns 502. More than 50 unrecorded prerequisite pull
  requests refuse instead of reading.
- A delegate's refusal starts with `delegated merge refused:`, an operator's with `merge refused:`.
- A Zenchron pull request whose GitHub base is not its candidate's base branch is refused on both paths: Zenchron does
  not merge a stacked or retargeted candidate it never verified on that branch. A merge of a Zenchron pull request
  whose work graph or item can no longer be read is refused on the operator path too.
- A successful merge records the prerequisites it relied on in `merge_audit.prerequisites` (item, pull request URL
  and, from a recorded delivery, merge commit). The Reviews merge control shows a refusal's reason as it does every
  merge refusal. Pull requests Zenchron did not publish, and Zenchron pull requests whose items wait for nothing, merge
  as before.
- Outstanding on #1043/#1026: edges for pull requests Zenchron did not publish, stacks Zenchron creates and authorized
  retargeting, a merge lease against a prerequisite reopening during the merge request, conflict repair, and the
  dependency-update case. Only direct prerequisites are checked; their own prerequisites were checked when they merged
  through Zenchron.

## Verification

- `go test ./cmd/zenchron -run 'TestDelegatedMergeThroughTheEndpointIsAudited' -count=1`: a delegated merge records
  the audit, delivers the objective without acceptance, and a second reconciliation leaves reopened work alone.
- `go test ./cmd/zenchron -run 'TestOperatorMergeDelivers|TestReconciliationDelivers' -count=1`: an operator's merge
  is audited and delivers; a merge recorded before an interruption is delivered by the next reconciliation; a merge of
  a graph planned before the last scope change does not deliver.
- `go test ./cmd/zenchron -run 'TestMergeRefuses|TestMergeWaits|TestStacked|TestPrerequisite' -count=1`: both paths
  refuse until every prerequisite is completed and merged into the right base (its pull request read from its own
  repository; one merged into a side branch refuses), refuse unreadable, open-descendant and ancestor prerequisites,
  merge a three-item stack in order, still refuse after a restart, and refuse a retargeted Zenchron pull request with
  each path's refusal prefix; a met merge records `merge_audit.prerequisites`.
- `cd dashboard && npm run test:e2e -- e2e/requirement-coverage.spec.ts`: an item completed by hand shows "Not
  delivered through a governed merge" beside its acceptance control.
