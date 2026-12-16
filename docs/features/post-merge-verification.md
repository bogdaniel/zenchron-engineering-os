# Post-merge verification and trusted adoption

A governed merge is not the end of delivery (#1027). Approval, merge, post-merge verification (T2) and trusted adoption
are separate transitions with separate owners. After Zenchron merges a pull request, it reads the target branch's
required checks on the exact merge commit. The work item is delivered only when they all succeeded. A failed or
missing result is shown to a person with its owner and remediation, and Zenchron takes no automatic action. Adoption of
a new revision by the managed runtime stays with its existing trusted-main gate. A candidate that changes governance
cannot authorize its own adoption.

## Feature diagram

```mermaid
flowchart LR
  Operator[Operator or delegate] -->|"POST /api/v1/projects/{id}/pull-requests/{number}/merge"| Merge[github_merge.go]
  Merge -->|"PUT /repos/{o}/{r}/pulls/{n}/merge, exact head"| GitHub[(GitHub)]
  Merge -->|merge commit, pull.base.ref| Record[recordGovernedMerge]
  Record -->|"merge_audit.post_merge: pending"| Runs[(agent-runs.json)]
  Background[controlPlane.runBackground, every minute] --> PM[reconcilePostMerge]
  PM -->|"GET branches/{base}, rules/branches/{base}, branches/{base}/protection"| GitHub
  PM -->|"GET commits/{merge}/statuses, commits/{merge}/check-runs"| GitHub
  PM -->|passed, failed or pending with reason| Runs
  Runs -->|post_merge passed| Deliver[reconcileDeliveries]
  Deliver -->|delivery, completed| Objectives[(objectives.json)]
  Runs -->|failed, or pending 2h+| AR["GET /api/v1/action-required: post_merge_verification"]
  AR --> Queue[ActionRequired.tsx: no action offered]
  Operator -->|request update check, SIGUSR1| Managed
  Managed[managed runtime checkAndUpdate] -->|trustedMain: signature, required checks, merged PR on main| GitHub
  Managed -->|"GET compare/{running}...{candidate}"| GitHub
  Managed -->|governance changed: blocked| Status[(system-update.json: running revision kept)]
```

## Behavior

- A merge through the endpoint records `merge_audit.post_merge` in the same write as the audit: the merge commit, the
  pull request's base branch, state `pending` and a reason. A crash after the merge therefore never leaves an audit
  without T2.
- The control plane's background loop checks each unverified merge with the same verifier the managed runtime uses
  (`requiredChecksFor` and `verifyRequiredChecks`): required checks from rulesets and classic protection of the base
  branch, on the merge commit only. It rechecks a merge every minute for its first two hours, then hourly while it
  stays unverified. Required checks are read per repository and branch once per pass.
- Only a required check that completed without success makes T2 `failed`. A run still in progress, a cancelled or
  stale run (CI cancels superseded runs on main), a missing result, an unreadable GitHub answer, a branch with no
  required checks, or a protected branch whose checks cannot be read leaves it `pending` with the reason. T2 is never
  passed by default. For each required check name and app, the latest check run by `completed_at` (or `started_at` while
  it is still running) is authoritative; when timestamps tie, the worse outcome wins. This lets a newer successful
  rerun supersede an older failed run without allowing an older result to override it.
- The first failure keeps `failed_at` and `failure_reason` even after a re-run on the same commit passes.
- Delivery, completion, backlog advancement and regression obligations wait for T2 to pass. Audits recorded before
  #1027 have no `post_merge` and keep their earlier meaning. A run whose merge is unverified is not archived.
- A failed T2, or one still not passed two hours after the merge, is listed in Action Required as
  `post_merge_verification`: the pull request, merge commit, reason, owner (the operator, or the delegating person
  under a delegation) and remediation. It offers no action: Zenchron never reverts a merge, re-runs checks or advances
  trust on its own. Only the required checks succeeding on that exact commit delivers the item.
- Trusted adoption is the managed runtime's job and is HEAD-based: it adopts trusted main only when the head commit is
  signed, its required checks passed and it came from a merged pull request into main. A failed T2 keeps the previous
  trusted revision running.
- A candidate whose diff from the running revision touches `.github/`, `AGENTS.md`, `CLAUDE.md`,
  `file-size-exceptions.tsv` or `scripts/check_file_sizes.py` is held (`blocked`) with the previous revision
  running, because its own workflows produce its required checks. The same applies when GitHub cannot show that it
  does not (not a fast-forward, or 300 or more changed files). Automatic polling and the operator's “Check for updates”
  signal both run this same gate; neither authorizes a governance-changing candidate.

## Outstanding

- A pull request merged through the endpoint that Zenchron did not publish records no audit and no T2.
- Pull request text still says `Closes #N`, so GitHub closes a linked issue at merge, before T2. Closing only after T2
  needs an owner decision on the wording and on issue-write permission.
- A fix forward through a new merge does not resolve the original item's T2; only the exact commit passing does.
- The managed runtime records the adopted revision and its release manifest, but not which T2 evidence authorized it.
- Changes to the Go code of the adoption gate itself are not held by the governance rule.

## Verification

- `go test ./cmd/zenchron -run 'TestPostMerge' -count=1`: pending, cancelled, failed and re-run-passed states on the
  exact merge commit; delivery waits; the Action Required row; hourly recheck after two hours; no pass without
  readable required checks; restart resumes a pending verification.
- `go test ./cmd/zenchron -run 'TestRequiredChecksSeparateFailedFromUnfinished|TestTrustedMain|TestRequiredChecks|TestReadRequiredChecks' -count=1`:
  failure is told apart from no verdict, latest check-suite reruns are selected, branch refs with slashes are read as one
  path segment, and trusted main still rejects failed checks.
- `go test ./cmd/zenchron -run 'TestFailedT2KeepsThePreviousTrustedRevision|TestGovernanceChangeWaitsForAnAuthorizedPolicyPath|TestFailedCandidateWaitsForNewMain' -count=1`:
  failed T2 and governance changes keep the running revision; manual update checks cannot bypass that gate.
- `cd dashboard && npm run test:e2e -- e2e/action-required.spec.ts --grep 'merge whose required checks failed'`: the row,
  its owner and reason, no action buttons, at 1672×941 and 390×844 without horizontal overflow.
