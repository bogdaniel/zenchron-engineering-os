# Independent execution receipts (#1023)

The host admits an execution receipt only for output it captured itself, against an expectation it froze before
dispatch. Chronwarden owns the portable receipt semantics; Zenchron authenticates and admits the actual evidence. This
page describes the host-side slice that exists today. Outstanding parts are listed at the end.

## Feature diagram

```mermaid
sequenceDiagram
    participant Host as control plane (agentRunStore)
    participant Store as agent-runs.json.execution-receipts
    participant Worker as registered worker (authenticated)
    Host->>Store: dispatchIndependentExecution: pending expectation (repo+subject, finding lineage, check, oracle digest, executor class, policy, environment, required tests)
    Host->>Worker: hand the frozen oracle to an eligible worker (outstanding)
    Worker->>Host: POST /api/v1/workers/{id}/executions/{receiptID}/output (output bytes + per-test results only)
    Host->>Host: class from heartbeat feature independent_execution, digest of the bytes, manifest must equal required tests
    Host->>Store: one write: frozen expectation + artifact + receipt, pending removed
    Host-->>Worker: 201 (or 409 replay, 403 ineligible, 422 mismatch)
```

## Behavior

- An obligation with no finalized oracle stays awaiting (`errExecutionOracleAwaiting`); no digest is invented.
- The pending expectation is persisted before dispatch. A receipt ID is never reused; a changed oracle or subject needs
  a new receipt ID and a new expectation. Reusing an ID is refused and never mutates the outstanding expectation.
- The upload carries only output bytes and per-test results (`workerapi.ExecutionOutput`). Subject, check, oracle,
  lineage and class come from the frozen expectation; unknown request fields are rejected.
- The executor class is derived from the `independent_execution` feature the worker advertised on its authenticated
  heartbeat. The route sits on the existing worker channel, so the per-worker token binds the path worker id. The worker
  must differ from the producing worker.
- The artifact identity is the SHA-256 the host computes over the received bytes (at most 1 MiB). The per-test results
  must match the required tests exactly: a missing, extra or repeated test or an unknown status is refused.
- Capture, freezing and admission persist in one state write. A failed write restores the pending expectation; a
  restart sees either the pending expectation (the worker may upload again) or the admitted receipt (a second upload
  is a replay, 409). Startup refuses a pending expectation that is also frozen or admitted, and a tampered artifact.

## Limits

- The upload rides the shared 1 MiB JSON body limit, and output is base64 in JSON, so the practical output ceiling is
  about 700 KB of raw bytes plus the per-test list, below the 1 MiB artifact cap. A larger capture is refused (400)
  rather than truncated; raise it with a dedicated upload route when real suites need it.
- A compromised executor remains a separate trust limitation. A worker token proves which worker uploaded, not that
  its output is truthful.
- The host does not parse the raw output to cross-check the worker's per-test results; that needs the runtime
  manifest format pinned by #969/#970.

## Outstanding (#1023 is not accepted)

- Creating the pending expectation from a real obligation and finalized oracle artifact (no production caller of
  `dispatchIndependentExecution` yet).
- Handing the frozen oracle to a worker and the worker-side runtime that runs it and uploads the output
  (`cmd/zenchron-worker`).
- Local execution through the trusted verification runner.
- Sending the admitted receipt to Chronwarden's `review receipt`.

## Verification

`go test ./cmd/zenchron -run 'WorkerExecutionOutput|DispatchAwaits|Receipt|Expectation' -count=1`
