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
  Kernel -->|"cliPrompt(command)"| Loop["agentkernel.Run<br/>internal/agentkernel/loop.go<br/>bounded turns, retries, output bound"]
  Loop -->|"Complete(ProviderRequest)"| Model["agentkernel.Provider<br/>scripted (tests); live adapters: K6/K9"]
  Loop -->|"Execute(ToolCall)"| Tools["confinedTools<br/>native_tools.go: read_file, search, write_file<br/>fixed argv, run under isolatedVerificationPrefix (Seatbelt)"]
  Kernel -->|"blocked → provider_unavailable + providerHold (#73)"| Runner
  Runner -->|"PUT …/agent-runs/{id}<br/>AgentRunResult, usage"| Control
```

## Behavior

- The runner selects a provider from one map by the profile's provider id. CLIs and native providers implement the
  same `agentProvider` interface; nothing else in the run path knows which kind ran.
- A native attempt sends the same task prompt a CLI receives (`cliPrompt`) as a single user message.
- The loop bounds model turns (`MaxIterations`), retries of retryable provider failures (`MaxRetries`, across the
  execution) and per-call output tokens (the smaller of the binding's and the host's, never zero or less).
- Only offered tools reach the host's executor; other proposals are refused back to the model.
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
  - refused, max-tokens, other stops and other provider errors → `provider_exit`.
- Usage is the providers' reported counts summed per dimension, including cache-write input
  (`cache_write_input_tokens` on the wire, #256 K0). A failed call, a negative count or cached input above
  input makes that dimension unknown, never a smaller known number. Until K0 widens the wire, a native attempt with
  unknown input or output reports no usage rather than a wrong number.

## Outstanding

K5 (typed result channel), K6 (provider kinds and
capability gates in place of `IsCLIProvider`), K7 (admission-claim recovery), K8 (streamed transcript) and K9 (live
conformance; blocked on approved credentials, providers and spending limits). See #256.

## Verification

- `go test -race ./internal/agentkernel/...`: tool round through the host executor, output bound never widened or zero,
  unoffered tools refused, call binding and truncation, missing executor, bounds and failure classes, retry allowance,
  unknown and implausible usage, host cancellation.
- `go test ./cmd/zenchron-worker -run TestNativeTools` (macOS sandbox): writes and reads land in the committed candidate;
  escaping paths and Git metadata are refused before running; a symlink cannot read another run's file; without the
  sandbox the run is refused.
- `go test ./cmd/zenchron-worker -run TestNativeHarness`: an attempt runs through the worker lifecycle with the worker's
  task prompt and reported usage; a rate limit takes the #73 path and holds the provider; a task failure ends as
  `provider_exit` without unknowable usage and without a hold.
