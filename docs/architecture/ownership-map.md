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
| Provider execution | `cmd/zenchron-worker` `agentProvider` seam: `cliProvider` (Codex, Claude Code) and `kernelProvider` (#256 K2, #911) | `internal/agentkernel` owns only the bounded model and tool loop and provider translation. Its first backend is operator-declared `local:<name>` endpoints (K6, #917–#921). Both implementations share the run path, result extraction, usage and provider holds. |
| Usage and cost accounting, budget | `workerapi.Usage` per attempt, `agentRun.totalUsage()`, routing budgets (`agent_routing.go`), the delivery report | One accounting path for CLI and native runs. The kernel's usage semantics extend it (K0, #913: cache-write tokens, validated). It is extended for API spend only when K9 is authorized. #277 owns presentation only. |
| Credentials and endpoint authorization | Worker-side trusted configuration (`worker.json` `native_endpoints` for local endpoints); no stored credential is read by the control plane | Local endpoints are opt-in: exact base URL, redirects refused, capabilities from the declaration and probe. API credentials are not configured; K9 is deferred pending owner approval of credentials, providers and spending limits. |
| Provider conversation state | Worker session binding for the attempt; references in run evidence | No competing transcript store. |
| Finding obligations and their resolution evidence | WorkGraph messages and origins (`work_graph_chronwarden.go` `obligationOrigin`, `obligationReview`), the gate (`work_graph_findings.go` `findingObligationProblem`) and the decision seam (`work_graph_obligation_decision.go`) | #1025, #1087. Zenchron keeps persistence, lineage and the publication gate; Chronwarden owns clearance. The clearance Go path (`openObligations`, evidence-based clearance) is retired; the production decider is not wired yet (see `docs/features/finding-obligations.md`). `runEvidence.Findings` stays recorded but clears nothing. #1041 owns reconciling duplicate and complementary findings. |
| Finding evidence classes and review outcomes | `evidence_classes.go`, derived from WorkGraph messages, `runEvidence` and worker attempt receipts | #1022. Derived, never stored; severity and blocking stay separate. The tokens are #1003 §19's; #1037 owns the portable finding/evidence schema and adopts them, or migrates this derivation when it lands (no second store meanwhile). #1041 owns reconciliation; Chronwarden evaluates only. |
| Review, verification, publication and acceptance evidence | Assurance and authority services (candidate lifecycle, verification, delivery delegation) | |
| Portable review semantics (subjects, findings, obligation evaluation) | Chronwarden, a separate repository (`bogdaniel/chronwarden`, #1037); host client `internal/chronwarden` | Candidate, not accepted. Chronwarden owns the Rust core, the `chronwarden/1` protocol and its canonical fixtures; this repository keeps only the Go client, tested against fixtures pinned in `internal/chronwarden/testdata/SOURCE`, and will consume a pinned, verified release binary (#1038). `internal/chronwarden` owns verified execution of that binary (`Open`, re-verified before every run; see `docs/features/chronwarden-host-adapter.md`). No production path calls the client yet. Go `work_graph_contradictions.go` (#731/#785) and the rest of the Go review code stay authoritative until #1038 migrates each entry point with a retirement row and shared parity fixtures. |
| Frozen oracle artifacts: independent test and counterexample bytes, intent, version, author, finalizer, digest | `cmd/zenchron/frozen_oracles.go`, routes in `frozen_oracle_routes.go` (state `agent-runs.json.oracles`) | #1040. One store: protected execution (#1023) and promotion into maintained tests resolve oracles here and never keep a copy. Disposition (promoted, duplicate, fixture-only, sensitive, invalid, not-applicable, awaiting-authority) is recorded here as an append-only history; importing a promoted test into a pull request is outstanding. |
| Independent execution expectations, captured artifacts and receipts | `cmd/zenchron/independent_execution_*.go` (state `agent-runs.json.execution-receipts`) | #1023. Chronwarden owns portable receipt semantics; Zenchron authenticates and admits the evidence. |
| Evaluation and benchmarks | `internal/benchmark`, `cmd/zenchron-benchmark`, `agent_evaluation.go` | |
| Dashboard projections | `dashboard/` (React), served by the control plane | One dashboard. New fields are additive. |

## Duplication and retirement

| Duplicate | Status | Owning issue | Plan |
|---|---|---|---|
| Historical `agentkernel/context.Compile` and the current ContextPack | Not imported | #256 | Port per-provider token estimation into `context_pack.go`. Do not vendor the compiler as a second owner. |
| Historical SQLite message store and the current WorkGraph state file | Not imported | #271 | Enforce insert-only and supersede semantics on `graph.Messages`. |
| Historical `execution.Port` and the current `AgentRunCommand`/`AgentRunResult` plus `cliProvider` | Retired by mapping (K1 #910, K2 #911) | #256 | The loop, adapter contract and usage semantics were recovered selectively. The port was not imported: the worker-local `agentProvider` seam maps it onto the existing contract. |
| Fenced `unitResult` prose parsing and a typed result slot | Prose parsing in use; slot not built | #271 (C5) | A typed `messages` member on `AgentRunResult` replaces parsing. Prose parsing is retired after one release of coexistence. |
| Historical kernel `storage` and session artifacts and the current run store | Not imported | #256 | Adapt to scoped evidence references in run records; no second run store or journal. K7 (admission-claim recovery) is not applicable for this reason: the control plane's attempt log owns admission. |
| Historical scheduler, runtime and authority engine | Not imported | — | Current owners are retained. |
| Historical chat-completions loop removed by #346 | Retired | — | Not restored as a parallel production path. The native harness (#256) is the only API loop. |

## Rule for every change

Before building, name the owner above. If the change adds a second implementation of a listed responsibility,
either extend the owner instead, or add a row to **Duplication and retirement** with its issue and removal criteria
in the same PR.
