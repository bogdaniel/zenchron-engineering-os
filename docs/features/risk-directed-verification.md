# Risk-directed verification and the mutation guard

A candidate's verification can now show that its tests would catch a broken guard in the code it changed (#1024). The
worker classifies the candidate's change into risk domains. When a domain applies and the verification policy's
mutation guard mode is not off, it inverts up to three `if` guards whose condition overlaps changed lines, one at a
time, and reruns the host verify groups on each mutant. The outcome is recorded as verification evidence for that
exact commit. Under the required mode, publication, delegated merge and the delivery report accept a passed
verification only together with that evidence. This extends the existing verification contract and policy (#873); it
is not a second verification engine.

## Feature diagram

```mermaid
flowchart LR
  Admin[Local operator or administrator] -->|PUT /api/v1/verification-settings mutation_guard| VS[(verification-settings.json)]
  VS -->|freezeVerificationPolicy at claim; plan approval for a graph| Run[agentRun.verification_mutation_guard]
  Run -->|"claim: AgentRunCommand.mutation_guard (integrate unit only in a graph)"| W[worker runner.verify]
  W -->|"git diff base...commit, worker Git, before repository code runs"| R[workerapi.ClassifyChange]
  R -->|domains| VC[verifyCandidate: host and VM groups]
  VC -->|passed and selected| M["mutationGuard: committed bytes only; invert ≤3 changed if guards, rerun host groups, restore bytes"]
  M -.->|journal worktree.mutation| PW[prepareWorktree restores a mutant a stopped worker left]
  VC --> E[AgentRunResult.risk_verification for commit]
  M --> E
  E -->|"PUT /api/v1/workers/{id}/agent-runs/{run}"| Stored[(agent-runs.json: run.risk_verification)]
  Stored --> Gate{"mutationGuardProblem(head): required needs killed or not_selected for head"}
  Gate --> Pub["POST /api/v1/agent-runs/{id}/publish (graph or single run)"]
  Gate --> Merge[delegatedMergeCheck]
  Gate --> Criteria[criteria report: passed or unverified]
  Stored --> UI[Reviews run evidence and delivery report rows]
```

## Behavior

- **Policy mode.** The verification policy has `mutation_guard`: `off` (the default, and what a policy saved
  before this field loads as), `advisory` or `required`. Only the local operator or a configured administrator may
  change it, with the policy's revision and history. A PUT that leaves the field out, as a client older than it does,
  keeps the saved mode. A run freezes the mode with its preference; an approved plan freezes it on the graph. In a
  WorkGraph only the integrate unit receives it, so the guard runs on the combined candidate that is published and
  merged; producer units receive `off`. Changing the policy never reaches queued runs or approved plans.
- **Classification.** The worker reads `git diff base...commit` with its own Git before verification runs any
  repository code, at most 4 MiB. Domains, each with the first path in path order that put it there:
  - `security`: a path token such as auth, oauth, access, credential, secret, token, permission, delegation,
    delegated, sandbox, session, crypto, publication or merge;
  - `persistence`: a `.sql` file or a token such as migration, schema, store, state or persistence;
  - `concurrency`: an added or removed Go line that starts a goroutine or uses `sync.`, `atomic.`, `chan` or
    `select {`;
  - `ci_policy`: `.github/`, `.zenchron/`, `scripts/check_*`, `AGENTS.md`, `CLAUDE.md`, `CODEOWNERS`,
    `file-size-exceptions.tsv`;
  - `unknown`: any other changed file except Markdown, text and images, and a change that cannot be read or is too
    large. Unknown fails safe: it selects the guard like any domain.

  A path over 256 bytes or with a backslash still classifies, but its domain is recorded without a path and its file
  is no mutation site, so the record stays valid and the worker's result is never refused for it.
- **Selection.** The guard is `not_selected` when the mode is off, when no domain applies, or when verification did
  not pass. It is `unsupported` when no verify commands are configured, when only VM verify groups exist, when no
  changed line of a regular, non-test, non-generated Go file overlaps an `if` condition, when verification left such a
  file's bytes different from the commit's (compared by Git object ID; the guard never mutates other bytes), when a
  VM group never saw a surviving mutant, or when a mutant ran out of time.
- **Mutants.** Sites in files a named domain covers come first, and `err != nil` / `err == nil` guards last. The
  condition is spliced as `!(cond)` at its byte offsets, so formatting checks cannot tell. Each mutant gets twice
  the candidate's own host verification time, at least one minute, within one shared budget of the verification
  timeout. Any failing verify command kills a mutant.
- **Restore.** The worker writes the candidate's bytes back through an `os.Root` of the worktree, refuses a file
  that became a link, and confirms the bytes before removing the journal beside the worktree. A file it cannot restore
  is a worker error, never an outcome. Cancellation restores first. A worker that stopped mid-mutant leaves the
  journal; the next `prepareWorktree` checks that file out of `HEAD` before the worktree is used, and refuses a
  journal naming a path outside the worktree.
- **Outcome.** `killed` when every mutant failed verification, `survived` when one passed. Under `required`,
  `survived` and `unsupported` fail verification with an event naming the site; under `advisory` they are
  recorded only.
- **Evidence.** `AgentRunResult.risk_verification` names its commit, which must equal the result's commit. The run
  keeps the latest record. Publication re-verification of an already delivered candidate runs no guard, so the
  delivered record stands. An older control plane sends no mode, and the worker then reports no record.
- **Gate.** Under `required`, publication (of a graph or a single run), the delegated merge and the criteria report
  accept passed verification only with a `killed` or `not_selected` record for that exact head. A missing record
  (an older worker) or a record of an earlier commit refuses, and the criterion is `unverified`, so only claimed. The
  worker also does not push a candidate whose verification the required guard failed.
- **Dashboard.** Settings → Execution and verification has a Mutation guard select. Reviews run evidence and the
  delivery report rows show "Risk: domains · mutation guard outcome kills of mutants · reason", and name a record of
  an earlier commit.

## Limitations

- Bounded and local, not deterministic: the kill bound is time-based, and a flaky test also kills.
- A kill from any verify command counts, including lint. A candidate whose verification checks its own sources or
  `git diff` kills every mutant; that is a residual self-approval path.
- Only `if` inversion in Go. Guard removal, other operators and languages are `unsupported`.
- Fault injection for candidates (external-call failure, lost responses, duplicate execution, restart) is not
  implemented. Its owner is an open decision (#1024, #1034).
- Classification lives in `internal/workerapi`, so the control plane can call the same function when risk selects
  reviewers (#1013, #1019–#1021); nothing calls it there yet.
- An older worker under `required` is refused at publication and merge, not before dispatch.
- On Linux, host verification is unconfined, so verify code can rewrite or delete the journal.

## Verification

```sh
go test ./internal/workerapi -run 'TestClassifyChangeDomains|TestRiskVerificationValid' -count=1
go test ./cmd/zenchron-worker -run 'TestMutationGuard|TestPrepareWorktreeRecoversInterruptedMutation' -count=1
go test ./cmd/zenchron -run 'MutationGuard|RiskVerification' -count=1
cd dashboard && npm run test:e2e -- e2e/verification-settings.spec.ts e2e/z_run_evidence.spec.ts \
  e2e/delivery-stage-time.spec.ts --grep 'mutation guard|risk domains'
```
