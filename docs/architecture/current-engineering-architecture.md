# Current engineering architecture

**Implementation snapshot: main [`5644e006`](https://github.com/bogdaniel/zenchron-engineering-os/tree/5644e006e5ec2c20b547aad4a939eb6bfa61949d), 2026-12-11.** Based on the repository tree, selected implementation files, feature contracts and delivered PRs. This is not a new live acceptance run or an exhaustive code audit. "Implemented" means a bounded implementation exists; it does not mean every parent issue or operational acceptance criterion is complete.

Read this with the existing [backend architecture](backend-architecture.md), [target architecture](shared-agent-harness.md) and [migration and completion snapshot](architecture-migration.md). Where historical documents describe an earlier limitation, use the newer implementation and feature contract as evidence, not the target diagram as proof.

## Physical deployment and trust boundaries

```mermaid
flowchart TD
    PERSON["Local operator / authorized user"] --> UI
    subgraph LOCAL["Canonical local managed installation"]
        subgraph OPS["Installation and runtime operations"]
            INSTALL["Managed installer and LaunchAgent"]
            SUP["Process supervision and diagnostics"]
            UP["Trusted-main updater and versioned release"]
            MENU["macOS companion"]
            INSTALL --> SUP
            UP --> SUP
            MENU --> SUP
        end
        subgraph CP["Go control plane — cmd/zenchron"]
            UI["One React dashboard — Live / Mock"]
            API["Authenticated API and repository access"]
            DOM["Product / story / objective / workflow / agent stores"]
            GRAPH["WorkGraph reconciliation and plan admission"]
            Q["Run queue, leases, attempts and cancellation"]
            GHA["GitHub App / token integration"]
            ST["Atomic local state and durable archives"]
            UI -->|Live only| API
            API --> DOM
            API --> GRAPH --> Q
            API --> GHA
            DOM --> ST
            GRAPH --> ST
            Q --> ST
        end
        subgraph WK["Local worker — cmd/zenchron-worker"]
            ID["Worker enrollment, stable identity, readiness"]
            CLAIM["Heartbeat / claim / progress / result"]
            RUN["Bounded attempt runner and process guard"]
            WS["Run-private worktree, Git and temporary roots"]
            CLI["Codex CLI / Claude Code"]
            V["Verification planner and evidence"]
            HOST["Confined host checks"]
            VM["Optional vfkit VM on supported macOS"]
            ID --> CLAIM --> RUN
            RUN --> WS
            RUN --> CLI
            RUN --> V
            V --> HOST
            V --> VM
        end
        SUP --> API
        SUP --> CLAIM
        CLAIM -->|"Existing workerapi contract; outbound worker calls"| API
    end
    GH["GitHub repositories, issues, PRs and CI"]
    MODELS["Provider-managed CLI sessions"]
    GHA <--> GH
    GH -->|"Signed webhooks"| GHA
    WS -->|"Worker Git credentials; run branch only"| GH
    CLI --> MODELS
    GH -->|"Trusted-main eligibility"| UP
```

- The control plane owns durable authority and engineering state. The worker performs bounded physical execution and checks its local configuration. Worker communication uses `internal/workerapi`; the diagram does not add a worker-facing inbound service.
- GitHub API credentials belong to the control plane; local Git push credentials and CLI sign-ins stay with the worker. Mock uses browser fixtures and performs no control-plane writes.
- Paid native API model execution, a universal tool broker, general runtime context filtering and RTK are **not implemented as production paths**. Codex and Claude own their internal loops. Since this snapshot, #256 K0–K8 merged (#910–#923): a bounded native loop (`internal/agentkernel`) behind the worker's provider seam, with operator-declared `local:<name>` OpenAI-compatible endpoints as the first opt-in backend. It is verified offline with scripted providers and fixtures. Real local-model acceptance is pending, and K9 paid API execution is deferred.
- Local operation is the primary acceptance scope. No multi-server or multi-tenant deployment is implied. See [managed installation](../features/local-preview.md), [worker enrollment](../features/worker-enrollment-and-project-access.md), [dashboard modes](dashboard-modes.md) and [macOS companion](../features/macos-menu-bar-companion.md). Companion and onboarding completeness remain tracked (#387, #468, #531, #544).

## Current logical engineering flow

```mermaid
flowchart TD
    S["Stories, discovery, requirements and scope revisions"] --> O["Objectives / Tasks / Subtasks"]
    O --> P["Plan proposal or bound workflow compiler"]
    B["Opt-in approved backlog"] --> P
    POL["Engineering policy, personas, profiles, instruction packs"] --> P
    ROUTE["Evidence-based routing and strategy"] --> P
    P --> A["Source, dependency, scope and authority checks"]
    A --> G["Approved WorkGraph and runnable frontier"]
    G --> Q["Existing durable run queue and fenced attempt"]
    K["Repository models, knowledge, lessons and obligations"] --> CTX["Revision-bound ContextPack"]
    CTX --> Q
    Q --> W["Local worker — existing CLI adapters"]
    W --> C["Candidate and verification evidence"]
    C --> REV["Independent review / findings"]
    REV --> INT["Deterministic integration when required"]
    INT --> FIN["Exact integrated candidate and final assurance"]
    FIN --> PUB["Authorized publication"]
    PUB --> MERGE["Governed merge — authorized person or delegate"]
    MERGE --> DEL["Delivery reconciliation"]
    DEL --> ACCEPT["Separate person-only business acceptance"]
    DEL --> B
    REV -->|"Typed findings and decisions"| G
    W -->|"Provider interruption / targeted recovery"| G
    G --> REPORT["Live reports and evaluation"]
    REPORT --> ROUTE
    REPORT --> K
    DEL --> HIST["Product Engineering Environment projection"]
    O --> HIST
    K --> HIST
```

This diagram condenses existing paths; it is not a fixed sequence for all workflows. Final review may reuse an earlier accepted review only under the exact-tree, same-mandate and other guards documented in [Objective orchestration](../features/objective-orchestration.md). Verification is not waived by review reuse. Direct GitHub merges outside Zenchron are not currently reconciled as governed delivery ([delivery reconciliation](../features/delivery-reconciliation.md)).

## Evidence-backed implementation map

| Area | Inspected implementation / contract | Boundary or limitation |
| --- | --- | --- |
| Product environment | `product_environment.go`, product team, design references, knowledge, coverage | Scoped read-only projection of existing records; release/incident sources remain open (#559) |
| Requirement revisions and impact | `story_requirement_impact.go`, story requirements, objective specification/hierarchy | Read-only impact report until authorized decision; no model-owned acceptance |
| Workflow and plan selection | `workflow_compile.go`, orchestration plan, plan strategy/routing/dispatch checks | Bound workflow compilation and adaptive planning; undeclared concurrent ownership is not assumed |
| Engineering configuration | `engineering_policy.go`, `personas.go`, `instruction_packs.go`, `context_policies.go`, `agents.go` | Versioned guidance and obligations are not grants of authority |
| Source and dependency admission | `plan_dispatch_checks.go`, orchestration source checks, `work_graph_dependency_hold.go` | Scope, ownership, withdrawn knowledge and incomplete dependency checks; held queued work is not leased |
| Backlog advancement | `backlog.go`, [approved backlog](../features/approved-backlog.md), PR #883 | Opt-in delegated bound workflow, single checkout, never-planned eligible leaves, due-date/creation order; failed plans need a person |
| Context compilation | `context_pack.go`, `work_graph_context.go`, `engineering_context.go` | Mandatory context fails closed on overflow; optional sections may be omitted with provenance; bounded in-memory reuse is not general runtime optimization |
| Agent communication and trust | WorkGraph messages; `work_graph_untrusted.go`, PRs #905/#906 | Result-kind enforcement and partial framing; #907 and PR #909 remain open |
| Run state and usage | `agent_runs.go`, `agent_run_usage.go` | Fenced attempts and cumulative reported usage; unknown cost/cache coverage stays unknown |
| Agent execution | `cli_provider.go`, `cli_adapters.go`, `cli_confinement.go`, `run_isolation.go`; behind the `agentProvider` seam, `kernel_provider.go`, `native_endpoints.go`, `native_tools.go` and `internal/agentkernel` (#256) | CLI agents, plus operator-declared `local:<name>` endpoints with confined fixed-argv tools. No paid API (K9 deferred) and no arbitrary adapter protocol. |
| Verification | `verification_settings.go`, worker `verification_plan.go`, `verification_vm*.go` | Revisioned policy, repo/product/org precedence, worker ceiling, capability-based mixed host/VM groups on supported machines; Linux/hardening open |
| Publication / merge / evidence corrections | `delivery_delegation.go`, `delegated_merge.go`, `agent_run_publication.go`, `github_merge.go` | Bounded actor-attributed delegation; distinct publication, merge, delivery, person-only acceptance |
| GitHub reconciliation | `github_webhook.go`, `github_review_findings.go`, `github_issue_reconcile.go`, `delivery_reconcile.go` | Signed events, review-body routing and governed merge delivery; inline/edit/delete review handling remains open |
| Evaluation | `agent_evaluation.go`, `escaped_defects.go`, `internal/benchmark`, `cmd/zenchron-benchmark` | Observed provider/model/role cohorts, benchmark corpus and post-merge defect records; no universal quality or savings claim |
| Managed runtime | `managed_install.go`, `managed_runtime.go`, `managed_launch_agent.go`, `system_update.go`, `internal/updater` | Local managed runtime and trusted updates; separate #59 successor-linked acceptance remains outstanding |

## Durable state and evidence lifecycle

```mermaid
flowchart TD
    OWN["Existing control-plane domain owners"] --> ACTIVE["Active atomic JSON snapshots"]
    ACTIVE -->|"Settled / archived under existing rules"| ARCH["Run / WorkGraph / plan / product archives"]
    ARCH --> IDX["Archive index and usage rollups"]
    ACTIVE --> EV["Recorded run, candidate, review, verification and authority evidence"]
    ARCH --> EV
    ACTIVE --> VIEW["Access-filtered projections"]
    IDX --> VIEW
    EV --> VIEW
    VIEW --> UI["Live dashboard and reports"]
    VIEW --> CTX["Authorized ContextPack compilation"]
```

Source: `state.go`, `control_plane_lock.go`, `agent_run_archive.go`, `archive_index_log.go`, `work_graph_archive.go`, `plan_archive.go`, `product_archive.go`, [run capacity and archive](../features/run-capacity-and-archive.md). The run archive index keeps usage for rollups; unreadable historical records are errors or explicit incomplete coverage, not missing history. There is no claim of a universal raw-output store or durable cross-graph runtime cache. Proposed session/artifact/evidence retention must extend this lifecycle.

## Authority and external events

Publication, merge, deployment, engineering delivery and business acceptance are distinct. A delegate acts under a named bounded grant, not as the granting human; engineering policies and model outputs cannot confer it. GitHub webhooks provide observations, not authority to bypass exact-head gates. See [delivery reconciliation](../features/delivery-reconciliation.md), [GitHub webhooks](../features/github-webhooks.md) and [GitHub review sync](../features/github-review-sync.md).

The source of truth for completion remains the owning issues and accepted evidence. See [migration and completion](architecture-migration.md) for what must change next.
