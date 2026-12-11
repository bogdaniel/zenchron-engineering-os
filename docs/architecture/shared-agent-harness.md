# Unified engineering architecture — shared agent harness

**Status: proposed target architecture, not an implementation inventory.** The current [backend architecture](backend-architecture.md) documents the existing CLI-only execution boundary. The native API kernel and optimization capabilities below are design targets. No runtime, provider, policy, or verification behavior changes in this document.

## Agent execution at a glance

```mermaid
flowchart TD
    Z["Zenchron Engineering OS<br/>Objectives · WorkGraph · Orchestration"]
    subgraph H["Shared Agent Harness"]
        C["Shared Execution Contract<br/>Capabilities · Sessions · Dispatch · Lifecycle"]
        subgraph O["Shared Context Optimization Layer"]
            direction TB
            I["Context assembly and token budgets"] --- F["Command and tool output filtering"]
            D["Output deduplication and compaction"] --- R["Selective context retrieval"]
            T["Usage measurement and cache coordination"] --- E["Authorized raw evidence recovery"]
        end
        C <--> O
    end
    Z --> C
    O <-.-> A["Claude Code"]
    O <-.-> B["Codex CLI"]
    O <--> N["Native API agents"]
    C --> A
    C --> B
    C --> N
    classDef base fill:#334155,stroke:#94a3b8,color:#fff
    classDef harness fill:#134e4a,stroke:#2dd4bf,color:#fff
    classDef optimization fill:#365314,stroke:#bef264,color:#fff
    class Z,A,B,N base
    class C harness
    class I,F,D,R,T,E optimization
```

Dotted links denote capability-dependent integrations: an external CLI may own its internal context and tool loop. Zenchron must not claim visibility or enforcement that an adapter cannot provide. The harness applies authoritative governance rather than owning a second policy or budget system.

## Full target architecture

```mermaid
flowchart TD
    subgraph PRODUCT["Product & Experience Layer"]
        UI["Unified Dashboard — Live / Mock"]
        PW["Product Workspace"]
        STORIES["Stories & Requirements"]
        OBJ["Objectives, Tasks & Subtasks"]
        UI --> PW --> STORIES --> OBJ
    end

    subgraph ORCHESTRATION["Engineering Orchestration Layer"]
        PLANNER["Adaptive Engineering Planner"]
        WF["Versioned Workflow Registry"]
        COMPILER["Workflow Compiler"]
        SCHEDULER["Shared Scheduler"]
        WG["WorkGraph Execution Engine"]
        PLANNER <--> WF
        PLANNER --> COMPILER --> WG
        WG <--> SCHEDULER
    end

    subgraph SHARED["Shared Engineering Services — Single Authoritative Owners"]
        direction LR
        subgraph INTELLIGENCE["Engineering Intelligence"]
            CONTEXT["Context Compiler"]
            REPO["Repository Intelligence"]
            KNOWLEDGE["Persistent Knowledge"]
            LEARNING["Engineering Learning"]
        end
        subgraph COORDINATION["Coordination"]
            REGISTRY["Agent Registry"]
            ROUTING["Agent Routing"]
            COMM["Typed Agent Communication"]
            RECOVERY["Recovery Lifecycle"]
        end
        subgraph GOVERNANCE["Governance"]
            POLICY["Policy & Authorization"]
            BUDGET["Budget & Cost Accounting"]
            AUDIT["Audit & Provenance"]
        end
    end

    subgraph EXECUTION["Unified Agent Execution Layer"]
        subgraph HARNESS["Shared Agent Harness"]
            CONTRACT["Shared Agent Execution Contract"]
            CAPS["Capability Negotiation"]
            SESSION["Execution Session Management"]
            LIFECYCLE["Run Lifecycle & Cancellation"]
            DISPATCH["Unified Agent Dispatch"]
            BRIDGE["Shared Tool & Result Interface"]
            CONTRACT --> CAPS --> SESSION --> DISPATCH
            SESSION <--> LIFECYCLE

            subgraph OPTIMIZATION["Shared Context Optimization Layer"]
                OPT["Context Optimization Engine"]
                PROFILE["Role & Task Optimization Profiles"]
                INPUT["Context Assembly & Token Budgeting"]
                FILTER["Command & Tool Output Filtering"]
                DEDUP["Context Deduplication"]
                RETRIEVAL["Selective Context Retrieval"]
                COMPACT["Session Context Compaction"]
                PROMPTCACHE["Prompt Cache Coordination"]
                RECALL["Raw Evidence Recovery"]
                BACKEND["Replaceable Optimization Backends"]
                RTK["RTK OSS Adapter — Optional"]
                BUILTIN["Zenchron Native Filters"]
                PROFILE --> OPT
                OPT --> INPUT
                OPT --> FILTER
                OPT --> DEDUP
                OPT --> RETRIEVAL
                OPT --> COMPACT
                OPT --> PROMPTCACHE
                OPT --> RECALL
                FILTER --> BACKEND
                BACKEND --> RTK
                BACKEND --> BUILTIN
            end
            SESSION <--> OPT
            OPT <--> BRIDGE
            INPUT --> DISPATCH
        end

        subgraph EXTERNAL["External Agent Harness Adapters"]
            CODEX["Codex CLI"]
            CLAUDE["Claude Code"]
            OTHER["Other CLI Adapters"]
        end
        subgraph NATIVE["Native Agent Execution Kernel"]
            LOOP["Bounded Model / Tool Loop"]
            PROVIDER["Shared Model Provider Interface"]
            OPENAI["OpenAI API"]
            ANTHROPIC["Anthropic API"]
            GOOGLE["Google API"]
            LOCAL["Local Model APIs"]
            LOOP <--> PROVIDER
            PROVIDER --> OPENAI
            PROVIDER --> ANTHROPIC
            PROVIDER --> GOOGLE
            PROVIDER --> LOCAL
        end
        DISPATCH --> CODEX
        DISPATCH --> CLAUDE
        DISPATCH --> OTHER
        DISPATCH --> LOOP
        CODEX <-.->|"Supported hooks / tools"| BRIDGE
        CLAUDE <-.->|"Supported hooks / tools"| BRIDGE
        OTHER <-.->|"Adapter capabilities"| BRIDGE
        LOOP <--> BRIDGE
        OPT <-.->|"Supported request optimization"| PROVIDER
    end

    subgraph INFRA["Shared Execution Infrastructure"]
        WORKSPACE["Isolated Workspaces"]
        TOOLS["Authorized Tool Registry"]
        SANDBOX["Sandbox & Capability Enforcement"]
        GIT["Git & Candidate Management"]
        CACHE["Artifact & Dependency Cache"]
        EVIDENCE["Raw Execution Evidence Store"]
    end

    subgraph DELIVERY["Shared Assurance & Delivery"]
        CANDIDATE["Engineering Candidate"]
        REVIEW["Independent Review"]
        VERIFY["Verification Engine"]
        ENV{"Verification Environment"}
        HOST["Host-confined Verification"]
        VM["Isolated VM Verification"]
        INTEGRATE["Candidate Integration / Finalization"]
        AUTHORITY["Publication & Merge Authority"]
        PR["GitHub Pull Request"]
        ADOPT["Trusted Successor Adoption"]
        CANDIDATE --> REVIEW --> VERIFY --> ENV
        ENV --> HOST --> INTEGRATE
        ENV --> VM --> INTEGRATE
        INTEGRATE --> AUTHORITY --> PR --> ADOPT
    end

    subgraph OBSERVABILITY["Shared Observability & Evaluation"]
        TELEMETRY["Execution Telemetry"]
        USAGE["Token Usage & Cost Telemetry"]
        SAVINGS["Context Optimization Metrics"]
        EVAL["Agent & Workflow Evaluation"]
        BENCH["Performance Benchmarks"]
        REPORT["Delivery Reports"]
        TELEMETRY --> USAGE
        TELEMETRY --> SAVINGS
        TELEMETRY --> EVAL
        USAGE --> BUDGET
        SAVINGS --> EVAL
        EVAL --> BENCH
        EVAL --> REPORT
        USAGE --> REPORT
        SAVINGS --> REPORT
    end

    OBJ --> PLANNER
    ORCHESTRATION <--> SHARED
    WG --> CONTRACT
    SHARED <--> CONTRACT
    REGISTRY --> CAPS
    ROUTING --> DISPATCH
    RECOVERY <--> LIFECYCLE
    COMM <--> SESSION
    CONTEXT --> INPUT
    REPO --> RETRIEVAL
    KNOWLEDGE --> RETRIEVAL
    LEARNING --> PROFILE
    POLICY --> HARNESS
    POLICY --> SANDBOX
    BUDGET --> HARNESS
    AUDIT <--> HARNESS
    BRIDGE <--> TOOLS
    BRIDGE --> EVIDENCE
    RECALL <--> EVIDENCE
    RECALL --> BRIDGE
    EXECUTION <--> INFRA
    EXECUTION --> CANDIDATE
    EXECUTION --> TELEMETRY
    OPT --> SAVINGS
    DELIVERY --> TELEMETRY
    REVIEW -->|"Blocking finding"| COMM
    COMM -->|"Targeted remediation"| WG
    EVIDENCE -->|"Authorized full evidence"| REVIEW
    VERIFY -->|"Authoritative verification evidence"| EVIDENCE
    EVAL -->|"Performance evidence"| ROUTING
    EVAL -->|"Lessons learned"| LEARNING
    EVAL -->|"Optimization quality evidence"| OPT
    LEARNING --> KNOWLEDGE
    KNOWLEDGE --> CONTEXT
    REPO --> CONTEXT
    REPORT --> UI
    ADOPT -->|"Recalculate eligible work"| SCHEDULER

    classDef product fill:#1e3a8a,stroke:#60a5fa,color:#fff
    classDef orchestration fill:#4c1d95,stroke:#a78bfa,color:#fff
    classDef shared fill:#164e63,stroke:#22d3ee,color:#fff
    classDef execution fill:#14532d,stroke:#4ade80,color:#fff
    classDef harness fill:#134e4a,stroke:#2dd4bf,color:#fff
    classDef optimization fill:#365314,stroke:#bef264,color:#fff
    classDef infrastructure fill:#334155,stroke:#94a3b8,color:#fff
    classDef delivery fill:#78350f,stroke:#fbbf24,color:#fff
    classDef observation fill:#831843,stroke:#f472b6,color:#fff
    class UI,PW,STORIES,OBJ product
    class PLANNER,WF,COMPILER,SCHEDULER,WG orchestration
    class CONTEXT,REPO,KNOWLEDGE,LEARNING,REGISTRY,ROUTING,COMM,RECOVERY,POLICY,BUDGET,AUDIT shared
    class CONTRACT,CAPS,SESSION,LIFECYCLE,DISPATCH,BRIDGE harness
    class OPT,PROFILE,INPUT,FILTER,DEDUP,RETRIEVAL,COMPACT,PROMPTCACHE,RECALL,BACKEND,RTK,BUILTIN optimization
    class CODEX,CLAUDE,OTHER,LOOP,PROVIDER,OPENAI,ANTHROPIC,GOOGLE,LOCAL execution
    class WORKSPACE,TOOLS,SANDBOX,GIT,CACHE,EVIDENCE infrastructure
    class CANDIDATE,REVIEW,VERIFY,ENV,HOST,VM,INTEGRATE,AUTHORITY,PR,ADOPT delivery
    class TELEMETRY,USAGE,SAVINGS,EVAL,BENCH,REPORT observation
```

## Ownership and invariants

| Concern | Authoritative owner |
| --- | --- |
| Durable run state, leases, attempts and scheduling | Existing control-plane run and WorkGraph services |
| Execution sessions and adapter dispatch | Shared Agent Harness on the execution side of the existing worker contract |
| Initial engineering context | Context Compiler |
| Runtime context optimization | Shared Context Optimization Engine |
| Repository index and persistent knowledge | Repository Intelligence and Knowledge services |
| Agent selection, communication and recovery policy | Existing shared coordination services |
| Authorization, financial budgets and audit | Existing governance services |
| Tool enforcement and evidence retention | Shared execution infrastructure |
| Usage measurements and optimization estimates | Observability, feeding authoritative accounting |
| Acceptance, verification and publication | Shared assurance and delivery |

- Extend the existing worker execution contract rather than introduce another queue, lease, cancellation, or authorization implementation.
- Both CLI and API execution use the same orchestration, typed communication, evidence and delivery contracts. Native model providers implement a shared interface; they do not own independent agent orchestration.
- Optimize only authorized context. Capture authorized original evidence before lossy filtering where supported, with redaction, access controls and bounded retention. Preserve command outcomes, failures and mandatory diagnostics. Reviewers can recover full authorized diffs and verification evidence; authoritative verification never depends on compressed summaries.
- External CLI hooks are optional capabilities, not security boundaries. Unsupported observation or enforcement must be explicit. The existing worker confinement remains mandatory.
- RTK OSS is a replaceable candidate backend, subject to version pinning, license review and regression tests. The BUSL pipeline engine and proxy are outside this proposed integration.
- Keep provider-reported fresh, cached and output usage separate from estimated byte/token savings. Benchmark completion quality, missed defects and cost per correctly completed task, not compression percentage alone.
- Preserve local operation and the existing control-plane/worker trust boundary. The VM branch is a target, not a claim that VM verification is available today; see [verification VM investigation](verification-vm.md).

Related: [backend architecture](backend-architecture.md), [objective orchestration](objective-orchestration.md), [adaptive execution](adaptive-execution.md), [roadmap](roadmap.md).
