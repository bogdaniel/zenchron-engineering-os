# Delivery reconciliation

A work item is marked delivered when Zenchron merges the pull request of a WorkGraph candidate that delivered its
current scope (#721) and the target branch's required checks passed on the exact merge commit
([post-merge verification](post-merge-verification.md), #1027). Nobody marks delivered work completed by hand, and delivery never implies the owner's business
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
  GitHub -->|"no answer, 5xx or unreadable success: GET /repos/{owner}/{repo}/pulls/{n} once"| Settle[github_merge_reconcile.go]
  Settle -->|merged at the reviewed head| Record
  Settle -->|"moved, closed or merged elsewhere: 409; open or unreadable: 502, kept in memory"| Merge
  Merge -->|"next request of that pull request: one read; merged now"| Settle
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
- Operator and delegate merges share one handler and every gate that is not about the merge authority: open, exact
  head, not a draft, clean mergeability, no outstanding change request, repository permission, merge method and the
  prerequisites below. They differ only in a human approval versus a delivery grant (with Zenchron's candidate gates),
  and in CI strictness (#1026).
- Uncertain merge outcome (#1026). The merge request always carries the reviewed head as `sha` and is sent at most
  once per request. When GitHub gives no definite answer (no response, a timeout, a reset, a 5xx, or a success whose
  body does not confirm a merged commit), Zenchron reads the pull request once, and never sends a second merge:
  - merged at the reviewed head with a merge commit: recorded and answered as a merge, with "confirmed by re-reading"
    and GitHub's `merged_by` in the message;
  - merged at another head, head moved, or closed without a merge: 409, nothing recorded;
  - still open at the reviewed head, or the read fails: 502 "check it on GitHub, then retry the merge to record it".
    The control plane keeps that request's authority (operator or grant, checks, prerequisites) in memory. The next
    merge request of the pull request for the same head first reads it once: if GitHub has since merged it at that
    head, the merge is recorded on the original request's authority and no merge request is sent; otherwise the
    request goes through every gate as a new one. A request for another head leaves the remembered outcome alone, and
    a request that merges the pull request itself, or learns its merge did not land, forgets it, so the merge is never
    recorded twice or re-attributed.
  A 4xx (422 included) is GitHub's definite refusal and is not re-read. A GitHub App token that cannot be minted means
  nothing was sent, so nothing is read. Worst case, a merge request adds one read bounded by the client's 10 s timeout.
- Outstanding on #1026: the remembered unknown outcome is lost on a control-plane restart; the merge's `merged_by` is
  shown but not compared with Zenchron's identity (needs #1074), so a person merging the same head on GitHub while an
  unknown outcome is remembered (with no time limit, until a request settles it or a restart) is recorded as
  Zenchron's merge. A retry that settles a remembered outcome is not re-gated on the retrying user's permission or
  grant: it records the earlier request's authority. Required-check strictness still differs between the operator
  (one successful check) and the delegate (every check finished) paths, pending an owner decision.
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
  the audit, does not deliver until post-merge verification passes, then delivers the objective without acceptance, and a second reconciliation leaves reopened work alone.
- `go test ./cmd/zenchron -run 'TestOperatorMergeDelivers|TestReconciliationDelivers' -count=1`: an operator's merge
  is audited and delivers once post-merge verification passes; a merge recorded before an interruption is delivered by the next reconciliation; a merge of
  a graph planned before the last scope change does not deliver.
- `go test ./cmd/zenchron -run 'TestMergeRefuses|TestMergeWaits|TestStacked|TestPrerequisite' -count=1`: both paths
  refuse until every prerequisite is completed and merged into the right base (its pull request read from its own
  repository; one merged into a side branch refuses), refuse unreadable, open-descendant and ancestor prerequisites,
  merge a three-item stack in order, still refuse after a restart, and refuse a retargeted Zenchron pull request with
  each path's refusal prefix; a met merge records `merge_audit.prerequisites`.
- `go test ./cmd/zenchron -run 'TestGitHubMergeReconciles|TestRetriedMergeRecords|TestMergeWithoutACredential' -count=1`:
  502, reset, timeout and unconfirmed answers settle by one read; open or unreadable answers 502 and records nothing;
  moved, closed or merged elsewhere answers 409; 409 and 422 are not re-read; an already merged pull request sends no
  merge; a merge GitHub completes later is recorded by the next request on both paths, without a second merge request.
- `go test ./cmd/zenchron -run 'TestMergeMadeByALaterRequest|TestUnknownOutcomeSettlesOnly' -count=1`: a later
  request's own merge forgets the earlier unknown outcome, so a third request answers 409 and leaves the audit's
  attribution alone; a request for another head does not consume or record the remembered outcome.
- `go test ./cmd/zenchron -run 'TestSharedMergeGates' -count=1`: draft, moved head, conflicts, a change request and
  read permission refuse operator and delegate alike.
- `cd dashboard && npm run test:e2e -- e2e/requirement-coverage.spec.ts`: an item completed by hand shows "Not
  delivered through a verified governed merge" beside its acceptance control.
