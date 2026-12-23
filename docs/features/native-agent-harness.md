# Native agent harness

The native agent harness (#256) executes an agent attempt through Zenchron's own bounded model/tool loop instead of an
external coding CLI. It is a second implementation of the worker's single execution seam (`agentProvider`) and shares
everything around one attempt with the CLI providers: claim and lease, worktree and confinement, task prompt,
verification, the #73 readiness hold, result reporting and usage accounting. It owns only bounded model/tool execution
and provider interaction. Context, routing, policy, accounting and recovery stay with their existing owners
(`docs/architecture/ownership-map.md`; target architecture in `docs/architecture/shared-agent-harness.md`).

The loop and its provider-neutral contract are recovered selectively from
`bogdaniel/zenchron-engineering@d474cfc3` (`agentkernel/api`, `engine/loop.go`, `providers/scripted`).

**Status: offline only.** No worker registers a native provider, so the default execution backend is unchanged and no
subscription agent is ever switched to metered API usage. Live provider adapters and their credentials and spending
limits (#256 K6, K9) are not approved yet.

## Feature diagram

```mermaid
flowchart LR
  Control["Control plane<br/>POST /api/v1/workers/{id}/agent-runs/claim"] -->|AgentRunCommand| Runner["agentRunner.run<br/>cmd/zenchron-worker/agent_runner.go"]
  Runner -->|"providers[command.Profile.Provider]"| Seam{{"agentProvider<br/>status · readyForRuns · execute · holdUnavailable"}}
  Seam --> CLI["cliProvider<br/>Codex / Claude Code process"]
  Seam --> Kernel["kernelProvider<br/>kernel_provider.go"]
  Kernel -->|"cliPrompt(command)"| Loop["agentkernel.Run<br/>internal/agentkernel/loop.go<br/>bounded turns, retries, output bound,<br/>repeated calls the host observed unchanged"]
  Loop -->|"Complete(ProviderRequest)"| Model["agentkernel.Provider<br/>scripted (tests); live adapters: K6/K9"]
  Loop -->|"Execute(ToolCall)"| Tools["confinedTools<br/>native_tools.go: read_file, search, write_file<br/>fixed argv, run under isolatedVerificationPrefix (Seatbelt)"]
  Tools -->|"ToolResult + Unchanged{full-result digest}<br/>reads, identical writes that succeeded, refusals"| Loop
  Kernel -->|"blocked → provider_unavailable + providerHold (#73)"| Runner
  Kernel -->|"no progress → no_progress, no hold (#1001)"| Runner
  Runner -->|"PUT …/agent-runs/{id}<br/>AgentRunResult, usage"| Control
  Runner -->|"PUT …/workers/{id}/heartbeat<br/>ProviderStatus: ready, reason, no_file_edits"| Control
  Dashboard["Settings → Integrations<br/>systemView.tsx, executionProviders.ts"] -->|"GET /api/v1/workers"| Control
```

## Behavior

- The runner selects a provider from one map by the profile's provider id. CLIs and native providers implement the
  same `agentProvider` interface; nothing else in the run path knows which kind ran.
- A native attempt sends the same task prompt a CLI receives (`cliPrompt`) as a single user message.
- The loop bounds model turns (`MaxIterations`), retries of retryable provider failures (`MaxRetries`, across the
  execution) and per-call output tokens (the smaller of the binding's and the host's, never zero or less).
- Only offered tools reach the host's executor; other proposals are refused back to the model.
- No progress (#1001): the loop ends an execution as `no_progress` only on the host executor's own observation that a
  call changed nothing (`ToolResult.Unchanged`), never on what the model sees. It ends when the model makes the same
  tool call `NoProgressRepeats` (5) times in a row and each of them was observed unchanged with the same status and
  the same full-result digest.
  - "The same call" is the same tool name and byte-identical argument JSON; whitespace or key-order changes are a
    different call and reset the count.
  - The digest is SHA-256 of the tool's full, untruncated output (and its error), not the 64 KiB text the model gets,
    so results that differ only past the cut are different.
  - Only the host sets `Unchanged`, and only where the tool's semantics establish that nothing changed: `read_file`
    and `search` (read-only; not when they timed out), a `write_file` whose target already held the exact content
    (compared by digest before the write) and whose write succeeded, and a call refused before anything ran, by the
    executor or by the loop for a tool it did not offer. The write always runs in the sandbox, so a write the sandbox or
    file mode refuses, or one cancelled while it runs, is an error the model sees and resets the count. The field is not serialized and the model cannot set it.
  - A call without the observation is progress or unknown and resets the count: a write that changed the file, a
    tool with side effects that answers with a constant success, polling or waiting on a pending job. `MaxIterations`
    bounds those.
  - Only consecutive repeats count: a cycle of several calls with unchanging results still runs until `MaxIterations`.
  - A host cancellation during the call that reaches the threshold ends as `cancelled`, not `no_progress`.
  - The detail names the repeated tool and the count. The kernel result keeps usage and the whole transcript; the
    worker reports the attempt with the final text, usage and the collected diff of any workspace changes made so far
    (not the transcript), as failed with that detail as its error, like any provider failure. The remaining calls of
    that turn get no results, so the transcript is not resumed.
  - The loop never retries the execution itself; whether a failed attempt is tried again stays with the run's existing
    attempt and review-recovery bounds.
- Tools by capability (#256 K4): `read_file` and `search` (extended regular expression) for `code.search` or
  `code.write`; `write_file` only for `code.write`.
  - The model supplies only data arguments; each tool's command is fixed (`cat`, `grep -rnIE`, a fixed `sh -c` that
    writes stdin to the path).
  - Paths must be local to the worktree and never name `.git`; others are refused before anything runs.
  - Every call runs as a process in the host sandbox verification uses (`isolatedVerificationPrefix`, Seatbelt on
    macOS), with the agent's filesystem limits, under the run's process owner. A symlink in the worktree therefore
    cannot read another run's or a confidential file.
  - Output is bounded (64 KiB, truncation marked), and each call times out after 2 minutes.
  - Without the host sandbox (Linux today, #872) a native run that needs tools ends as `worker_error`; tools never run
    unconfined.
  - A native agent's writes become the attempt's committed candidate like a CLI agent's.
- Outcomes map onto existing terminations:
  - completed → `completed`;
  - rate limited or unavailable → `provider_unavailable` with the shared hold, so the attempt is not charged;
  - host cancellation → `cancelled` (`wall_clock_timeout` at the deadline);
  - repetition without progress → `no_progress` (#1001), without a readiness hold: the endpoint answered. The control
    plane treats it as it treated the `provider_exit` such a run ended with before: the same `provider_failure`
    lesson, and a review attempt ending this way is eligible for the single review recovery;
  - refused, max-tokens, other stops and other provider errors → `provider_exit`.
- Mixed versions: `no_progress` is a new wire value, and a control plane older than this change rejects a run result
  carrying it (HTTP 400, unknown termination reason).
  - Managed installations cannot mix them. One release builds both binaries from one commit
    (`internal/updater/release.go`, `BuildRelease`), the supervisor starts both from the same release directory
    (`cmd/zenchron/managed_runtime.go`, `startRelease`), and a managed control plane refuses the heartbeat of a
    worker with another protocol version or release revision (`cmd/zenchron/workers.go`, `heartbeat`, HTTP 409), so such a
    worker is never offered runs.
  - Other installations (`zenchron serve` and `zenchron-worker` started separately, or a worker on another host)
    must upgrade the control plane first. There is no negotiation: workers advertise their features to the control
    plane (`Heartbeat.Features`), but the control plane advertises nothing to workers, so a worker cannot fall back to
    `provider_exit` for an old control plane without a new protocol. On an old control plane the worker does not
    retry the refused result, and the attempt ends when its lease lapses (`expireLease`,
    `cmd/zenchron/agent_runs.go`): with a pending cancellation the run is cancelled; while the infrastructure-
    interruption bound allows, the run is queued again without charging an attempt; after that it is queued again
    until its attempts are used up, then failed as `lease_lost`. Each way the no-progress detail and the attempt's
    diff are lost. CLI-only workers never send `no_progress`.
- Usage is the providers' reported counts summed per dimension, including cache-write input
  (`cache_write_input_tokens` on the wire, #256 K0). A failed call, a negative count or cached input above
  input makes that dimension unknown, never a smaller known number. Until K0 widens the wire, a native attempt with
  unknown input or output reports no usage rather than a wrong number.

## Typed result (#256 K5)

- A native attempt returns its typed result the way every run does: as the fenced `zenchron-result` block that ends its
  final message. The worker's run path extracts and bounds it for every provider, so there is one result channel. Handoffs,
  plans and reviews read the same field whichever backend produced it.

## Progress (#256 K8)

- The loop reports each model turn (its text and reported usage) and each tool call (by name only, never its
  arguments) to an observer. The worker sends them through the run's ordinary progress feed, in the same event kinds a
  CLI run uses (`message`, `usage`, `tool`), so the run page shows a native attempt as it happens. The feed redacts and
  bounds every message as before.

## Local endpoints and capabilities (#256 K6)

- The operator authorizes model endpoints in `worker.json` `native_endpoints`. Each declares:
  - an id `local:<name>` and the protocol `openai-chat`, served by Ollama, llama.cpp server, vLLM and LM Studio;
  - an exact `base_url`, with no credentials, query or fragment;
  - a `model`, `context_window` and `max_output_tokens`;
  - `tool_calling`, and `timeout_seconds`.

  An invalid or duplicate declaration stops the worker at startup. Without declarations there are no native
  providers, so local execution is opt-in.
- The worker calls only the declared base URL, through its own transport. Tools still run in the host sandbox, and a
  model never widens either.
- Readiness comes from the endpoint's model list (`GET <base>/models` must list the declared model). It is re-probed
  on every heartbeat.
- A task whose prompt plus output cannot fit the declared context window is refused before any model call, by an
  estimate of about four bytes a token.
- Capabilities come from the declaration and the worker, never from a model:
  - tools are offered only to a `tool_calling` endpoint;
  - the worker reports `no_file_edits` when an endpoint was not declared tool-capable or the platform has no host
    sandbox;
  - a native provider reports no `sandboxed_commands`, because it has no command tool.
- The control plane treats a provider as executable when it is a coding CLI or a `local:<name>` endpoint
  (`workerapi.ExecutableProvider`). The heartbeat accepts only such ids. Each former CLI-only gate was replaced for
  the invariant it protects: runs, batches, plan units, planners, workflow assignment, the planner's profile list and
  system status.
- Plan approval and routing refuse a producer whose worker reports `no_file_edits`. Routing excludes a native provider
  from review for lacking sandboxed commands, as for any provider. An available model is not an implementer or a
  reviewer.
- A native producer must be reported by the graph's worker and able to change files; a CLI producer keeps its earlier
  behaviour.
- `tool_calling` is a trusted operator declaration. The control plane cannot check that a model really calls tools. A
  declared-capable model that ignores them produces no change and fails safely, with nothing pushed.
- Redirects from an endpoint are refused, for the probe and for model calls. The worker calls only the declared base
  URL and never re-sends a prompt elsewhere.

## Dashboard (#256 K6d)

- Settings → Integrations shows one Models card for each native endpoint the online workers report: `local:<name>`,
  with "Local model endpoint · <protocol> <model>". It shows Ready or Not ready, with the worker's reason, how many
  workers declare it, whether it can change files, and that it is never a reviewer. There is no separate native-agent
  interface, and nothing appears unless a worker declares an endpoint.
- Each worker's provider line in Settings says "cannot change files" when the worker reports `no_file_edits`.
- One rule decides which providers can run, in the dashboard as in the control plane (`src/executionProviders.ts`
  mirrors `workerapi.ExecutableProvider`). It covers queueing, agent and workflow eligibility, and planner choice, so a
  `local:<name>` profile is no longer called "no CLI adapter".
- The Agents page and the workflow builder show a `local:<name>` profile as unable to review, as routing decides:
  a review runs Git and checks, and a native endpoint runs no commands.
- Verified by `npm run test:e2e -- e2e/native-endpoints.spec.ts` at 1672×941 and 390×844 (no horizontal overflow;
  screenshots inspected).

## Outstanding

- K9, live conformance: blocked until credentials, providers and spending limits are approved.
- K7, admission-claim recovery: not applicable. Its target, the kernel's own admission store, was deliberately not
  recovered, because the control plane's run and attempt log owns admission and recovery (#902).
- Real-model acceptance against a local endpoint: run only when a suitable model is available.

See #256.

## Verification

- `go test -race ./internal/agentkernel/...`: tool round through the host executor, output bound never widened or zero,
  unoffered tools refused, call binding and truncation, missing executor, bounds and failure classes, retry allowance,
  unknown and implausible usage, host cancellation.
- `go test ./cmd/zenchron-worker -run TestNativeTools` (macOS sandbox): writes and reads land in the committed candidate;
  escaping paths and Git metadata are refused before running; a symlink cannot read another run's file; without the
  sandbox the run is refused.
- `go test ./cmd/zenchron-worker -run TestNativeHarness`: an attempt runs through the worker lifecycle with the worker's
  task prompt and reported usage; a rate limit takes the #73 path and holds the provider; a task failure ends as
  `provider_exit` without unknowable usage and without a hold; a call repeated with the loop's unchanged refusal ends as
  `no_progress` with its usage and the repeated call named, without a hold.
- `go test -race ./internal/agentkernel -run 'TestRunEndsARepetition|TestRunCounts|TestRunContinues|TestRunCancellation'`
  (#1001): calls observed unchanged with one digest end as `no_progress` at the threshold, and a first write that
  changed the file does not count; the same displayed answer without the observation (a constant-success write that
  changes the workspace, polling a pending job) continues; truncated results with different digests continue;
  interleaved calls continue; a cancellation during the last repeat ends as `cancelled`.
- `go test ./cmd/zenchron-worker -run 'TestNativeToolsRepeatedIdenticalWrites|TestNativeToolsWritesThatChange|TestNativeToolsReadsCompare|TestNativeToolsBoundTheOutput'`
  (macOS sandbox, #1001): repeated identical writes end as `no_progress` after the first and the diff keeps the edit;
  writes that change the file every time continue; reads of a file past the 64 KiB bound continue while the unseen
  tail changes and end as `no_progress` when it does not; tool output is cut at the bound.
- `go test ./cmd/zenchron-worker -run 'TestNativeToolsSameContentWriteToANonWritableTarget|TestNativeToolsWriteCancelledDuringTheWrite'`
  (macOS sandbox, #1001): a same-content write to a read-only file or to a target the sandbox denies writes to is a
  failed write, not observed unchanged; a write cancelled while it runs is an error, not observed unchanged.
- `go test ./cmd/zenchron -run TestReviewerNoProgressIsAcceptedAndRecovered`: the control plane accepts `no_progress`
  and gives a review attempt ending this way the single review recovery.
