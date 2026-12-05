# ADR: Objective v2 domain contracts and hierarchy (#620)

Status: accepted for slice A of epic #619. Implemented: work-item kinds, structural hierarchy, revisions and legacy
migration. Outstanding (owned by later slices): Story and Requirement records (#621, #622), typed dependencies and the
backlog UI (#624), workflow bindings (#626), GitHub mappings (#628), evidence rollups (#630).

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

Typed dependencies (`depends_on`, `related`) are separate from hierarchy and land with #624. Many-to-many
Story/Requirement provenance lands with #621/#622 and references work items by ID.

## Migration and rollback

Records written before v2 load with `kind=objective`, `revision=1` and no parent; they are rewritten with those fields
on the next write. IDs, product links, plans, WorkGraphs, reports and `?objective=<id>` deep links are unchanged, and the
direct Objective-to-plan path still works for any objective. Rolling back to a pre-v2 binary fails closed: the old
loader rejects unknown fields (`DisallowUnknownFields`), so a v2 snapshot must be restored from backup before
downgrading.

## Verification

`go test ./cmd/zenchron -run 'TestObjectiveHierarchy|TestLegacyObjectiveStateMigratesToV2' -count=1`
