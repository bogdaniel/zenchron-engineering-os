# Adaptive execution: choosing the team shape for an Objective

This records how an Objective's plan should choose between one producer, a sequence of producers, parallel producers
and multi-stage teams, using the existing Planner and WorkGraph contracts only (`planProposal`, `planUnit`,
`workGraph`; see [Objective orchestration](objective-orchestration.md)). It adds no gate and weakens none: every
produce unit is still independently reviewed, the integrated candidate is still reviewed and verified, and
publication rules are unchanged. The evidence is an execution-efficiency audit of the seven #279 attempts.

Agent count is not a success metric. The measure is verified, accepted change per token and per elapsed hour, with
independent assurance held constant.

## Decision

| Shape | Use when | Plan form |
|---|---|---|
| Single producer + independent assurance (default) | One responsibility, or responsibilities that touch the same files or the same contract | 1 produce, 1 review, integrate, review of the integrated candidate |
| Sequential producers | Tightly coupled work: B needs A's accepted candidate (API then UI, schema then consumer) | B `depends_on` A's review unit; B starts from A's admitted commit (#783) |
| Parallel producers | Responsibilities that share no file, no contract under change and no migration; each is reviewable alone | Independent produce/review pairs, `max_parallel` > 1, one integrate |
| Multi-stage team | Complexity justifies a design or discovery stage whose output is consumed later | Stage units joined by `depends_on`; every stage that writes is reviewed |

Choose the smallest shape that fits. Before planning, Zenchron recommends a shape from facts it has
(`recommendStrategy` in `plan_strategy.go`): at most one confirmed requirement → single; recurring merge conflicts
in the repository → sequential; two or three requirements → parallel; more → multi-stage. The planner receives the
recommendation and its reason, and the plan records it as `recommended_strategy`. A planner or operator plan whose
derived shape is larger must state `shape_reason` (which responsibilities are independent, and why) or it is refused,
at proposal and again at approval. Worker capacity is not yet a fact here, since one provider runs several units.

Every proposed plan records the shape that will actually run as `strategy` (`single`, `sequential`, `parallel`,
`multi_stage`) with `strategy_reason`, derived from its produce units and `depends_on` edges, never taken from the
planner's own claim (`plan_strategy.go`).

## Pre-dispatch validation

`planProposal.problems` already rejects malformed units, unknown or cyclic dependencies, ineligible assignments,
non-independent reviewers and a missing review of the integrated candidate (#784). Before a graph is dispatched the
plan must also hold, checked by the approver today and by `problems` or worker readiness where a mechanism exists:

1. **Completeness.** Every acceptance criterion of the Objective is owned by exactly one produce unit, and every
   produce unit is reviewed and reaches the integrate unit.
2. **Upstream dependencies.** A unit that consumes another unit's output depends on that unit's review, so it starts
   from the accepted candidate (#783).
3. **Shared-file ownership.** No two producers unordered by `depends_on` own the same path, docs included. Checked by
   `problems` (#797, #803): declared `owns` of concurrent producers must be disjoint. When a planner or operator
   proposes a plan, concurrent producers must also both declare `owns`, or the plan is refused and the planner
   orders them with `depends_on`. That rule and the shape check are re-run at approval against the current rules, so a
   plan proposed before they existed cannot bypass them. Plans compiled from a workflow are exempt until the workflow
   builder can edit a node's `owns` (the API already accepts `data.owns`), but such a compiled plan's graph runs one
   unit at a time, so unchecked producers never run in parallel.
4. **Reviewer workspace accessibility.** Every assigned worker can run Git and the declared checks inside a run
   worktree under its confinement. Today this fails at run time (#798, consequence #794).
5. **Handoff size limits.** No instruction asks for content in a handoff that does not fit 2000 bytes plus 8 notes of
   500 bytes (`work_graph_admission.go`); content that does not fit belongs in the candidate.
6. **Verification capabilities.** Each unit's acceptance checks are runnable by its assigned profile's capabilities
   on its worker (for example `tests.run` and a working `npm` for dashboard checks).

## Remediation before restart

A failure is remediated at the smallest scope that can fix it, in this order:

1. Answer the finding in the same unit (another pass).
2. Retry the unit (`retried by` state update), with the finding as context.
3. Re-plan with `from_run` (#723) so accepted candidates are admitted instead of re-produced; only the failing
   responsibility gets a fresh producer.
4. Restart the whole graph only when the plan itself is wrong in a way that invalidates accepted candidates.

`from_run` was used in none of the seven #279 attempts, although attempt 6 (`de0fb780`) had all three producers
accepted and an integrated candidate that passed verification.

## Feature diagram

```mermaid
flowchart LR
  OBJ[Objective] -- requirements, merge-conflict outcomes --> REC[recommendStrategy]
  REC -- recommended shape --> PLAN[planProposal]
  PLAN -- agent_id auto --> ROUTE[plan_routing.go: eligibility, independence, budget, then evidence]
  ROUTE --> VAL
  PLAN --> SHAPE{Independent responsibilities?}
  SHAPE -- no, or shared files --> SINGLE[Single producer]
  SHAPE -- coupled, ordered --> SEQ[Sequential producers via depends_on]
  SHAPE -- yes, disjoint files --> PAR[Parallel producers]
  SHAPE -- staged design --> MULTI[Multi-stage team]
  SINGLE --> VAL
  SEQ --> VAL
  PAR --> VAL
  MULTI --> VAL
  VAL[Pre-dispatch validation: problems, ownership, shape vs recommended, readiness; re-run at approval] -- problems --> PLAN
  VAL -- approved --> WG[workGraph]
  WG --> PROD[produce runs] --> REV[independent review]
  REV -- finding --> FIX{Smallest remediation}
  FIX -- pass or unit retry --> PROD
  FIX -- re-plan with from_run --> PLAN
  REV -- accept --> INT[integrate] --> IREV[review of integrated candidate] --> PUB[publication]
```

## Evidence: #279 execution-efficiency audit

### Method

Read-only from the canonical state files on 2026-12-08: `work-graphs.json` and its archive (graphs, plan index),
`agent-runs.json` and its archive (105 runs, `usage`, `attempt_log`, `output`), and graph messages. Tokens are
provider-reported (Codex CLI 0.173.0): input counts every turn's resent context, so it is not unique context and
cached input is not recorded. "Agent minutes" sums attempt `started_at`→`finished_at`. Categories were assigned from
messages (findings, decision requests, retries, merge-conflict findings) and run output text; output matches are
approximate. Comparison with the direct-agent baseline is in the #279 comments and not repeated here.

### Per attempt

| # | Graph | Terminal cause (from #279) | Runs | Attempts | Review runs | Findings | Unit retries | Input / output tokens | Agent min | Graph span min |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 53f768f1 | Dependent unit lacked upstream work (#783) | 13 | 18 | 9 | 7 | 1 | 13,886,543 / 98,653 | 75 | 97 |
| 2 | 40b0c401 | Completed; plan lacked integrated review (#784) | 12 | 15 | 7 | 4 | 1 | 10,362,208 / 79,158 | 48 | 40 |
| 3 | 8b3a56c2 | Review passes exhausted; false conflict (#785) | 23 | 34 | 16 | 13 | 4 | 10,527,027 / 103,473 | 98 | 503 |
| 4 | 0901e207 | Overlapping doc ownership, merge-conflict loop; false conflict | 27 | 37 | 15 | 14 | 3 | 13,832,919 / 115,784 | 90 | 265 |
| 5 | c3545756 | Plan required doc text in handoff over size limit | 6 | 9 | 4 | 5 | 0 | 5,039,722 / 36,907 | 33 | 21 |
| 6 | de0fb780 | Reviewer could not access workspace (#794) | 15 | 21 | 9 | 9 | 2 | 12,192,698 / 93,627 | 64 | 48 |
| 7 | d979c325 | Completed; candidate 5d85b109 → PR #795 | 9 | 12 | 5 | 2 | 0 | 9,030,416 / 62,210 | 53 | 43 |
| | **Total** | | **105** | **146** | **65** | **54** | **11** | **74,871,533 / 589,812** | **461** | **1,017** |

Plans: 13 revisions; 7 approved into the graphs above, 6 (revisions 1–5 and 10) never approved.

### By unit kind (all attempts)

| Kind | Runs | Input tokens | Share | Input per run |
|---|---|---|---|---|
| produce | 30 | 49,293,040 | 66% | 1.64M |
| review | 65 | 25,578,493 | 34% | 0.39M |
| integrate | 10 | 0 (no model) | 0% | — |

### Productive effort versus orchestration overhead

Productive engineering effort is taken as attempt 7, whose three producer candidates (03b3e7b6, 05b54654, fa2cc218)
were integrated as 5d85b109 and published as #795: **9.03M input (12.1%)**. Attempts 1–6, whose output did not reach
#795, are **65.84M input (87.9%)** of overhead, attributed by terminal cause:

| Overhead source | Measure |
|---|---|
| Planning | 13 plan revisions, 6 discarded; planner tokens unknown (plans written by the delegated agent outside Zenchron) |
| Repeated repository context | 127:1 input/output; stored unit prompts 59–3,683 chars and engineering context capped at 4 KiB, so nearly all input is provider-side re-reading, not Zenchron's prompt |
| Review context | 65 review runs, 25.58M input; 60 of them (23.75M) in attempts 1–6 |
| Duplicate work across attempts | Producers re-ran from scratch in every attempt: 27 produce runs, 42.09M input in attempts 1–6; `from_run` used 0 times |
| Invalid plans | Attempts 2 and 5: 15.40M input |
| Dependency handoffs | Attempt 1: 13.89M input |
| Integration conflicts | Attempt 4: 3 merge-conflict findings, 6 integrate runs; 13.83M input for the attempt |
| Reviewer / worker environment failures | 30 runs report sandbox denial (Git or npm), 25.06M input (upper bound, cross-cutting); attempt 6 lost: 12.19M |
| False conflict escalation | 2 decision requests (attempts 3 and 4), both resolved "Both apply" by the owner (#785) |
| Full-graph retries | 6 restarts; 11 unit retries inside graphs |
| Operational interruptions | ≈ 6 h sign-in expiry and ≈ 1.4 h control-plane outage (#787), per #279; inflate attempt 3's 503-min span |

### Unknowns

- Cached input tokens, provider model ids and cost: not recorded per run (#276).
- Planner tokens and supervision minutes: not instrumented.
- Within attempt 7, one review run hit the sandbox denial (1.57M input) and one producer pass followed a verification
  failure, so strictly productive effort is below 9.03M.
- Categories overlap: a run counted under environment failures also belongs to its attempt's terminal cause.

### Reconciliation with existing issues

- #54 (Planner): the decision table and validation list are inputs the planner must satisfy; no new planner.
- #57 (Repository Intelligence): Zenchron's own context is bounded (4 KiB); the measured cost is provider-side
  re-reading, which better repository context would only reduce if the provider consumed it instead of exploring.
- #276 (optimization plane): owns cache classes and cache metrics; the missing cached-input figure belongs there.
- Covered elsewhere: fixed in #783, #784 and #787 (pull requests); open issues #785 and #794 (fixes in review).
- Opened by this audit: #798 (sandbox denies Git/npm in run worktrees), #797 (plan cannot declare file ownership).
