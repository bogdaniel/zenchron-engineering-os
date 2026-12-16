# Approved backlog execution

A person can let Zenchron carry an approved backlog forward without choosing each next item (#59, #269). This is an
opt-in on the existing plan-approval delegation: `advance_backlog` with `max_active_items`. Under it, every worker
claim proposes the highest-priority work item that is unblocked and has never been planned, by compiling its delegated
workflow. The existing delegated approval then starts the item's WorkGraph. When an authorized merge delivers an item,
delivery reconciliation marks it completed, and its dependents become eligible on the next pass. Publication and
merges keep their own authority; this feature selects and proposes work only.

## Feature diagram

```mermaid
flowchart LR
  Person[Person] -->|"PUT /api/v1/products/{id}/delegation<br/>advance_backlog, max_active_items"| Delegation[(products.json / objectives.json delegation)]
  Worker[Worker] -->|"POST /api/v1/workers/{id}/agent-runs/claim"| Claim[agent_runs.go claim]
  Claim --> Advance[backlog.go advanceBacklog<br/>one pass at a time]
  Advance -->|reads| Items[(objectives.json: leaf items, depends_on, due dates, status)]
  Advance -->|reads| Plans[(work-graphs.json: plans, graphs)]
  Advance -->|"eligible, within max_active_items and max_runs_per_month"| Propose["proposePlan as the delegating person<br/>(compiled delegated workflow)"]
  Propose -->|auto_proposed_by| Plans
  Claim --> Approve[plan_delegation.go approveDelegated]
  Approve -->|source check, then WorkGraph| Graph[WorkGraph execution, review, integration]
  Graph --> Publish[Governed publication: its own authority]
  Publish --> Merge[Authorized merge: person or delivery delegation]
  Merge --> Reconcile[delivery_reconcile.go]
  Reconcile -->|"status completed"| Items
  UI[Product Workspace → Configuration<br/>ProductDelegation.tsx, ProductBacklog.tsx] -->|"GET /api/v1/products/{id}/backlog"| Backlog[backlog.go listBacklog]
  Backlog -->|reads| Items
  Backlog -->|reads| Plans
  Advance -->|"monthlyRunLimit, fresh before each proposal"| Runs[(agent runs of the product, this UTC month)]
  Backlog -->|"monthlyRunLimit"| Runs
  Approve -->|monthlyRunLimit| Runs
```

## Behavior

- Scope: leaf work items (items with no children) whose effective delegation has `advance_backlog` set. The effective
  delegation is the nearest one on the item or its ancestors, otherwise the product's. Recording an item, importing
  an issue or having a plan-approval delegation authorizes nothing. `advance_backlog` requires `max_active_items` (1
  to 20), and the reverse.
- States, computed on every pass from durable records. A refused automatic proposal is the one in-memory exception: the
  item is deferred and retried five minutes later, or on the first pass after a restart. The refusal text was produced
  with the delegating person's rights, so only that person (or the local operator) sees it. Other viewers see that a
  proposal was refused and when it is retried.
  - `completed`
  - `active`: a plan is planning, proposed, executing, or completed and waiting for publication and an authorized
    merge.
  - `blocked`: a dependency is not completed.
  - `deferred`: the reason is stated, for example the delegation is paused, it names several checkouts, the item's
    workflow is not delegated, the last automatic proposal was refused, the product has used the delegation's
    monthly run limit (shown as "used of limit"), or the delegation has reached `max_active_items` (shown as "active
    of limit").
  - `needs_person`: the latest plan failed, was cancelled, is invalid or was archived unfinished.
  - `eligible`
- Selection order: due date (undated last), then creation time, then id. An eligible item is proposed only while its
  delegation has fewer than `max_active_items` active items and the product is under `max_runs_per_month`. The run limit is checked again right before each proposal, because a
  run can start after the pass classified the item. A blocked item never holds back unrelated eligible items.
- Only never-planned items are proposed automatically. A failed or cancelled plan waits for a person, through
  recovery or a new plan, so there is no automatic retry loop. Passes are serialized, so concurrent claims never
  propose an item twice.
- The proposal is the ordinary `POST /api/v1/objectives/{id}/plans`, made as the delegating person with that
  person's current access. It compiles the item's bound workflow (no planner model call) on the delegation's single
  checkout. Approval stays with `approveDelegated` and every limit and check of the delegation.
- Pausing or revoking the delegation stops new proposals at the next pass. Work already approved continues under the
  existing cancellation controls.

Outstanding under #59: the live three-issue self-building demonstration, successor adoption after merge, explicit
priorities beyond due date, several checkouts per scope, and dependency-cycle reporting in the backlog view.

## Verification

- `go test ./cmd/zenchron -run 'TestApprovedBacklogAdvancesInPriorityOrderAndUnblocksDependents|TestBacklogLeavesFailedPlansToAPerson|TestBacklogReportsTheMonthlyRunLimit|TestBacklogReportsTheActiveItemLimit' -count=1`
  covers:
  - nothing is selected without the opt-in;
  - limit validation;
  - priority order and the active-item limit;
  - no duplicate proposal;
  - a dependent selected after its dependency completes;
  - an item held back by the monthly run limit or `max_active_items` is deferred with that reason and proposed once the
    limit is raised (`TestBacklogReportsTheMonthlyRunLimit`, `TestBacklogReportsTheActiveItemLimit`);
  - the claim carrying the proposal through delegated approval to the first build;
  - the planned-state mapping.
- `cd dashboard && npm run test:e2e -- e2e/product-delegation.spec.ts` drives the Live delegation editor against the
  isolated control plane. It enables backlog advancement and sees a real task listed with its reason at desktop and
  mobile widths, and it covers the error state with Retry.
