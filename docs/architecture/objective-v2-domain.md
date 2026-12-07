# ADR: Objective v2 domain contracts and hierarchy (#620)

Status: accepted for slice A of epic #619. Implemented: work-item kinds, structural hierarchy, revisions, legacy
migration, typed `depends_on` links and their dashboard editing (#624). Outstanding (owned by later slices): Story and
Requirement records (#621, #622), a dedicated backlog view (#624), workflow bindings (#626), GitHub mappings (#628), evidence rollups (#630).

## Decision

Objective, Task and Subtask are one record type in the existing objective store, distinguished by `kind`. They share
identity, product scope, visibility, persistence and the `/api/v1/objectives` API. No second task system, store,
scheduler or authority model is introduced.

```mermaid
flowchart LR
  Product -->|scopes| Objective
  Objective -->|parent_id| Objective
  Objective -->|parent_id| Task
  Task -->|parent_id| Subtask
  Subtask -->|parent_id| Subtask
  Objective -->|existing direct path| Plan[Engineering plan] --> WorkGraph --> WorkUnit
```

- `kind`: `objective` (default), `task`, `subtask`. Fixed at creation.
- `parent_id`: the single structural parent. Objectives and Tasks may sit under an Objective or stand alone; Subtasks
  require a Task or Subtask parent. Subtasks are persistent decomposition, never WorkUnits.
- Parent and child share `product_id`. Changing a product while children remain in the old one is rejected.
- Cycles, self-parenting and trees deeper than 8 levels are rejected.
- `revision` starts at 1 and increments on every successful PATCH. A PATCH carrying `expected_revision` that does not
  match is rejected with HTTP 409; without it, writes keep the previous last-writer-wins behavior for existing callers.
- Visibility follows the existing product grant (`objectiveStore.visible`); an invisible parent is reported like a
  missing one.

`depends_on` is separate from hierarchy: same product, distinct, visible, acyclic, at most 50. A product move that
would split an item from a child, a dependent or a related item is rejected. `related` links items of the same product
that inform each other without ordering delivery: distinct, visible, never the item itself, with no cycle rule, and not
a scope change (#620, #624; `TestRelatedWorkItemsLinkWithoutOrdering`). Many-to-many
Story/Requirement provenance lands with #621/#622 and references work items by ID.

## Workflow binding (#626)

An item may carry `workflow_id`. When a plan is proposed without an explicit workflow or manual plan, the control plane
uses the nearest binding walking from the item up its parents (Task or Subtask, then parent Objectives), then the
product's default workflow, and otherwise proposes no compiled plan. The plan records `workflow_source` (for example
`objective "Checkout"` or `product default`) beside the pinned `workflow_version`, so later workflow edits never change
an approved or running plan. A binding that names a workflow that is not saved fails the proposal with an error naming
the binding's owner. It never falls back to a lower-precedence workflow. Policy, review, budget and authority checks
apply exactly as for any other plan. A plan records the item revision it was proposed against;
approval is refused when the item was edited since, or when the workflow its binding resolves to has changed (an
explicit workflow request is not re-resolved). Plans proposed before this field existed carry no revision and are
approved under the earlier rules.

Workflows carry a fixed **scope** (#625): `engineering` (the default; older records without a scope read as
engineering), `discovery`, `decomposition` or `acceptance`. Product defaults, item bindings and plan compilation
accept only engineering workflows; using another scope there is an error, not a fallback. Non-engineering scopes exist
for the agent passes that do not produce code. Discovery and decomposition requests take an optional `workflow_id` of
the matching scope; its guidance and version are pinned on the pass and given to the agent. An acceptance-scope
workflow can steer the advisory AI acceptance check.

## Authority boundaries

Each step reuses an existing authority check; none implies the next. Product visibility (`product.visible`) gates
every read and write of product records. GitHub repository grants (`access.allows`) gate every repository action.

| Step | Who decides | What it may do | What it never does |
|---|---|---|---|
| Story entry (#621) | Any caller who can see the product | Append client material | Edit or delete earlier entries |
| Requirement discovery (#622) | Read-only agent run, requested by a person | Propose requirements and questions | Confirm a requirement, change files |
| Requirement confirmation | A person, on the revision read | Mark confirmed or rejected | — |
| Objective proposal approval (#623) | A person, on the revision read | Create the Objective or Task with pinned requirement revisions | Dispatch work |
| Decomposition (#627) | Read-only agent run within an existing Objective | Add Tasks and Subtasks to that Objective | Create external records, dispatch work |
| GitHub issue link or create (#628) | A local or signed-in person with repository access | Publish the item's title and description | Publish stories, requirements or attachments; accept work |
| Plan approval | Existing plan approval by a person, or delegated approval (#629) | Start one WorkGraph per item | Publish or merge outside existing gates |
| Delegated plan approval (#629) | A person with access to every repository of the product sets a Product or Objective delegation; manual is the default | Approve, through the ordinary approval path and under the delegator's current access, only plans compiled from delegated engineering workflows, using delegated agents and checkouts, within concurrency, per-item and monthly run limits; legacy plans without a revision binding, stale requirements and paused or revoked delegations fail closed | Approve Objectives or proposals, review, publish, merge or accept |
| Publication and merge | Existing governed publication and merge authority | Unchanged | — |
| Acceptance (#630) | A person, on the revision read, after all descendants complete | Record acceptance | Follow automatically from merged PRs or closed issues |

## Migration and rollback

Records written before v2 load with `kind=objective`, `revision=1` and no parent; they are rewritten with those fields
on the next write. IDs, product links, plans, WorkGraphs, reports and `?objective=<id>` deep links are unchanged, and the
direct Objective-to-plan path still works for any objective. Rolling back to a pre-v2 binary fails closed: the old
loader rejects unknown fields (`DisallowUnknownFields`), so a v2 snapshot must be restored from backup before
downgrading.

## Verification

`go test ./cmd/zenchron -run 'TestObjectiveHierarchy|TestLegacyObjectiveStateMigratesToV2' -count=1`
