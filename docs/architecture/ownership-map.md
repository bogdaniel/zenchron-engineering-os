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
| Agent, model and account eligibility, independence, routing | `cmd/zenchron/plan_routing.go`, `agent_routing.go` | The historical `agentkernel/routing` is not adopted. The independence *evaluation* moves to Chronwarden (see **Portable assurance semantics**); routing, eligibility and identity discovery stay here. |
| Agent communication: handoffs, findings, decisions, collaboration | WorkGraph messages, `cmd/zenchron/work_graph*.go` (`graphMessage`) | #271 extends this. There is no separate chat or message store. |
| Decisions and authority | `cmd/zenchron/run_decision.go` and the objective/story decision paths | Only a person or delegate resolves a decision. |
| Context compilation | `cmd/zenchron/context_pack.go`, `work_graph_context.go`, `engineering_context.go` | The historical `agentkernel/context` is **not** adopted. Its token budgeting extends this compiler. |
| Runtime context projection, deduplication, compaction | Shared optimization functions over authorized context (#276) | Not a second compiler. |
| Repository intelligence and knowledge | Product repository models, knowledge records (#57, #824) | The historical `agentkernel/intelligence` and `memory` are not owners. Useful algorithms may be ported into these owners (#57, #276, #54); the modules themselves are deferred, since nothing consumes them yet. |
| Policy, authorization, delegation | Access and delegation records (`plan_delegation.go`, delivery delegation) | |
| Verification contract | `cmd/zenchron-worker/verification*.go`, the policy in `cmd/zenchron/verification_settings.go` | One contract for host, VM and mixed runs. Protected execution stays here; risk classification and strategy semantics belong to Chronwarden (see below). |
| Candidate lifecycle and publication | `agent_run_results.go`, `agent_run_publication.go`, review reuse (`work_graph_review_reuse.go`) | |
| Recovery | `work_graph_recovery_plan.go`, attempt and interruption accounting in `agent_runs.go` | |
| Provider execution | `cmd/zenchron-worker` `agentProvider` seam: `cliProvider` (Codex, Claude Code) and `kernelProvider` (#256 K2, #911) | `internal/agentkernel` owns only the bounded model and tool loop and provider translation. Its first backend is operator-declared `local:<name>` endpoints (K6, #917–#921). Both implementations share the run path, result extraction, usage and provider holds. |
| Usage and cost accounting, budget | `workerapi.Usage` per attempt, `agentRun.totalUsage()`, routing budgets (`agent_routing.go`), the delivery report | One accounting path for CLI and native runs. The kernel's usage semantics extend it (K0, #913: cache-write tokens, validated). It is extended for API spend only when K9 is authorized. #277 owns presentation only. |
| Credentials and endpoint authorization | Worker-side trusted configuration (`worker.json` `native_endpoints` for local endpoints); no stored credential is read by the control plane | Local endpoints are opt-in: exact base URL, redirects refused, capabilities from the declaration and probe. API credentials are not configured; K9 is deferred pending owner approval of credentials, providers and spending limits. |
| Provider conversation state | Worker session binding for the attempt; references in run evidence | No competing transcript store. |
| Review, verification, publication and acceptance evidence | Assurance and authority services (candidate lifecycle, verification, delivery delegation) | Host side: authenticated evidence admission, persistence and publication. Classification of admitted evidence belongs to Chronwarden (see below). |
| Evaluation and benchmarks | `internal/benchmark`, `cmd/zenchron-benchmark`, `agent_evaluation.go` | Reviewer evaluation scoring and its corpus and label contracts belong to Chronwarden (see below); campaign orchestration and telemetry stay here. |
| Dashboard projections | `dashboard/` (React), served by the control plane | One dashboard. New fields are additive. |

## Portable assurance semantics (Chronwarden)

Owner direction of 2026-12-15, mapped in Chronwarden ADR 0002 (proposed in bogdaniel/chronwarden#66 for issue #23, not yet merged). Chronwarden
(`bogdaniel/chronwarden`) is the semantic owner of the portable capabilities below: pure decisions over facts the OS
has already admitted, exchanged over the versioned `chronwarden/1` subprocess protocol. It evaluates supplied,
versioned assurance obligations and never grants organizational authority. The OS is the host owner of persistence,
authenticated evidence admission, protected execution, organizational policy compilation and authorization,
enforcement, GitHub side effects, and dashboard rendering of admitted results.

Today Chronwarden has only `ReviewSubject` validation, `Classification`, `EvidenceKind`, the `decide`
reconciliation and the `chronwarden/1` protocol with its version handshake; every issue marked planned below is unbuilt. No OS entry point calls Chronwarden yet: the Go host
client is draft PR #1053, and the pinned binary and call sites are #1038. Issue numbers below are in
`bogdaniel/chronwarden`.

| Capability | Semantic owner (Chronwarden) | OS host owner keeps |
|---|---|---|
| Finding reconciliation | `decide` in `chronwarden-core` `review.rs` (exists, not yet called by the OS) | Collecting admitted findings and carried obligations, gates. The #731/#785 cross-pass WorkGraph escalation stays in Go (`work_graph_contradictions.go`); Chronwarden claims no parity with it. |
| Evidence classification | #31 (receipt origins, per-commit disproof, person-observed evidence), #34 (CI check outcomes); planned | Receipt validation, provenance and admission; the dashboard renders admitted classifications only. |
| Finding obligations lifecycle | #32; planned | Obligation persistence in WorkGraph messages, exact-subject admission of finding evidence, enforcement hooks in publication and delegated merge. |
| External assumption semantics | #33 (contract source, consequence, verdict rules); planned | Storage, environmental observations, revalidation scheduling. No authoritative Go assumption schema before #33. |
| Reviewer independence evaluation | #25, extending #9; planned | Authenticated identity discovery, provider eligibility, role admission, lineage walking. |
| Risk and impact classification, verification strategy | #30 (impact), #35 (strategy and mutation guard verdict); planned | Reading the exact candidate's diff, protected execution of checks and mutants, sandbox, settings, admission, enforcement. |
| Reviewer evaluation scoring | #43 (scorer, corpus and label schema), #44 (held-out label custody), #45 (shadow comparison); planned | Campaign orchestration and telemetry. Genuine held-out labels live outside both repositories. |
| Assurance engine: role execution plan and result admission through host ports | #49; planned | WorkGraph stays the only scheduler; the host executes every role. |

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
| `engineering_policy.go` `vendorFamily` and per-dimension `independent` and Chronwarden independence evaluation | On `main`, authoritative in Go; Chronwarden side planned | OS #1038; Chronwarden #25 | Retire the evaluation when the Chronwarden response contract for #25 is released and pinned through #1038 and shared fixtures pass on both. Keep identity discovery and eligibility in Go. |
| Go copies of portable semantics on held draft PRs: `isObligation`, `openObligations`, `findingObligationProblem` (#1087); `subjectClasses`, `receiptClass`, `criterionEvidenceClass` (#1101); `classifyCheck`, `checkClass.nextAction` (#1095); `assumptionProblem` and the assumption verdict rule (#1085); `differs`, `reviewerProblems` (#1097); `ClassifyChange` and the mutation guard decision (#1096); `ScoreReviews` and corpus/label validation (#1094) | Draft PRs only, not on `main`; held, not for merge as structured | OS #1038; Chronwarden #32, #31, #34, #33, #25, #30, #35, #43 | Split each PR: host half stays in the OS, semantics move to the named Chronwarden issue. A Go copy that must land first is fail-closed, reviewed and retired when the Chronwarden response contract for it is released and pinned through #1038 and shared fixtures pass on both. |
| Decision re-derivation in the Go host client (`Review.admits`, `Review.clears`, `Decision.consistent`) and Chronwarden `decide` | Draft PR #1053 only, not on `main` | #1038 | Retire when the Chronwarden response contract is released and pinned through #1038. Structural validation, exact-subject checks and rejection of malformed, mismatched or unauthorized responses stay in Go. |

## Rule for every change

Before building, name the owner above. If the change adds a second implementation of a listed responsibility,
either extend the owner instead, or add a row to **Duplication and retirement** with its issue and removal criteria
in the same PR.
