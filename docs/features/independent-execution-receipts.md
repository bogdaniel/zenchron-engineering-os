# Independent execution receipts (#1023)

A frozen protected oracle (#1040) is run against the exact candidate by a worker an administrator enrolled as an
independent executor, and the host admits a receipt only for output it received itself, derived against an expectation
it froze before dispatch. Chronwarden owns the portable receipt semantics; Zenchron authenticates and admits the actual
evidence. Outstanding parts are listed at the end; #1023 is not accepted until they are done.

## Feature diagram

```mermaid
sequenceDiagram
    participant Req as requester (repository access)
    participant Host as control plane (agentRunStore)
    participant Oracles as frozen oracles (#1040, agent-runs.json.oracles)
    participant Store as agent-runs.json.execution-receipts
    participant Worker as enrolled executor worker
    Req->>Host: POST /api/v1/agent-runs/{id}/independent-executions {oracle_id}
    Host->>Oracles: finalized oracle for this repository only
    Host->>Store: pending expectation (subject from the run record, oracle digest, lineage, class, required tests)
    Worker->>Host: POST /api/v1/workers/{id}/executions/claim (worker token)
    Host->>Host: administrator grant AND heartbeat capability; worker did not produce the run; lease persisted
    Host-->>Worker: frozen oracle bytes, digest, exact subject, timeout
    Worker->>Worker: verify digest, fetch and check out exact head, verify tree, write oracle, go test -json -run ^(names)$
    Worker->>Host: POST /api/v1/workers/{id}/executions/{receiptID}/output (raw output + manifest)
    Host->>Host: assignee only; derive results from the raw go test output; manifest must agree
    Host->>Store: one write: frozen expectation + artifact + receipt, pending removed
    Host-->>Worker: 201 (409 replay, 403 not the assignee or not enrolled, 422 output or manifest refused)
```

## Behavior

- An obligation with no finalized oracle stays awaiting (`errExecutionOracleAwaiting`); no digest is invented. Which
  oracle a finding requires is the obligation owner's decision (#1087); `independent-executions` is the entry it calls.
- The subject is derived from the host's own run record (repository, base branch, head, tree, base). The run must have
  a finished attempt at that head, a published branch (so another worker can fetch it) and no admitted commit. One
  oracle is dispatched at most once per run attempt (409).
- The pending expectation is persisted before any worker sees it. A receipt ID is never reused; a changed oracle or
  subject needs a new receipt ID and a new expectation.
- **Executor authority is two host-held facts.** An administrator sets `independent_executor` on the enrolled worker
  (`PUT /api/v1/admin/workers/{id}`, audited, replaced on every change, so omitting it withdraws it) and the worker's
  authenticated heartbeat advertises `independent_execution`. A heartbeat alone earns nothing; with no access file no
  worker has the class. The class is never a request field.
- **Independence.** The worker must differ from the run's producer and from every attempt's worker. The claim leases
  the expectation to one worker (`assigned_to`, `assigned_until`, persisted); only the assignee may upload; a lapsed
  lease lets another eligible worker claim it.
- The upload carries raw output bytes and a per-test list. The host derives the results from the raw `go test -json`
  stream itself (`workerapi.GoTestOutcomes`): each required test needs a run and exactly one terminal event, one
  package result, no unrequested top-level tests; a worker manifest that disagrees is refused (422).
- **Worker runtime** (`cmd/zenchron-worker/independent_execution.go`, enabled by
  `ZENCHRON_WORKER_INDEPENDENT_EXECUTION=true`): re-verifies the oracle bytes against the frozen digest, refuses an
  unsafe path or test name, fetches the exact head, checks it out detached, refuses a head or tree that differs, writes
  the oracle and runs only its named tests through the worker's existing process owner and verification sandbox, with
  output bounded to 700 KiB and a timeout. A package that defines `TestMain` is not run: the result is NOT_TESTED. A
  timeout, overflow or interrupted run uploads nothing; the expectation stays pending.
- Capture, freezing and admission persist in one state write. A restart sees either the pending expectation (and its
  lease) or the admitted receipt (a second upload is a replay, 409).
- The two worker routes are recognized by `isWorkerAPIRequest`; a test through the full `authHandler` with an enrolled
  worker token covers claim and upload.

## Mixed-version and downgrade

All new persisted fields are `omitempty` (`independent_executor` on a worker grant, `assigned_to` and `assigned_until` on a
pending expectation). Two different readers matter:

- The access file loader is permissive: an older binary ignores `independent_executor`, so it grants nobody the class.
- State files are decoded with `DisallowUnknownFields`. A build that already reads `agent-runs.json.execution-receipts`
  (the #1151 and #1152 builds) refuses to start while a pending expectation carries `assigned_to`. A binary that predates
  #1151 never opens that file. A downgrade to a #1151-era build therefore needs the pending expectations drained or the
  file moved aside first.

Startup of the new binary refuses an assignment that is half-written.

## Limits

- **A compromised executor is a separate trust limitation.** An enrolled worker's token proves which worker uploaded,
  not that its output is truthful. The host checks that the output is internally consistent with the manifest and the
  required tests; it cannot prove the bytes came from a real run. A candidate that prints test2json-shaped lines from an
  `init` function, or exits early, is not caught beyond the missing-result and TestMain checks.
- The `go test` run uses the worker's verification environment. A repository whose modules are not in the worker's
  dependency cache needs the same `read_paths` or `environment` entries verification needs, or the oracle will fail to
  build and be reported as failed.
- Without macOS Seatbelt (Linux) the oracle runs under the worker's process owner without the file-system sandbox.
- The merge base is the run's base commit as the producing worker reported it. The executor checks head and tree.
- A run that times out or is interrupted stays pending; there is no terminal "could not execute" receipt yet.

## Outstanding (#1023 is not accepted)

- **Chronwarden receipt evaluation is a shadow mapping, not production wiring.** `chronwardenReceiptRequest`
  (`independent_execution_chronwarden.go`) maps an admitted receipt to Chronwarden's `review receipt` request and
  `evaluateAdmittedReceipt` runs it through the adapter client. The claimed subject is the receipt's and the observed
  subject is the host's own run record (`runSubject`), so a receipt for another candidate is Chronwarden's `stale`
  refusal. This is a consistency check between two copies of the host's record, not an independent reading of the
  repository (the merge base is assumed to be the run's base commit); the mode is `local` because an execution of a run
  candidate has no pull request and none is invented. The class is mapped only from the host's protected worker class; the outcome is derived from the host-computed
  counts (failed, executed, none) and Chronwarden judges them, so the older host-derived `outcome` is not sent. Nothing
  calls it in production: there is no pinned, accepted Chronwarden release to open (adapter O2/O3/O5), and the result has
  no persisted home or consumer until the obligation owner (#1087) is accepted. Tested with the real binary built from
  chronwarden `a9c2c858` (`TestAdmittedReceiptsAreClassifiedByTheRealBinary`, tag `chronwarden_integration`).
- Local execution through the trusted verification runner (this slice covers worker execution).
- The obligation owner's call into `independent-executions` (#1087 is held).
- A real two-process run (control plane plus worker) is not in CI; the host and worker halves are tested separately
  against the shared `workerapi` contract.

## Verification

```sh
go test ./internal/workerapi -count=1
go test ./cmd/zenchron -run 'IndependentExecution|ExecutorEnrollment|WorkerExecutionOutput|Unassigned|DispatchAwaits|Receipt|Expectation|Oracle' -count=1
go test ./cmd/zenchron-worker -run 'IndependentExecution' -count=1
```
