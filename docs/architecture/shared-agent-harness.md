# Unified engineering architecture — shared agent harness

**Status: proposed target architecture, not an implementation inventory.** This extends the existing
[backend architecture](backend-architecture.md), [objective orchestration](../features/objective-orchestration.md)
and [adaptive execution](adaptive-execution.md). Inventory baseline: main `5644e006` (2026-12-11), not the PR branch base. Native API
execution and runtime optimization are proposed extensions, not authorization to enable paid providers.

## Reading the architecture

- [Current architecture](current-engineering-architecture.md) describes the inspected implementation and local deployment.
- This document describes the target logical architecture; capability-dependent links and future capabilities do not imply production readiness.
- [Migration and completion](architecture-migration.md) reconciles the target with existing issues, delivered slices and acceptance gates. Epic [#880](https://github.com/bogdaniel/zenchron-engineering-os/issues/880) remains the milestone progress owner; the reconciliation is a dated snapshot, not another live tracker.
- [PR #902](https://github.com/bogdaniel/zenchron-engineering-os/pull/902) proposes the authoritative ownership map and AGENTS.md ownership rule. Once adopted, reference its map instead of maintaining competing registries; until then existing contracts and AGENTS.md govern.

## Architectural laws

- One authoritative owner per engineering responsibility and canonical record. Multiple adapters are appropriate
  for genuinely different providers, protocols and isolation environments.
- Extend existing implementations first. Replacement requires compatibility, migration, rollback and retirement;
  temporary coexistence needs a bounded exit criterion.
- The control plane owns durable lifecycle, scheduling, authority and acceptance. The worker owns bounded attempt
  execution and enforcement. No kernel, adapter, model or filter owns a second scheduler, policy or run database.
- Workflows define reusable engineering processes; runtime validation and policy enforce mandatory invariants.
- Integration is part of delivery, not deferred work. Isolated tests and merged PRs alone do not prove acceptance.
- These layers are logical boundaries, not independent deployable services. Keep the existing local deployment.

## Agent execution at a glance

```mermaid
flowchart TD
    RUN["Control plane: approved WorkGraph and fenced attempt"] --> PORT["Shared execution contract"]
    PORT --> CAP["Capability negotiation and authorized binding"]
    CTX["Existing Context Compiler"] --> PACK["Revision-bound ContextPack"]
    PACK --> OPT["Shared context optimizer"]
    BUD["Authoritative budget"] --> CAP
    BUD --> OPT
    CAP --> DISPATCH["Worker attempt execution"]
    OPT --> DISPATCH
    DISPATCH --> CLI["External CLI adapters: Codex / Claude"]
    DISPATCH --> API["Native API model/tool loop"]
    CLI <-.-> BRIDGE["Shared authorized tool and result interface"]
    API <--> BRIDGE
    BRIDGE --> TOOL["Host tool broker and sandbox"]
    BRIDGE --> RAW["Protected evidence"]
    RAW --> OPT
    OPT <-.-> CLI
    OPT <--> API
    CLI --> OBS["Normalized execution observations"]
    API --> OBS
    OBS --> RUN
```

Dotted links are capability-dependent. An external CLI may own its internal context and tool loop; do not claim
visibility or enforcement that its supported interface cannot provide. Host confinement remains mandatory.
The native harness owns one bounded model/tool loop and provider translation, not engineering orchestration.

## Full target architecture

```mermaid
flowchart TD
    subgraph PRODUCT["Product and experience"]
        UI["Unified Dashboard: Live / Mock"]
        PW["Product Workspace"]
        PE["Product Engineering Environment — scoped projection"]
        REQ["Stories / discovery / versioned requirements"]
        IMPACT["Requirement impact and revision decisions"]
        TEAM["Product configuration, team and repository bindings"]
        OBJ["Objectives / Tasks / Subtasks"]
        BACKLOG["Roadmap and approved backlog"]
        UI --> PW --> PE
        PE --> TEAM
        PW --> REQ --> OBJ --> BACKLOG
        REQ --> IMPACT
    end
    subgraph CONTROL["Existing engineering control plane"]
        ELIG["Dependency and eligibility reconciliation"]
        SELECT["Workflow binding and selection"]
        WF["Versioned workflow registry"]
        PLAN["Adaptive Planner"]
        COMPILE["Workflow compiler / plan normalization"]
        VALID["Policy, scope and plan admission"]
        DEC["Authorized decisions and delegation"]
        CAPACITY["Capacity, dependency holds and backpressure"]
        WG["Approved WorkGraph"]
        SCHED["Existing scheduler and reconciliation"]
        RUNS["Durable runs, leases, attempts and recovery"]
        ELIG --> SELECT
        WF --> SELECT
        SELECT -->|Reusable workflow| COMPILE
        SELECT -->|Planning needed| PLAN
        PLAN --> COMPILE --> VALID --> WG
        WG <--> SCHED
        SCHED <--> RUNS
        CAPACITY --> SCHED
        DEC --> VALID
    end
    subgraph SHARED["Shared engineering services"]
        REPO["Repository intelligence"]
        KNOW["Persistent engineering knowledge"]
        LEARN["Learning and regression obligations"]
        CTX["Authoritative Context Compiler"]
        PACK["Revision-bound ContextPack"]
        REG["Agent registry and routing"]
        PERSONA["Personas, profiles and versioned instruction packs"]
        POLICY["Engineering / context policy and independence"]
        TRUST["Context trust, provenance and framing"]
        ACCOUNT["Provider account and model bindings"]
        BUDGET["Budget and cost accounting"]
        MSG["Typed message admission"]
        INBOX["Durable WorkGraph messages"]
        AUDIT["Audit and provenance"]
        REPO --> CTX
        KNOW --> CTX
        LEARN --> KNOW
        TRUST --> CTX --> PACK
        POLICY --> CTX
        PERSONA --> REG
        ACCOUNT --> REG
        BUDGET --> REG
        MSG --> INBOX --> CTX
    end
    subgraph WORKER["Existing worker: shared agent harness"]
        PORT["Unified execution contract"]
        CAPS["Capability negotiation"]
        SESSION["Session binding and bounded attempt execution"]
        OPT["Shared context optimization"]
        FILTER["Native filters / optional RTK OSS adapter"]
        BRIDGE["Shared tool and typed result interface"]
        PORT --> CAPS --> SESSION
        SESSION <--> OPT
        OPT --> FILTER
        OPT <--> BRIDGE
        subgraph CLI["External harness adapters"]
            CODEX["Codex CLI"]
            CLAUDE["Claude Code"]
            OTHER["Other supported CLI adapters"]
        end
        subgraph NATIVE["Native Agent Execution Kernel"]
            LOOP["Bounded model/tool loop"]
            TRANSPORT["Authorized provider transport"]
            OPENAI["OpenAI API"]
            ANTHROPIC["Anthropic API"]
            GOOGLE["Google API"]
            LOCAL["Local model APIs"]
            LOOP <--> TRANSPORT
            TRANSPORT --> OPENAI
            TRANSPORT --> ANTHROPIC
            TRANSPORT --> GOOGLE
            TRANSPORT --> LOCAL
        end
        SESSION --> CODEX
        SESSION --> CLAUDE
        SESSION --> OTHER
        SESSION --> LOOP
        CODEX <-.-> BRIDGE
        CLAUDE <-.-> BRIDGE
        OTHER <-.-> BRIDGE
        LOOP <--> BRIDGE
        OPT <-.-> TRANSPORT
    end
    subgraph INFRA["Shared execution infrastructure"]
        CRED["Trusted credential resolution"]
        BROKER["Authorized tool broker"]
        SANDBOX["Sandbox and capability enforcement"]
        WS["Isolated workspaces"]
        GIT["Git and candidate management"]
        CACHE["Scoped artifact / dependency caches"]
        RAW["Protected execution evidence"]
        STATE["Canonical state and archive lifecycle"]
        ART["Scoped artifacts and derivative caches"]
        BROKER --> SANDBOX --> WS --> GIT
        BROKER --> RAW
        GIT --> CACHE
        RAW --> ART
        STATE --> ART
    end
    subgraph DELIVERY["Shared assurance and delivery"]
        PRODUCED["Producer candidates"]
        MID["Policy / workflow-required intermediate assurance"]
        INTEGRATE["Deterministic integration / finalization"]
        FINAL["Exact final candidate"]
        REVIEW["Independent final assurance"]
        VERIFY["Mandatory final verification"]
        ENV{"Eligible verification environment"}
        HOST["Host-confined checks"]
        VM["Isolated VM checks"]
        GATE{"All required final assurance valid?"}
        AUTH{"Current publication authorization?"}
        WAIT["Await authorized decision"]
        PUB["Governed PR publication"]
        EXT["External review and CI"]
        MERGE["Separate merge authority — person / bounded delegate"]
        TRUSTED["Merged revision and delivery reconciliation"]
        SELF{"Zenchron self-change?"}
        ADOPT["Trusted build and successor adoption"]
        DELIVERED["Reconciled engineering delivery"]
        DONE["Separate person-only business acceptance"]
        PRODUCED --> MID --> INTEGRATE --> FINAL
        FINAL --> REVIEW --> GATE
        FINAL --> VERIFY --> ENV
        ENV --> HOST --> GATE
        ENV --> VM --> GATE
        GATE -->|Yes| AUTH
        AUTH -->|Yes| PUB --> EXT
        AUTH -->|No| WAIT
        WAIT -->|Authorized| AUTH
        EXT -->|Accepted and required checks pass| MERGE --> TRUSTED
        TRUSTED --> DELIVERED --> DONE
        TRUSTED --> SELF
        SELF -->|Yes| ADOPT
    end
    subgraph INTEGRATIONS["External integration and event reconciliation"]
        GH["GitHub connector — repos / issues / PRs"]
        EVENTS["Authenticated webhooks and exact-head CI / review observations"]
        SYNC["Idempotent issue, review and delivery reconciliation"]
        GH <--> EVENTS
        EVENTS --> SYNC
    end
    subgraph OBS["Shared observability and evaluation"]
        TELEMETRY["Provider / tool / execution observations"]
        USAGE["Attempt-level usage and phase measurements"]
        SAVINGS["Context savings / cache / quality metrics"]
        EVAL["Agent, model and workflow evaluation"]
        BENCH["Comparable benchmarks"]
        DEFECT["Post-merge defects"]
        REPORT["Delivery reports"]
        TELEMETRY --> USAGE --> EVAL --> BENCH
        TELEMETRY --> SAVINGS --> EVAL
        EVAL --> REPORT
        DEFECT --> EVAL
    end
    BACKLOG --> ELIG
    OBJ --> CTX
    IMPACT --> VALID
    IMPACT --> WG
    TEAM --> SELECT
    POLICY --> VALID
    VALID --> CTX
    REG --> CAPACITY
    BUDGET --> CAPACITY
    REG --> PORT
    RUNS --> PORT
    PACK --> OPT
    ACCOUNT --> CRED --> TRANSPORT
    BUDGET --> TRANSPORT
    VALID --> BROKER
    VALID --> SANDBOX
    BRIDGE --> BROKER
    BRIDGE --> RAW
    BRIDGE --> MSG
    INBOX --> WG
    INBOX --> DEC
    TRUST --> OPT
    RAW --> OPT
    RAW --> REVIEW
    GIT --> PRODUCED
    VERIFY --> RAW
    RUNS --> STATE
    WG --> STATE
    STATE --> PE
    PUB --> GH
    SYNC --> EXT
    SYNC --> TRUSTED
    GATE -->|Invalid evidence or finding| MSG
    EXT -->|Actionable finding| MSG
    SESSION --> TELEMETRY
    TRANSPORT --> TELEMETRY
    GATE --> TELEMETRY
    USAGE --> BUDGET
    TELEMETRY --> AUDIT
    TRUSTED --> DEFECT
    EVAL --> LEARN
    EVAL --> REG
    EVAL --> SELECT
    EVAL --> OPT
    REPORT --> UI
    DELIVERED --> ELIG
    ADOPT --> ELIG
    classDef product fill:#1e3a8a,stroke:#60a5fa,color:#fff
    classDef control fill:#4c1d95,stroke:#a78bfa,color:#fff
    classDef shared fill:#164e63,stroke:#22d3ee,color:#fff
    classDef harness fill:#14532d,stroke:#4ade80,color:#fff
    classDef infra fill:#334155,stroke:#94a3b8,color:#fff
    classDef delivery fill:#78350f,stroke:#fbbf24,color:#fff
    classDef obs fill:#831843,stroke:#f472b6,color:#fff
    class UI,PW,PE,REQ,IMPACT,TEAM,OBJ,BACKLOG product
    class ELIG,SELECT,WF,PLAN,COMPILE,VALID,DEC,CAPACITY,WG,SCHED,RUNS control
    class REPO,KNOW,LEARN,CTX,PACK,REG,PERSONA,POLICY,TRUST,ACCOUNT,BUDGET,MSG,INBOX,AUDIT shared
    class PORT,CAPS,SESSION,OPT,FILTER,BRIDGE,CODEX,CLAUDE,OTHER,LOOP,TRANSPORT,OPENAI,ANTHROPIC,GOOGLE,LOCAL harness
    class CRED,BROKER,SANDBOX,WS,GIT,CACHE,RAW,STATE,ART,GH,EVENTS,SYNC infra
    class PRODUCED,MID,INTEGRATE,FINAL,REVIEW,VERIFY,ENV,HOST,VM,GATE,AUTH,WAIT,PUB,EXT,MERGE,TRUSTED,SELF,ADOPT,DELIVERED,DONE delivery
    class TELEMETRY,USAGE,SAVINGS,EVAL,BENCH,DEFECT,REPORT obs
```

The diagram depicts logical dependencies, not a fixed sequence of model calls. The final gate is conjunctive:
all applicable review and verification evidence must be valid; a single incoming edge cannot satisfy it.
Final assurance includes guarded review reuse. Final verification remains mandatory; different authorized check
groups may need different environments (including mixed host/VM). Authority waits, provider failures and stale
evidence are explicit states. Delivery and business acceptance are distinct; a self-change additionally needs
trusted successor adoption before claiming a completed self-building cycle. A GitHub merge observation alone
is not sufficient to reconcile delivery. On current main, direct merges outside Zenchron are not reconciled
as governed delivery; any future extension requires an explicit authority/evidence contract.

## Product engineering and change impact

The Product Engineering Environment is a scoped projection over canonical records, not a second product or
knowledge database (#274; release/incident references #559). Product configuration, team, design references,
repositories, objectives, requirement coverage, decisions and delivery history feed the existing compiler,
planner and dashboard.

```mermaid
flowchart TD
    S["Client story and attachments"] --> D["Discovery and clarification"]
    D --> R["Versioned requirement proposals"]
    R --> H{"Authorized confirmation"}
    H -->|Confirmed| O["Objective / Task / Subtask scope"]
    O --> P["Pinned plan and WorkGraph"]
    P --> C["Candidate and evidence"]
    R -->|Proposed change| I["Requirement impact projection"]
    I --> H
    H -->|Confirmed change| X["Invalidate affected scope / evidence per existing rules"]
    X --> P
    C --> G["Regression obligations"]
    G --> P
```

Impact analysis is read-only until an authorized revision decision; it must not invalidate work just because a
proposal exists. Requirements, policy, source, workflow, persona and instruction revisions are pinned and
rechecked at admission/dispatch as applicable. Withdrawn knowledge or incomplete dependencies can hold queued
work; running work follows existing lifecycle rules. Extend existing story/objective/WorkGraph owners rather
than introducing a separate change manager. See [Story Workspace](../features/story-workspace.md), [Objective v2](objective-v2-domain.md)
and [regression obligations](../features/regression-obligations.md).

## Cross-cutting governance, state and integrations

Identity, repository grants, engineering policy, context policy, instruction packs, profiles, personas and
delegations are different concepts. The policy owner compiles mandatory obligations and reviewer independence;
persona and versioned instructions guide behavior; profiles describe eligibility; routing ranks or selects;
the planner shapes work. None of those grants publication, merge or business acceptance authority. Human
decision and delegation records remain the source of authority. Evidence corrections are append/supersede
operations with actor, scope and exact candidate identity, not edits to history.

Capacity is likewise shared: extend the existing scheduler, worker slots, dependency holds, run limits and
budget owner. Represent provider readiness, independent verification capacity/backpressure (#282/#286), tool
and request limits, and reservation/settlement without adding a second queue or resetting budgets. Hard API
spend limits are proposed, not current CLI guarantees.

Durable state, run/graph/plan/product archives, evidence and artifacts remain distinct from derived indexes,
caches and read-only views. Keep access scope, immutable identity, completeness and restart semantics; missing
archive evidence is not an empty history. See [run capacity and archive](../features/run-capacity-and-archive.md).
A new protected evidence/artifact capability must extend these owners and explicitly define redaction, retention,
access and invalidation; current records are not proof that all raw tool output is already captured.

GitHub integration owns external repository/issue/PR operations, signed webhook admission, exact-head CI and
review observations, idempotency, external finding routing and delivery reconciliation. The worker's Git
credentials and the control plane's GitHub API credentials stay separate. See [GitHub webhooks](../features/github-webhooks.md),
[GitHub review sync](../features/github-review-sync.md) and [delivery reconciliation](../features/delivery-reconciliation.md).

## Future product lifecycle — beyond governed merge

This is a product direction, not a committed implementation scope or permission to deploy anything. #559 covers
only read-only authoritative release/incident references. Define contracts and issue owners before adding write
capabilities or separate services.

```mermaid
flowchart TD
    A["Verified / merged engineering candidate"] --> R["Release identity and approval"]
    R --> E["Development / staging / production environment references"]
    E --> D["Authorized deployment"]
    D --> V["Deployment verification and health"]
    V -->|Failure under policy| B["Authorized rollback"]
    B --> V
    V --> M["Application monitoring"]
    M --> I["Incident investigation and evidence"]
    I --> F["Product feedback / defect / change request"]
    V --> C["Client feedback and acceptance"]
    C --> F
    F --> W["Product Workspace / requirements / backlog"]
```

Application monitoring is distinct from agent-run telemetry; trusted Zenchron successor updates are distinct
from deployment of customer products. A merged PR proves neither deployment nor client acceptance. Future
environment, release, observability and incident adapters must reuse existing identity, policy, evidence,
budget and orchestration owners, with explicit external-system provenance. Do not invent a release or incident
record when an authoritative source is missing.

## Responsibility boundaries and persistence

| Concern / canonical record | Owner or existing seam |
| --- | --- |
| Product intent, work approval and workflow revisions | Existing product, objective and workflow stores |
| Plan, dependencies, message admission and runnable frontier | Existing WorkGraph services |
| Run state, leases, attempts, durable retries, cancellation authority | Existing control-plane run services (`agent_runs*.go`) |
| Bounded physical attempt, process lifetime and cancellation enforcement | Existing worker pipeline (`cli_provider.go`, `cli_adapters.go`, `cli_confinement.go`) |
| Agent/model/account eligibility, independence and routing | Existing agent registry and routing (`plan_routing.go`) |
| Revision-bound source structure, symbols and dependencies | Repository Intelligence (#57) |
| Durable engineering facts, lessons and regression obligations | Existing knowledge, learning and evaluation owners |
| Authorized context selection, retrieval, assembly and revision binding | Existing Context Compiler (`engineering_context.go`, `work_graph_context.go`) and ContextPacks |
| Runtime projection, deduplication, compaction and presentation | Shared optimization functions over authorized context (#276) |
| Provider conversation state | Worker session binding and scoped continuation artifacts; references in existing run evidence |
| Credentials and endpoint authorization | Trusted configuration/credential boundary |
| Budget, reservation and usage ledger | Existing governance/accounting owner, extended for API spend |
| Tool enforcement, candidate identity and protected artifacts | Existing worker confinement and candidate management |
| Review, verification, publication and acceptance evidence | Existing assurance and authority services |
| Usage observations, measurements and reporting | Existing telemetry, evaluation and dashboard projections |

This table describes target responsibility boundaries, not an independent current owner registry. The map proposed in [#902](https://github.com/bogdaniel/zenchron-engineering-os/pull/902) should own the canonical mapping and retirement ledger once adopted. One owner does not require one physical database. Derivative indexes, caches and sessions reference canonical
records, not a competing kernel database. Preserve immutable identity, revisions, access scope, provenance,
bounded retention and archive rules; garbage collection must respect retained evidence and withdrawals.
Schema migrations preserve historical identities, explicit unknowns and rollback compatibility. Missing required
evidence fails closed, not as empty history.

## Execution contracts and recovery

An Objective is an engineering outcome. An approved plan revision defines a WorkGraph with WorkUnits. A
WorkUnit may reference several AgentRuns; a run may have several fenced Attempts. An Attempt executes one
bounded adapter invocation with a permitted Session binding. A Session is provider conversation or continuation
state, not scheduling authority; it may span eligible attempts through supported continuation. Native API
attempts may contain many ModelRequests and ToolInvocations. Artifacts and Candidates carry runtime-observed
provenance, not model-declared acceptance.

The control plane issues one envelope: run/attempt/lease identity, pinned plan/candidate context, worker,
eligible agent/account/model binding, authorization, capabilities, deadline and remaining budget. The worker
validates it, negotiates capabilities, dispatches one adapter and reports observations through existing progress
and result paths. The adapter may settle only its bounded invocation; it cannot allocate engineering runs,
decide acceptance or reset cumulative budgets. Keep one cancellation and lease/attempt fence; late results
cannot overwrite newer attempts.

Distinguish auth, rate limit, quota, network failure, sandbox denial, candidate failure and verification failure.
Preserve accepted candidates via targeted recovery (#73). Resume only through supported eligible continuation,
revalidate scope, and reconcile uncertain mutating calls or billed requests instead of blindly replaying them.
Request-level retries do not create durable attempts or restore budget. Unavailable capability is explicit.

## Workflow selection and continuous execution

Extend #626's binding resolver: explicit subject binding, applicable ancestor defaults, product routing and
authorized workspace defaults follow existing precedence and purpose rules. Pin workflow version and subject
revision. An explicit but invalid binding is a refusal, not permission to silently choose another. Select the
smallest eligible approved process using requirements, dependencies, risk, verification capability, provider
readiness and budget. Invoke the Planner only if a reusable workflow or deterministic plan cannot satisfy the
task. Pinned guidance is not a compiled workflow. All paths use the same admission and approval. Conditional
stages and review reuse require explicit policy and supported semantics.

For #59/#880, approved backlog, dependencies, priority and bounded delegation/campaign scope determine the
runnable frontier. Extend existing scheduler reconciliation, respecting capacity, conflicts, budget,
pause/stop/revocation and external-authority waits; prevent duplicate active execution. Recalculate after merge,
acceptance or trusted successor adoption as applicable. A recorded issue is not execution permission. Blocked
work must not prevent independent work. A self-change cannot authorize its own merge or adoption; trusted
build/provenance checks, atomic adoption and rollback remain outside the candidate.

## Provider accounts, credentials and billing

Use existing agent configuration with explicit provider kind, account, model/version, capabilities, endpoint
and billing mode (subscription CLI, metered API or local). The registry and account configuration provide
eligible bindings; adapters translate provider requests and usage. Do not duplicate the agent registry.
A trusted native transport resolves scoped credential handles, validates approved endpoints (including local),
TLS/redirect rules, request bounds and cancellation, and sends only authorized context. Secrets never enter
prompts, ContextPacks, tool environments, repository code, verification guests or dashboard evidence. Untrusted
tools do not inherit API transport network access. Rotation and revocation invalidate affected bindings without
silently changing pinned runs. CLI authentication retains supported mechanisms and host confinement; do not
extract subscription credentials for direct API use.

Financial budgets are checked before requests and settled against reported usage with versioned rate cards,
currency and source; distinguish fresh/cache-read/cache-write/output/reasoning usage where applicable.
Atomically reserve a conservative upper bound against the shared budget, including in-flight requests and retries.
Refuse or require an explicit authorized exception if a hard monetary ceiling cannot be enforced. Unknown spend
is not zero. Opaque CLIs may offer only reported usage and coarse run limits. Quota handling belongs to #73.
Never silently switch subscriptions to paid APIs or widen account grants. Paid live testing needs approved
credentials and spending bounds.

## Context optimization and evidence

The trust boundary classifies policy, pinned contracts and authorized decisions separately from external
repository/issue/comment text, agent-authored prose and tool results. The optimizer must preserve framing,
provenance, access scope and authority distinctions through filtering and compaction; it never upgrades untrusted
text to instruction authority. Extend the existing shared framing helper (`work_graph_untrusted.go`, #905) to
the remaining ingress paths in #907. Framing is defense in depth, not a substitute for host enforcement. A
typed message alone is not authorization.

The existing Context Compiler selects and assembles mandatory and relevant engineering context: requirements,
contracts, repository facts, findings, decisions, knowledge and regression obligations. The optimizer transforms
authorized input and tool output by role/backend, not a second retrieval or memory system. Additional retrieval
uses the same revision-aware compiler/intelligence interfaces. Runtime compaction retains mandatory obligations
and provenance or explicitly reports insufficient capacity. Summaries are not canonical facts.

| Cache class | Validity / invalidation |
| --- | --- |
| Repository analysis | Repository identity, revision/tree, analyzer version; dirty workspace overlay separately bound |
| ContextPack | Source, subject/requirements, policy, permissions, knowledge/withdrawal, role and compiler versions |
| Retrieval result | Authorized query, source/index revisions and audience |
| Tool result | Exact arguments, tool version, workspace/environment, cache class (pure, revision-bound, TTL or never) |
| Handoff / artifact | Immutable digest, exact subject, admission state and current access scope |
| Provider prompt/KV cache | Supported provider semantics, eligible account/model and request prefix |
| Session continuation | Supported mechanism, pinned binding, permitted subject and current authority |

Check scope and revisions on cache hits; never replay uncertain side effects. Do not intercept undocumented CLI
traffic or mutate private provider session stores. Provider-reported fresh/cached/output usage is separate from
estimated byte/token savings and actual spend. Measure cache coverage, repeated context, request counts, latency,
cost and accepted outcomes; fewer bytes alone do not prove savings.

Native execution must enforce filesystem and tool isolation outside model prompts (#904, owned by #256).
Keep the existing worker confinement and run-private roots; do not weaken the CLI isolation policy to reduce
tokens. The measured Codex opening-message deny-glob overhead is documented in the final benchmark series;
prove the native tool path passes the same adversarial isolation tests without embedding host policy text in
the model request. This is a proposed native-harness acceptance gate, not implemented optimization.

Native filters and optional **RTK OSS** are interchangeable presentation adapters, not enforcement mechanisms.
The BUSL pipeline engine and proxy are outside this proposal. Pin and review dependencies and licenses before
adoption. Preserve exit status, failures, failed assertions, security diagnostics, mandatory evidence and
truncation markers. For unknown formats use authorized original output or report explicit size/capability failure,
never convert failure to success. Capture original authorized evidence before lossy transformation where supported,
redact secrets before persistence, retain provenance and make authorized full evidence recoverable. Do not promise
capture of opaque CLI internals or rerun mutating commands just to recover output. Reviewers retain relevant
source, dependency, full diff and verification access; assurance never relies on compressed summaries.

## Agent collaboration

```mermaid
flowchart LR
    CLI["External CLI adapter"] <-.-> ADMIT["Shared message admission"]
    API["Native API harness"] <--> ADMIT
    HUMAN["Authorized human"] <--> ADMIT
    ADMIT --> CHECK["Scope, provenance, exact subject and authority"]
    CHECK --> LOG["Durable WorkGraph messages"]
    LOG --> ROUTE["Authorized inbox / continuation"]
    ROUTE -.-> CLI
    ROUTE --> API
    ROUTE --> HUMAN
    LOG --> RECON["Existing WorkGraph reconciliation"]
    RECON --> QUEUE["Existing run queue"]
```

Extend #271's current messaging, not an unrestricted chat bus: handoffs, collaboration requests and responses,
findings, decision requests and authorized resolutions, state updates. Attribute sender, recipient, run, attempt
and exact subject with runtime evidence. Admit bounded typed messages on runtime-owned channels; validate
permissions at admission and delivery, persist immutable messages with supersession, deduplicate on replay and
route within authorized scope. Messages and external comments cannot grant capabilities. Human-only decisions
use existing authority resolution. Bound fan-out, payloads, continuations, retries and budgets. If an opaque CLI
cannot receive live inbox updates, use supported subsequent execution, not a fictitious live conversation.

## Assurance and delivery

Deterministically finalize before final assurance. Intermediate reviews follow the approved plan and policy.
Final review and mandatory verification bind to the exact final candidate and applicable requirements, policy
and actual environment. Reuse earlier review evidence only through the current guarded reuse contract in
[objective orchestration](../features/objective-orchestration.md): settled acceptance, identical tree, matching
reviewer configuration and mandate, no frozen confirmed requirements, no distinct integration acceptance,
no addressed finding/decision or prior final-review run that prohibits reuse. Record the reused review and enforce
its tree on publication. Otherwise run fresh independent review. No optimization skips mandatory verification.

Invalid/stale evidence returns to existing remediation/replanning. Missing publication authority is a durable wait,
not a producer defect; revalidate evidence and authority after the wait. PR publication requires its own authority;
external review and CI may produce typed exact-head findings for targeted remediation (#272). A corrected PR
requires applicable fresh assurance. Separate merge authority remains with the authorized person or bounded delegate. Current delivery reconciliation requires a recorded governed merge; a direct GitHub merge is not currently reconciled as delivery. Business acceptance is a separate person-only decision. Only a trusted merged revision
is eligible for successor adoption, and only for Zenchron self-changes. Delivery acceptance stays with its owner.

Optional vfkit verification already exists on supported Apple-silicon macOS workers (#866), as recorded in
[#815 acceptance](https://github.com/bogdaniel/zenchron-engineering-os/issues/815#issuecomment-7568585477).
Settings, product/repository overrides, selection, admission, mixed host/VM groups and environment evidence have delivered slices under #873 (#890–#898); remaining acceptance and #870/#872 hardening are open. #868, #869 and #871 are closed. Do not claim equivalent Linux confinement without proof. Verification VM isolation
is distinct from agent isolation. A required unavailable environment fails closed, never silently unconfined.
Persist candidate, environment/image/toolchain identity, selection reason, effective configuration and per-command
results through shared verification evidence.

## Historical recovery and consolidation

Use the original repository at
[`d474cfc3`](https://github.com/bogdaniel/zenchron-engineering/tree/d474cfc335c536f1eb2a9eafc99eec7c060fd063)
as implementation evidence, not a production dependency. Its
[Agent Execution Kernel](https://github.com/bogdaniel/zenchron-engineering/tree/d474cfc335c536f1eb2a9eafc99eec7c060fd063/agentkernel)
and [Gate B record](https://github.com/bogdaniel/zenchron-engineering/blob/d474cfc335c536f1eb2a9eafc99eec7c060fd063/docs/acceptance/agent-execution-kernel-gate-b.md)
show substantial isolated/offline implementation but unfinished production acceptance.

| Historical capability | Integration decision |
| --- | --- |
| Native bounded model/tool loop and OpenAI/Anthropic/local adapters | Recovered behind the existing worker seam for the loop and the local OpenAI-compatible adapter (#256 K1–K8, #910–#923). Paid API adapters remain (#275, #294, #293); re-test security (#904). |
| Capability broker, file and command tools | Recover useful primitives through current worker enforcement; no parallel authority |
| Context, intelligence, memory and routing modules | Consolidate useful algorithms into existing owners (#57, #276, #54) |
| Storage and session artifacts | Adapt to scoped evidence/artifact contracts; no competing run store or journal |
| Typed communication and admission tests | Extend current WorkGraph messaging (#271, #272) |
| Historical scheduler, runtime and authority engine | Do not import; retain current canonical implementations |

Imported #256/#275/#293/#294 describe older module, file ownership and Gate A/B assumptions. Reconcile write scopes,
dependencies, acceptance and component owners before implementing; preserve historical evidence and record a
revised plan. Do not obey an old isolated-module mandate by constructing another context, memory or routing
system. Reconcile #255 and #89 where relevant. The new OS intentionally removed a duplicate chat-completions
loop (#346); restoring it as a parallel production path is not the migration plan. Update #880's dependency
matrix rather than creating duplicate epics.

Sequence adoption: inventory current seams and overlap; agree on versioned request/result and capability
contracts; recover the smallest useful API loop/adapters; integrate with worker enforcement and canonical stores;
prove offline parity and adversarial isolation; enable bounded opt-in paid dogfood only with approved accounts
and budget; prove mixed CLI/API delivery; retire superseded paths with migration/rollback evidence.
Keep CLI defaults and historical attempts unchanged. Do not create speculative packages or services from diagrams.

## Implementation inventory and acceptance

| Responsibility | Status at baseline / documented limitation | Existing issue owners |
| --- | --- | --- |
| Product Workspace, WorkGraph, workflow bindings, CLI lifecycle | Implemented slices; existing contracts authoritative | #619, #626, #270, #54 |
| Adaptive planning, ContextPacks, knowledge, evaluation, targeted recovery | Implemented bounded slices; broader contracts and optimization remain to reconcile | #815, #57, #54, #276, #880 |
| Review reuse | Implemented under current guards, not universal review elision | #54 |
| Continuous backlog and successor loop | Bounded automatic proposal and delegated workflow execution implemented (#883); successor-linked live proof remains | #59, #269, #880 |
| Agent collaboration and external review | Existing handoffs/findings/decisions, typed result-kind enforcement and partial framing; inline/edit/delete and remaining trust paths open | #271, #272, #887–#889, #907, PR #909 |
| Provider readiness and recovery | Interruption requeue and eligible fallback delivered (#881/#896); full recovery acceptance remains | #73 |
| Native API execution and capability negotiation | Since this snapshot, K0–K8 are merged: a bounded loop with capability gates from trusted declarations and probes (#919) and opt-in local endpoints, verified offline only. Real local-model acceptance is pending; paid API (K9) is deferred. | #256, #275, #294, #293, #89, #904 |
| API accounts, credentials and monetary accounting | Proposed extensions; CLI cost may be unknown and reporting-only; #277 owns UX only | #256, #293, #276 (coordinate with existing accounting owner) |
| Runtime optimization and optional RTK | ContextPacks and guarded review reuse delivered; runtime filtering/compaction and native isolation proposed; fresh-input target not met | #276, #57, #904 |
| Verification | Optional macOS vfkit, policy/defaults, capability selection and mixed host/VM evidence delivered; acceptance and hardening remain | #866, #873, #870, #872 |
| Benchmarks, defect evidence and UI | Existing #815 corpus/surfaces, attempt phase/usage and escaped-defect records; final benchmark series preserved; further acceptance tracked | #56, #880 |

Issue references are reconciliation anchors, not assertions that imported issues are complete. Maintain the
completion matrix in the owning issues; this documentation PR does not change their scope or state.

Implementation acceptance requires:
- A mixed CLI/API approved WorkGraph with typed messages without owner relay, exact candidate lineage,
  independent assurance, required verification and governed publication. Demonstrate canonical Live evidence
  and applicable Mock parity without Mock writes. Existing CLI workflows retain behavior.
- Adversarial tests for cross-product context, endpoint/tool/credential authorization, stale leases/candidates,
  forged handoffs, revoked bindings, budget races, duplicate delivery, uncertain mutations and evidence invalidation.
- Restart/provider recovery preserving accepted work, applicable external-review remediation, and #59's separate
  continuous self-building demonstration with external merge/adoption authority and automatic next-work selection.
- Comparable direct/governed benchmarks at equivalent lifecycle/assurance boundaries; preserve unfavorable #815
  results. Distinguish fresh/cached tokens, estimates, costs, invocation counts, latency, quality and supervision.
- Independent review, exact-head CI, canonical acceptance, ownership-boundary regression tests and retirement
  of superseded implementations (or a bounded tracked exception). Report missing evidence as partial/blocked.

Related: [backend architecture](backend-architecture.md), [objective orchestration](../features/objective-orchestration.md),
[adaptive execution](adaptive-execution.md), [roadmap](roadmap.md),
[verification VM investigation](verification-vm.md), and [leverage benchmark](../features/leverage-benchmark.md).
