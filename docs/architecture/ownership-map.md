# Architectural ownership map

Each semantic responsibility has exactly one authoritative implementation (AGENTS.md §7.1). A new capability extends
the owner listed here. A replacement names the owner it retires, with its migration, compatibility and removal plan.
Every known duplicate is listed under **Duplication and retirement**, with an owning issue.

Reconciled 2026-12-11 against `main` and the historical repository `bogdaniel/zenchron-engineering@d474cfc3`, for
epic #880. The target architecture in `docs/architecture/shared-agent-harness.md` (PR #908) describes where each owner is
heading and refers to this map as the canonical registry. Where the two differ, this map records today's owner and
#908 records the target.

## Owners

| Responsibility | Authoritative owner | Notes |
|---|---|---|
| Run queue, leases, attempts | `cmd/zenchron/agent_runs.go` (agent-runs.json) | The only queue. WorkGraphs enqueue through it. |
| Scheduling of engineering work | `cmd/zenchron/work_graph_reconcile.go` (frontier, perform) | One scheduler for CLI and future native agents. |
| Planning and plan approval | `cmd/zenchron/orchestration_plan*.go` | |
| Workflow definitions | `cmd/zenchron/workflows*.go`, `workflow_compile.go` | Versioned. Role guidance belongs here (#880 follow-up), not in per-provider prompts. |
| Backlog advancement | `cmd/zenchron/backlog.go` | #59/#269. |
| Agent identities, capabilities, personas | `cmd/zenchron/agents.go`, persona records | |
| Agent, model and account eligibility, independence, routing | `cmd/zenchron/plan_routing.go`, `agent_routing.go` | The historical `agentkernel/routing` is not adopted. |
| Agent communication: handoffs, findings, decisions, collaboration | WorkGraph messages, `cmd/zenchron/work_graph*.go` (`graphMessage`) | #271 extends this. There is no separate chat or message store. |
| Decisions and authority | `cmd/zenchron/run_decision.go` and the objective/story decision paths | Only a person or delegate resolves a decision. |
| Context compilation | `cmd/zenchron/context_pack.go`, `work_graph_context.go`, `engineering_context.go` | The historical `agentkernel/context` is **not** adopted. Its token budgeting extends this compiler. |
| Runtime context projection, deduplication, compaction | Shared optimization functions over authorized context (#276) | Not a second compiler. |
| Repository intelligence and knowledge | Product repository models, knowledge records (#57, #824) | The historical `agentkernel/intelligence` and `memory` are not owners. Useful algorithms may be ported into these owners (#57, #276, #54); the modules themselves are deferred, since nothing consumes them yet. |
| Policy, authorization, delegation | Access and delegation records (`plan_delegation.go`, delivery delegation) | |
| Verification contract | `cmd/zenchron-worker/verification*.go`, the policy in `cmd/zenchron/verification_settings.go` | One contract for host, VM and mixed runs. |
| Candidate lifecycle and publication | `agent_run_results.go`, `agent_run_publication.go`, review reuse (`work_graph_review_reuse.go`) | |
| Recovery | `work_graph_recovery_plan.go`, attempt and interruption accounting in `agent_runs.go` | |
| Provider execution | `cmd/zenchron-worker` `cliProvider` (Codex, Claude Code) | The native harness (#256) becomes a second implementation behind one worker-local seam (K2). It owns only bounded model and tool execution and provider API calls. |
| Usage and cost accounting, budget | `workerapi.Usage` per attempt, `agentRun.totalUsage()`, routing budgets (`agent_routing.go`), the delivery report | One accounting path for CLI and API runs, extended for API spend. The kernel's usage semantics extend it (K0). #277 owns presentation only. |
| Credentials and endpoint authorization | Worker-side trusted configuration; no stored credential is read by the control plane | API credentials are not configured: K9 is blocked pending owner approval of credentials, providers and spending limits. |
| Provider conversation state | Worker session binding for the attempt; references in run evidence | No competing transcript store. |
| Review, verification, publication and acceptance evidence | Assurance and authority services (candidate lifecycle, verification, delivery delegation) | |
| Evaluation and benchmarks | `internal/benchmark`, `cmd/zenchron-benchmark`, `agent_evaluation.go` | |
| Dashboard projections | `dashboard/` (React), served by the control plane | One dashboard. New fields are additive. |

## Duplication and retirement

| Duplicate | Status | Owning issue | Plan |
|---|---|---|---|
| Historical `agentkernel/context.Compile` and the current ContextPack | Not imported | #256 | Port per-provider token estimation into `context_pack.go`. Do not vendor the compiler as a second owner. |
| Historical SQLite message store and the current WorkGraph state file | Not imported | #271 | Enforce insert-only and supersede semantics on `graph.Messages`. |
| Historical `execution.Port` and the current `AgentRunCommand`/`AgentRunResult` plus `cliProvider` | Not imported | #256 | The worker-local seam (K2) maps the port onto the existing contract. |
| Fenced `unitResult` prose parsing and a typed result slot | Prose parsing in use; slot not built | #271 (C5) | A typed `messages` member on `AgentRunResult` replaces parsing. Prose parsing is retired after one release of coexistence. |
| Historical kernel `storage` and session artifacts and the current run store | Not imported | #256 | Adapt to scoped evidence references in run records; no second run store or journal. |
| Historical scheduler, runtime and authority engine | Not imported | — | Current owners are retained. |
| Historical chat-completions loop removed by #346 | Retired | — | Not restored as a parallel production path. The native harness (#256) is the only API loop. |

## Rule for every change

Before building, name the owner above. If the change adds a second implementation of a listed responsibility,
either extend the owner instead, or add a row to **Duplication and retirement** with its issue and removal criteria
in the same PR.
