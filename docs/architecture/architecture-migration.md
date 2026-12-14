# Architecture migration and completion

**Reconciliation snapshot:** main [`5644e006`](https://github.com/bogdaniel/zenchron-engineering-os/tree/5644e006e5ec2c20b547aad4a939eb6bfa61949d), 2026-12-11. This is a dated evidence snapshot, not a second roadmap or live issue tracker. [#880](https://github.com/bogdaniel/zenchron-engineering-os/issues/880) owns milestone progress; its original completion matrix at `1e3715c2` predates several delivered slices. The existing issues retain their acceptance criteria. No issue is closed by this document.

See [current architecture](current-engineering-architecture.md) and [target architecture](shared-agent-harness.md). The ownership map proposed in [PR #902](https://github.com/bogdaniel/zenchron-engineering-os/pull/902) is the intended canonical mapping of owners and duplicate retirement; it was open at this snapshot.

## Reconciliation of #880

| Workstream / issue | Evidence on current main | Remaining work / acceptance |
| --- | --- | --- |
| Continuous self-building (#59) | Managed trusted updater, governed delivery reconciliation, automatic backlog proposal #883 | Canonical three-issue successor-linked demonstration, external authority, next-work selection after adoption |
| Approved backlog (#59, #269) | #883; `backlog.go` selects never-planned eligible leaves and compiles delegated workflow | Broader scope, multi-checkout support, explicit priority/cycle reporting and live acceptance; failed plans need a person |
| Execution instrumentation (#276) | #882 attempt phases; #901 cumulative usage across attempts; #819 cached usage | Provider request/tool-level coverage where supported; unknowns and costs remain explicit |
| Redundant invocations (#54, #276) | #900 guarded exact-tree final review reuse; deterministic integration and routing; #883 bound workflows avoid planner calls | Deterministic plan selection only where contracts allow; no universal planner bypass; preserve independence and mandatory verification |
| Context retrieval (#57, #276) | #839 revision-bound role-specific ContextPacks; #825 identity/size; #838 knowledge withdrawal | Existing compiler extension, cross-graph reuse with scope/invalidation, native runtime optimization; no duplicate repository index |
| External review (#272) | #886 typed routing of change requests to producer | #887 inline comments, #888 edits/deletions, #889 dashboard source labels; exact-head fresh assurance |
| Provider interruption (#73) | #881 interruption requeue; #896 eligible fallback | Full account readiness, revocation/re-authentication, uncertain billing/mutation and native parity |
| Verification policy (#873) | #890–#898 delivered slices: actual environment reporting, Settings, scope checks, capability preflight/selection, mixed groups, product defaults | Remaining end-to-end acceptance and #870/#872; do not close based solely on code presence |
| Leverage (#56) | #858 driver, #864 escaped-defect records, #899/#903 repeated series with independent final review | Preserve negative measurements; comparable mixed CLI/API dogfood and supervision/cost evidence |
| Verification hardening (#868–#872, #875) | #868/#869/#871/#875 closed; #885 module/git/environment slice, #884 dependency retry, #879 authority attribution | #870 multi-module offline dependencies remains open despite delivered slice; #872 Linux isolation remains open |

The final benchmark series in [leverage benchmark](../features/leverage-benchmark.md) records governed n=3 on three cases, with independent review of both arms. Relative to the governed baseline, model calls fell 3 to 2 (−33%); agent runs fell 4 to 3 (−25%). Fresh input fell 31.0%, 22.7%, 6.2%; wall time changed +6.4%, −26.2%, −29.4%. Neither the −40% fresh-token nor −30% time target was met on any case. The bounded cycle accepted the residual gap as measured, not as target attainment. Same-day governed execution remained 1.5–3.6× direct wall time and 2.2–3.0× fresh input. Do not equate fewer invocations or bytes with lower total cost or universal quality.

#904 records approximately 32 KB of isolation configuration embedded by Codex at the benchmark path. This is a reported local experiment, not provider-token measurement or a reason to weaken the sandbox. Native host enforcement is the next lever; RTK-style command filtering addresses a different source of overhead.

## Issue ownership and consolidation

| Responsibility | Existing work / reconciliation |
| --- | --- |
| Stable execution seam and external adapters | #275, #294, #89: align with the existing worker contract rather than a new orchestration port with independent state |
| Native API kernel and production adoption | #256, #293, #904: recover useful historical primitives, keep host-owned isolation, prove mixed delivery; historical Gate A is not current OS adoption. **Progress:** K0–K8 merged offline (#910–#923). The local-endpoint backend is opt-in. Real local-model acceptance is pending a suitable authorized endpoint; K9 paid API is deferred. |
| Runtime optimization | #276, #57, #54: one context compiler/intelligence owner; optimizer projects authorized context; optional RTK OSS, not a mandatory dependency |
| Agent communication and trust | #271, #272, #289, #907, PR #909: extend WorkGraph messages; retire duplicate prose result path under the owning issue only after compatibility proof |
| Durable execution and capacity | #270, #282, #286, #288: use existing run/WorkGraph owners; do not add independent queues or lease lifecycle |
| Provider recovery | #73: typed readiness and interruption/fallback; protect cumulative budgets and authority |
| API accounting | #256/#293/#276 coordinated with existing budget and usage owner; #277 owns experience/projections, not a separate ledger |
| Product environment and requirements | #274 closed, #626/#632 closed; #559 open for real release/incident references; #277 experience remains open |
| Operational runtime and settings | #387, #468, #531, #544, #573: reconcile remaining companion, enrollment, identity and Settings acceptance |
| Continuous delivery and self-adoption | #59/#269/#880: separate governed merge, delivery, business acceptance and trusted successor proof |

Imported issue descriptions retain old paths and contracts; they must not be used as frozen implementation instructions. In particular #256 describes historical context, intelligence, memory and routing modules as kernel responsibilities. In the new OS, those are shared engineering owners, not new kernel-owned systems. #275/#294/#293 overlap at the execution seam and need one compatible contract and retirement plan before implementation. Preserve historical evidence and revise issue scopes with owner approval; do not create replacement epics merely to reflect the diagram.

## Dependency and adoption path

```mermaid
flowchart TD
    OWN["Ownership rule and duplicate inventory — PR #902"] --> SEAM["One execution envelope / port — #275 #294"]
    SEAM --> LOOP["Minimal bounded native loop and provider translation — #256"]
    SEAM --> MSG["Typed result and message admission — #271"]
    MSG --> TRUST["Untrusted framing and forgery tests — #907"]
    LOOP --> ISOLATE["Host tool broker / existing confinement — #904"]
    TRUST --> PARITY["Offline CLI/API lifecycle and security parity"]
    ISOLATE --> PARITY
    CTX["Existing Context Compiler / intelligence — #57 #276"] --> OPT["Shared optimizer and optional RTK OSS"]
    SEAM --> OPT
    OPT --> PARITY
    REC["Provider/account recovery — #73"] --> PARITY
    COST["Authorized accounts, budget reservations, usage settlement"] --> PARITY
    VERIFY["Verification policy and remaining hardening — #873 #870 #872"] --> PARITY
    PARITY --> PAID["Explicitly approved bounded live API dogfood"]
    PAID --> MIXED["Mixed CLI/API WorkGraph and exact-candidate delivery — #293"]
    MIXED --> RETIRE["Retire superseded paths after compatibility and rollback evidence"]
    MIXED --> MEASURE["Comparable benchmark / independent assurance — #56 #880"]
    BACKLOG["Existing approved backlog / external review — #59 #269 #272"] --> SELF["Successor-linked canonical self-building — #59"]
```

The self-building proof can proceed on supported CLI agents independently of native API adoption; it is not blocked by completion of every future optimization. No dependency above authorizes API spending, provider credential changes or merge authority. The native harness should be testable offline before paid dogfood.

## Acceptance and migration safeguards

- Pin the source, execution contract, policy, requirement, workflow, persona/profile and candidate identity as applicable. Preserve existing CLI behavior and historical attempt interpretation.
- Reuse canonical run state, scheduler, WorkGraph messaging, verification and authority. New session and provider request artifacts are execution resources, not authoritative engineering records.
- Prove host confinement independently of model instructions and pass existing isolation regressions; test stale fences, credential isolation, endpoint and tool scope, cross-product data, forged messages, budget races, unknown billing and cancellation/restart.
- Test deterministic fallbacks and no silent subscription-to-paid-API transition. Recovery must not replay uncertain mutations, reset ceilings or silently change pinned identity.
- Require explicit operator approval for paid credentials, endpoints, spend caps and live tests. Report unknown usage/cost and incomplete evidence honestly.
- Demonstrate mixed provider execution under one approved graph, independent assurance, exact candidate lineage, required verification and governed publication. Demonstrate Live evidence and applicable Mock parity without Mock writes.
- Compare direct/governed arms at equivalent quality boundaries, include missed defects, actual reported usage, cache coverage, total cost where known and supervision. Preserve unfavorable results.
- Retire duplicate paths only after migration, compatibility, rollback and acceptance proof. If temporary coexistence is necessary, record its owner, deadline/exit criterion and tests under the canonical ownership map.

## Later product lifecycle

[#559](https://github.com/bogdaniel/zenchron-engineering-os/issues/559) owns a read-only projection of releases and incidents from authoritative sources, not deployment or monitoring infrastructure. The target's future environment management, deployment approval, rollback, application observability, incident investigation and customer feedback need product contracts and an issue-coverage review before new tickets are created. They are outside current harness adoption acceptance. The distinction between Zenchron's own trusted updater and customer-product deployment is mandatory.

## Documentation ownership

| Document / record | Purpose |
| --- | --- |
| Root README | Navigation and quick orientation |
| [Backend architecture](backend-architecture.md) | Existing process boundary and recorded architecture decisions |
| [Current engineering architecture](current-engineering-architecture.md) | Dated evidence-backed current implementation view |
| [Shared agent harness](shared-agent-harness.md) | Target logical architecture and contracts |
| [PR #902](https://github.com/bogdaniel/zenchron-engineering-os/pull/902) | Proposed authoritative ownership map and duplicate retirement |
| [Roadmap](roadmap.md) and [#880](https://github.com/bogdaniel/zenchron-engineering-os/issues/880) | Milestones and live acceptance progress |
| This document | Dated migration/reconciliation snapshot, not live issue state |
| AGENTS.md | Mandatory engineering rules |

Reconcile the owning issues and #880's live completion matrix after review of this snapshot. No issue scope, status or grant is changed by a documentation merge alone.
