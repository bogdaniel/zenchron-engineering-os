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
    Host-->>Worker: 201 (409 own replay, 403 not the assignee, not enrolled, or another worker's receipt, 422 output or manifest refused)
    Note over Host,Store: obligation decision (#1087, work_graph_receipts.go): admitted receipt for this candidate
    Host->>Host: validator seam (nil in production): review receipt on subject, lineage, check, frozen oracle digest
    Host->>Host: disproven: disproof finding + passed execution; confirmed: failed execution; other: nothing clears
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
  output bounded to 700 KiB and a timeout. A package that defines `TestMain` (found by parsing the Go source, so `func  TestMain`, a tab, a newline or a comment between the keyword and the name count; a file that does not parse counts too) is not run: the result is NOT_TESTED. The oracle is written, and the package read, through an `os.Root` on the checkout, so a symbolic link committed in the candidate cannot carry the write or the read out of it: the assignment is refused, or reported NOT_TESTED when a linked test file cannot be read. A
  timeout or output overflow ends in a terminal NOT_TESTED (every required test skipped, none executed) labelled `timeout`, `output-overflow` or `test-main`; an interrupted worker uploads nothing and the expectation stays pending.
- **Clearance by the obligation decision (#1023).** An admitted receipt becomes Chronwarden evidence only for a carried
  obligation lineage, on the integrated candidate it was run against: same repository, target, head, base, merge base and
  tree; same finding lineage and protected check; and the same frozen oracle digest as its expectation. The host sends it
  to `chronwarden review receipt` through the injected validator, and only an accepted answer is used:
  `disproven` (a passed protected run of every discovered test) would clear its bound check; `confirmed` (a failed protected
  test) keeps the lineage open; `not-tested` (nothing ran, a timeout or a partial suite) keeps it open. The host maps its
  `not_tested` outcome to the protocol's `error` outcome. Its `protected_worker` class is sent as `candidate-controlled`
  (`chronwardenExecutorClass`), which Chronwarden refuses as ineligible, so **no worker receipt clears an obligation today**;
  other classes are never sent. Bindings are scoped to the decided graph's own runs, so another graph's receipt with the same
  lineage and subject cannot bind. A lineage with several bound checks clears only when each one is disproven, and an ambiguous
  receipt (two for one check on the candidate) counts for nothing. A finding raised on the candidate never clears this way.
  Production has no validator yet, so no receipt clears anything today.
  ponytail: a lineage has no stored required-check set (#1087), so an unbound required check is invisible to the clearance;
  the fail-closed class above is what keeps that from clearing. Upgrade: store the required set and keep a lineage open while
  any required check is unbound.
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
- A timeout, output overflow or `TestMain` is terminal NOT_TESTED. The worker's label (`timeout`, `output-overflow`, `test-main`) is kept on the receipt as `not_tested_reason`; the host accepts it only from the closed set and only when its own derivation shows every required test skipped, so a worker cannot label an executed run as not run. It is a label, not evidence: the reason is as trustworthy as the worker. The partial output is discarded. A NOT_TESTED stream names its receipt in the package, so two executions that ran nothing do not share one output digest (the host keys a captured artifact by it; identical output from two real runs would still be refused, which fails closed and cannot happen with real `go test -json` output, whose events carry times). A repeat of the same oracle against the same head would repeat the cause, so the producer must push a new head (a new subject) to get another expectation.

## Known limitation: a worker pass is not authentic evidence

The frozen oracle runs inside the candidate's own worktree and process (`go test -json` with the candidate's packages
present). Candidate code can therefore write its own `--- PASS` / `=== RUN` lines from an `init` function, and the host's
consistency check (`workerapi.GoTestOutcomes`) admits that stream as passed. The host can prove the stream is consistent,
not that the candidate did not write it. Consequences, fixed in this change:

- The worker's oracle exit status is honored: a pass-only stream that exits non-zero is not uploaded.
- A worker-produced receipt reaches Chronwarden as `candidate-controlled`, so it clears nothing, whatever the stream says.
  `TestForgedPassStreamMapsOnlyToACandidateControlledReceipt` pins the mapping.
- The forged `passed` outcome is diagnostic only. It is not an authenticated execution.

Clearing an obligation by execution needs isolation and authenticity first: build the oracle test binary from frozen files
outside the candidate's package, read the result through a channel candidate code cannot write, and only then map the
receipt to `protected-runner` in `chronwardenExecutorClass`. Until that is built, execution evidence only informs a person.

## Outstanding (#1023 is not accepted)

- **No test starts both binaries.** The control plane is tested through its real authenticated handler and route table with a scripted worker, and the worker against a scripted control plane; both sides use the shared `internal/workerapi` types, so a field drift is a compile error, but enrollment, claim, run and upload across two real processes is not exercised together.
- Production wiring of the receipt validator: the seam is injected and nil in production. Opening a pinned Chronwarden
  binary from configuration and supplying it is outstanding (#1053). Until then no receipt clears an obligation.
- A host-run disproof is attributed to the `specialist` role, which needs a reviewer identity in the production frame;
  none exists yet (see finding-obligations.md).
- Local execution through the trusted verification runner (this slice covers worker execution).
- The obligation owner's call into `independent-executions` (#1087 is held).
- A real two-process run (control plane plus worker) is not in CI; the host and worker halves are tested separately
  against the shared `workerapi` contract.

## Verification

```sh
go test ./internal/workerapi -count=1
go test ./cmd/zenchron -run 'IndependentExecution|ExecutorEnrollment|WorkerExecutionOutput|Unassigned|DispatchAwaits|Receipt|Expectation|Oracle' -count=1
go test ./cmd/zenchron-worker -run 'IndependentExecution' -count=1
go test ./cmd/zenchron -run 'TestDisproving|TestEveryBoundCheck|TestFailedRun|TestNotTestedReceipt|TestReceiptsForAnother|TestUnadmittedOr|TestValidatorError|TestFindingRaisedOnTheCandidate|TestExecutionBindings' -count=1
CHRONWARDEN_BIN=/absolute/path/to/chronwarden CHRONWARDEN_PRODUCT_TREE=<tree> go test -tags chronwarden_integration ./cmd/zenchron -run TestRealChronwardenClearsACarried -count=1 -v
```
