# Objective management

The Objectives screen follows the supplied planning mockup in one layout for both data modes
(`docs/architecture/dashboard-modes.md`). Mock shows the approved fixtures; Live lists, filters, creates, and updates
objectives through the control plane. It uses Mantine forms and controls, Zod validation, TanStack Query, Tabler
icons, and the installed AG Grid Community table.

## Feature diagram

```mermaid
flowchart LR
    URL["One-shot objective link parameters"] -->|"Capture objective and tab in page state, then remove from URL"| Page
    Page -->|"Objective sections are tabs; view switches are a separate button group"| ViewControls[Accessible objective views]
    User[Engineering user] --> Page["ObjectivesPage · objectives.tsx<br/>filters, views, create dialog"]
    Page --> Detail["ObjectiveDetail.tsx<br/>summary, tabs, editor, milestones"]
    Page -->|"Live: selected item and descendants"| Evidence["useObjectiveEvidence · objectiveEvidence.ts"]
    Evidence -->|"GET /api/v1/objectives/{id}/plans (each item, 4 at a time)"| API
    Evidence -->|"GET /api/v1/work-graphs/{id} and /report (each plan's graph)"| API
    Evidence -->|"GET /api/v1/stories/{id} (each pinned story)"| API
    Evidence -->|"Related PRs, Activity, Acceptance Criteria, Plans and WorkGraphs, child Task progress"| Detail
    Live -->|"capacity from created_at and acceptance or governed-merge times"| Page
    Page -->|reads| Source{"ObjectivesSource · objectivesView.ts"}
    Detail -->|reads| Source
    Source -->|Mock| Mock["useMockObjectives · objective-preview.ts<br/>fixtures in useState, no requests"]
    Source -->|Live| Live["useLiveObjectives<br/>TanStack Query"]
    Page -->|"create(input) after Zod validation"| Source
    Detail -->|"update(id, input) after Zod validation"| Source
    Live -->|"GET /api/v1/objectives (blocked_by derived on read)"| API[Go control plane]
    Live -->|"GET /api/v1/products"| API
    Live -->|"POST /api/v1/objectives"| API
    Live -->|"PATCH /api/v1/objectives/{id}"| API
    Detail -->|"Decompose into Tasks… · POST /api/v1/objectives/{id}/decomposition (as_delegate needs product delegation, else 403)"| API
    Detail -->|"scope diff from objectives read; Approve N selected Tasks · POST /api/v1/objectives/{id}/decomposition/{run}/approval {revision, task_keys}"| API
    API -->|"approval: 403 delegate or remote anonymous; 409 if run gone or pass revision, Objective revision or children changed; creates only chosen pending Tasks"| Store
    API -->|"admission: decision_request makes the pass waiting_for_decision (failed at the pass limit), run already ended"| Store
    Detail -->|"person picks an option · POST /api/v1/objectives/{id}/decompositions/{run}/decision"| API
    API -->|"pass decided; new read-only run with question and answer in its prompt"| Runs
    Detail -->|"Structure card · POST /api/v1/objectives/{id}/github-issue/refresh and /resolve"| API
    Detail -->|"Import GitHub issues (Objective, Live) · POST /api/v1/objectives/{id}/github-issues/import"| API
    API -->|"import reads each issue · GET /repos/{owner}/{repo}/issues/{n}; no writes"| GitHub
    API -->|"GET issue; PATCH title and body only on resolve keep=zenchron"| GitHub[GitHub issues API]
    API -->|"read-only agent run; validated as a proposal on the next GET"| Runs[(agent-runs.json)]
    API -->|"admission and approval read each existing_issue · GET /repos/{owner}/{repo}/issues/{n}"| GitHub[GitHub issues API]
    API --> Store[(Versioned JSON snapshot)]
    API -->|"binding change appends workflow_history {by, at, from, to, version}"| Store
    Detail -->|"Structure tab: Workflow binding history list"| Source
    API --> Products[(products.json)]
    Products -->|Validate product id and resolve current name| API
    Page -->|Text, product, owner, status, due-quarter filters| Records[Filtered objective records]
    Records -->|Table| Grid[AG Grid list with numbered pager]
    Records -->|Cards, Kanban, Planning, Roadmap| Views[Objective cards]
    Grid -->|Select| Detail
    Views -->|Select| Detail
    Page -->|Explicit objective ID| Lookup[Match exact ID in active mode]
    Lookup -->|Found| Detail
    Lookup -->|Missing| Unavailable[Unavailable state; do not substitute another objective]
    Page -->|No explicit objective ID| Default[First available objective]
    Default --> Detail
```

## Behavior

- `GET /api/v1/objectives` returns workspace objectives, newest first.
- `POST /api/v1/objectives` validates title, description, owner, an optional saved `product_id`, and optional
  `YYYY-MM-DD` due date; new objectives start `in_progress` at 0%. An optional `as_delegate` (body or query) needs
  a `product_id` whose active delivery delegation names that delegate (else 403) and records `created_by` as
  `delegate:<name>`, shown as "<name> (agent, delegated)"; otherwise `created_by` is the signed-in person as before.
- `PATCH /api/v1/objectives/{id}` accepts title, description, owner, due date, status, progress, and/or product assignment.
  It validates field lengths and date format; progress is limited to 0–100, and marking an objective `completed` sets
  progress to 100.
- Successful create and edit responses cancel any in-flight list read, update the cache from the returned record, then
  refetch the canonical list so a stale request cannot overwrite the selected details.
- The table reselects the active objective after row data refreshes, keeping the highlighted row and detail panel in
  sync after creates and edits.
- Only a person's choice in the table (a row click, checkbox, or keyboard selection) changes the selected objective.
  The table's delayed report of a selection the page made itself is ignored, so it cannot replace an objective that
  was created or chosen in the meantime and send a later edit to a different objective.
- The dashboard searches title, description, owner, and product, and filters by product, owner, status, and due-date
  quarter. Switching modes resets this filter to the mode default: Mock uses This Quarter, and Live uses All due dates
  so unscheduled objectives stay visible. Both modes can select This Quarter, Last Quarter, or All due dates.
- The table uses a numbered footer pager that stays in sync with AG Grid, six rows to a page, in both modes.
- The Objective, Planning, and Roadmap tabs sit in a separate toolbar above the table card, with the table and capacity
  chart kept as distinct cards below it.
- Mock (local addresses only) shows the approved fixtures and never calls the objective or product APIs. Create, edit,
  and favorite change the fixtures in the browser tab only, and their confirmations end with "in this preview only".
- Live shows only control-plane data in the same frame. The KPI row reports the completed count, the completed share,
  and the status counts, without the fixture trend badges and graphics. Table IDs and the detail ID badge show the
  first eight characters of the objective ID.
- The Live Plan tab keeps repository and workflow selection available while existing WorkGraph and plan history load;
  those recorded views show their own loading state.
- Parts of the design the objective API does not hold say so in Live: Approval and Workflows read "Unavailable" in the
  detail panel and "—" in the table; the Milestones tab says none are recorded; the favorite button is disabled with
  the reason. Evidence the control plane does record is described under "Recorded delivery evidence" below. Plan
  Summary lists the target, created, and last-updated dates.
- A failed list request shows "Could not load objectives." with a retry and "—" in the KPI cards; fixtures are never
  shown in Live. Failed creates and edits show the server's message in the form.
- A list request refused with 403 instead shows an alert, "You don't have access to these objectives.", with a hint
  to sign in or ask an administrator, and no retry (#631).
- The detail header shows the objective ID as a badge beside the title and the due date beside the completion bar.
  Copy objective link copies a deep link (`?objective=<id>#objectives`) that selects that objective. The more-actions
  menu holds **Edit objective**, View related PRs, and View activity; overview card shortcuts and each table row menu
  open the matching tab.
- An explicit objective deep link selects only that exact ID. If the ID is absent from the active mode's source, the
  detail panel reports it unavailable (or loading/error while the source resolves); it never falls back to another
  objective. Switching modes preserves the query so a record available in the destination mode can resolve there.
- Objective and tab parameters are removed after the page captures them, so hash navigation does not replay an old
  selection. Workspace create context remains until the dialog is submitted or canceled.
- The Objective, Planning, and Roadmap tabs form one tablist; Kanban, Table, and Cards are separate view buttons.
- On a phone the status badge and the three header actions keep their full width; the title wraps instead.
- The search row above the table is hidden only in Mock at the approved desktop frame (1351px or wider and 840px or
  taller), which has no room for it; Live keeps search, the count, and retry visible at every size.
- Empty workspaces prompt the user to create the first objective. When filters hide all records, the table and toolbar say no objectives match instead of implying the workspace is empty.
- Table, Cards, and Kanban views render the same filtered records; selecting any record opens the read-only objective overview. The title, description, owner, due date, status, progress, and product editor replaces the tab body only after choosing **Edit objective** from the more-actions menu; **Cancel edit** or any tab closes it, and the panel keeps showing the saved record while editing. Kanban groups by the saved objective status.
- The overview, milestones, related pull requests, and activity tabs switch the detail panel. Tabs without supported data show an unavailable state.
- The detail tabs are a bordered segmented control with a filled selected tab.
- The overview lays out description, blockers, acceptance criteria, related pull requests, plan summary, and activity feed; fields absent from the current objective data are labeled unavailable rather than populated with sample records.
- Planning sorts the filtered objectives by due date, with undated records last. Roadmap groups those same records by calendar quarter and places missing or invalid dates under Unscheduled. Both views use saved objective data and open the overview panel when a card is selected.
- Product assignment uses the durable product ID; the control plane resolves the current product name in the objective
  response, so a product rename does not break the relationship or wait on a second dashboard query. Older free-text
  product values remain visible as unlinked legacy labels.
- Objective records survive API restarts. The control plane writes an atomic versioned JSON snapshot in its data
  directory.
- Invalid or unsupported state files stop startup; the API does not silently replace existing data with an empty store.
- Existing objective snapshots without `product_id` load as unlinked. Once a linked record is written, pre-feature
  binaries reject that new field; roll back only after unlinking those records or restoring a compatible snapshot.
- Objective v2 (#620, [ADR](../architecture/objective-v2-domain.md)): records carry `kind` (objective, task,
  subtask), an optional single `parent_id` within the same product, and a `revision`. Cycles, invalid kind nesting,
  cross-product parents and stale `expected_revision` edits (HTTP 409) are rejected.
- Objectives and Tasks created by approving a story proposal carry `requirement_refs` (story, requirement,
  revision); the API never accepts them from a create or edit request. See [Story workspace](story-workspace.md).
- Tree view (#624, Live only; the approved Mock toolbar keeps three views): an expandable Objective → Task → Subtask
  backlog with ARIA tree roles, keyboard-operable expand/collapse, dependency counts, and selection that opens the
  detail panel. Items whose parent is filtered out appear as roots. Switching to Mock returns to Table.
- Child delivery (#629): the Plan tab of an item with children (Live) shows each child as ready, blocked (naming the
  dependency), planned, executing in its own WorkGraph, needing attention, or completed
  (`GET /api/v1/objectives/{id}/delivery`, polled every 5 s). **Propose plans for N ready** proposes a plan for each
  ready child from its effective workflow on the chosen checkout, using the existing plan API. Each plan is still
  approved on the child's Plan tab and runs in its own WorkGraph. Each row also shows the evidence observed for the
  child (#630) across every delivery cycle, whatever its state: each published pull request once, its GitHub issue
  and state, and whether a person accepted it. None of this counts as acceptance by itself. Each child also shows the
  provider-reported cost of its WorkGraph runs (#629), each run counted once. The panel shows the total and this UTC
  month's cost and, when the product has a monthly budget, the share of it this month's cost uses. Runs without a reported cost
  are counted separately, never as zero. Token usage (input and output) is rolled up the same way (#630): each run
  once, runs without reported usage counted and named, and "no runs yet" when nothing ran. This is a display, not a spending limit. There is no second scheduler, and failed children
  do not block independent ones. Proposal and approval are refused while a dependency is not completed. A dependency
  that reopens after approval holds every unit of the dependant's WorkGraph not yet dispatched, and its queued runs
  are not leased to a worker (running work finishes), until it is completed again, and the child is shown as blocked before any plan or graph state.
- AI acceptance check (#630): in Live, **Run AI acceptance check** queues a read-only agent run whose stored task is
  the item's specification (title, description and approved requirements with their acceptance criteria). An
  acceptance-scope workflow may optionally steer it, and is pinned by ID and version. The typed verdict per criterion
  (met or not, with the evidence the agent inspected) is admitted on the next read and shown in the Acceptance row. It
  is advisory only and never accepts or rejects the item.
- Delegated plan approval (#629): manual approval is the default. In a product's Configuration tab (Live) a person
  with access to every repository of the product can delegate plan approval: chosen engineering workflows, agent
  profiles and checkouts, a concurrency cap, a limit of automatic plans per item (bounding re-planning) and a monthly
  run limit. An item can carry its own delegation for itself and its descendants (`PUT /api/v1/objectives/{id}/delegation`).
  When a worker asks for work, eligible proposed plans are approved through the ordinary approval handler acting as the
  delegating person with their current access, including the source check. Plans outside the delegation, plans
  proposed before revision binding, items with a changed requirement, and paused or revoked delegations stay manual.
  The Plan tab says "approved automatically under <person>'s delegation". Review, publication, merges and acceptance
  are never delegated.
- Structure tab (#631): the item's hierarchy, requirements, acceptance and GitHub issue live in the **Structure** detail
  tab (`?tab=structure` deep link). Overview keeps its approved six-card layout and shows a one-line summary with a
  **View structure** link. Following a link inside Structure keeps the Structure tab selected.
- Acceptance (#630): the Structure card's **Acceptance** row lets a person accept a completed item whose descendants
  are all completed, bound to the revision they saw (409 when stale), with a required evidence statement. The record
  pins the accepted item revision and the completed WorkGraphs of the item and its descendants. Changing the item's
  title, description, parent, product or dependencies clears it, and so does a new or changed descendant (on every
  ancestor). Coverage counts a requirement delivered only when work accepted for its current revision delivers it. A completed status, merged pull requests or a
  closed GitHub issue alone never count as acceptance, and reopening an item clears its acceptance.
  Acceptance records its basis. It is verified when a completed WorkGraph was planned against the item's current
  scope (an item records the revision of its last scope change, and graphs planned before it do not count).
  Otherwise the person must explicitly attest to the manual evidence, and the acceptance is shown as attested. It is
  refused while a delivered requirement has a newer revision than the one the item was approved against (checked
  with the story lock held through the commit). Only a local or signed-in person with access to every repository of
  the item's product may accept; no worker, agent or delegated automation can. Coverage shows each acceptance as
  verified by WorkGraph or attested manually.
- GitHub issues (#628): **GitHub issue…** (Live; disabled with a reason in Mock or once linked) links an existing
  issue or creates one in a GitHub repository of the item's active product. A created issue contains only the item's
  title and description and a hidden `zenchron:work-item <id>` marker, and records the published item revision.
  Before calling GitHub, a durable creation reservation is saved and the creation is marked in flight, so a concurrent
  request gets 409. If GitHub's answer is lost, the reservation stays (shown as unconfirmed). The next create first
  scans the repository's recent issues (not search, which can lag) for the marker and links what it finds. Linking a
  different issue over an unresolved creation is refused. The reservation freezes the repository, the item revision
  being published and who asked; a retry against another repository is refused. The reservation is marked sent before
  the create request goes out, and a sent creation is never sent again automatically: when the marker is not found the
  retry is refused (409) until a person checks GitHub and either links the issue by number or confirms that no issue
  was created (`confirm_not_created`, a checkbox in the dialog). Confirmation is accepted only from a local or
  signed-in person with access to the repository, and the resulting link records who confirmed.
  When a work item's parent already tracks an issue in the same repository, the item's issue is attached as a native
  GitHub sub-issue of it, and the Structure card says "sub-issue of #N". If GitHub refuses (for example, sub-issues
  disabled), the link is kept and the reason is shown. Children linked before their parent are not attached
  retroactively.
- Issue edit conflicts (#628): a link to an issue Zenchron created stores a SHA-256 of the title and body Zenchron last
  wrote (`last_written_hash`). Refresh never writes to GitHub; when GitHub's title or body differs from that hash it
  records `sync_state: "conflict"`, the time it was first seen (`conflict_at`) and GitHub's text (`github_title`,
  `github_body`), and keeps the user-authored text. `POST /api/v1/objectives/{id}/github-issue/resolve` with
  `{"keep": "github"}` adopts GitHub's current text as the new baseline without writing; `{"keep": "zenchron"}`
  writes the item's current title and description (with the marker) back and records the published revision. Only a
  local or signed-in person may resolve: `as_delegate` and non-local unauthenticated callers get 403. Links created
  before hashes existed load as `sync_state: "unknown"` (no conflict can be detected) until a person adopts GitHub's
  text. A creation reservation also records the hash of the exact text it sends (`requested_hash`) before sending, so
  when a lost create answer is reconciled the issue is compared with that text: an edit made on GitHub in between is
  a conflict, never the adopted baseline (#944). A reservation recorded before this hash existed reconciles as
  `unknown`.
- Rollback across #944: `requested_hash` is stored only on a pending creation reservation, and a binary from before
  #944 loads objectives refusing unknown fields, so it fails to start, naming the field, while any reservation is
  pending. Before downgrading: stop creating issues, let every pending creation resolve (retry **Create issue**, or wait
  for the background reconciliation that runs every minute) until no work item shows an unconfirmed creation, then
  stop the control plane and keep a backup of the data directory. Do not delete the fingerprint to force a downgrade:
  the older binary would then adopt an edited issue as in sync. Resolved links no longer carry the field. Linked (not created) issues have no baseline and are never compared. The Structure card shows both versions
  summarized with **Keep GitHub version** and **Re-apply Zenchron version** (Live); Mock shows an illustrative,
  disabled conflict. Zenchron does not yet push later item edits to an in-sync issue on its own.
- Issue import (#628): an Objective's Structure card has **Import GitHub issues** (Live; disabled with a reason in
  Mock): a product repository and up to 20 comma-separated issue numbers. `POST /api/v1/objectives/{id}/github-issues/import`
  `{project_id, numbers}` reads every issue first and refuses the whole import (nothing created) when one is unreadable
  or a pull request (502) or already tracks a work item of the product (409); more than 20 distinct numbers is 400.
  Then one Task per issue is created under the Objective in a single persisted write that is rolled back if persisting
  fails: title from the issue, description its body truncated to 5,000 bytes, linked like an existing issue
  (`created_by_zenchron: false`) with `imported_by` naming the person. Only a local or signed-in person may import.
  GitHub is only read. Results and refusals are shown under the control.
- Specifications (#628): **Write specification…** (Live, product items) queues an ordinary agent run with a
  file-writing profile on an online product checkout. The run writes `docs/specs/<id>.md` containing the title, the
  description, the item revision, and each confirmed requirement statement with its acceptance criteria at the
  revision the item was approved against. Conversations, attachments and unconfirmed material are never included. The
  change goes through the existing review and publication flow; nothing is published automatically. A specification
  that does not fit one run's 5,000-byte task is refused with a request to split the item. One work item per issue per product. The Structure card shows the link, its last
  observed state and title, and **Refresh**. A closed issue never completes or accepts the item. GitHub calls run
  outside the objective lock. Fixture-based dashboard verification only; no real GitHub issue is created by the tests.
- Decomposition (#627): **Decompose into Tasks…** (Live, product Objectives only; disabled with a reason in Mock and
  for Tasks) queues a read-only agent run on an online product checkout. An optional `as_delegate` (body or query)
  needs the product's active delivery delegation naming that delegate (else 403, nothing queued) and records the
  pass `requested_by` as `delegate:<name>`; the run's `created_by` stays the signed-in person. Delegation is
  checked per product; dispatch is still limited by the caller's repository access. Its stored prompt pins the
  Objective, its
  existing children and the typed `decomposition` contract (at most 20 Tasks with 10 Subtasks each). After the run ends,
  the next objectives read validates the result once, as a whole (the same checks as creation, on a discarded copy),
  and stores it as a `proposed` pass with `revision` 1; nothing is created yet. Passes recorded before approval
  existed keep status `admitted` and the Tasks they created. A person approves any subset of the proposed Tasks in
  one action, **Approve N selected Tasks** (`POST /api/v1/objectives/{id}/decomposition/{run}/approval` with
  `{revision, task_keys}`). The approval is refused with 409, creating nothing, when the pass revision differs from
  the one shown, the Objective's revision changed since the pass was requested, or its direct children are not the
  ones shown plus this pass's approved Tasks; with 403 when it names `as_delegate` in the body or the query, or comes
  from a non-local unauthenticated client (approval is a person's decision); with 409 "the decomposition run is no
  longer available" when the run record is gone; and with 409 when a chosen Task depends on a Task that is neither chosen nor already approved. Each
  approved Task records `approved_by` and `approved_at` and the pass revision increments; once every Task is
  approved the pass status becomes `approved` and the dialog lists its Tasks without the scope diff or checkboxes.
  Keys already approved are no-ops: a batch mixing approved and pending keys creates only the pending ones, and one
  whose keys are all approved returns 200 and changes nothing. Tasks are created under the Objective, Subtasks under
  their Task, and `depends_on` is mapped from the result's keys, including to Tasks of an earlier approval. Items are unassigned, with `decomposed_by_run` provenance.
  An invalid result creates nothing and the pass shows why. Nothing is dispatched. A Task may carry a `rationale`
  (at most 500 bytes), listed per Task under the pass as "Why: …", optional `risk` (low, medium, high) and `effort`
  (xs, s, m, l, xl) estimates, shown as "Estimate (agent): …" and never as measurements (other values fail the pass), and an `existing_issue` number of the
  run's GitHub repository: instead of a duplicate, the Task is linked to that issue exactly as
  `POST /api/v1/objectives/{id}/github-issue` links an existing one (no GitHub write). The issue is read outside the
  objective lock before admission and again before approval; the whole pass fails, creating nothing, if the issue is
  unreadable or a pull request, is named by two Tasks, or already tracks another work item of the product. A proposed
  pass shows a scope diff computed in the dashboard from the objectives read: **New Tasks** and **Reuse existing
  issues** (proposed, not yet approved) and **Existing children, unchanged** (children not created by this pass).
- A decomposition run may instead end with `{"decision_request":{"question":"…","options":[…]}}` (2–4 options) when
  only a person can settle a choice (#625), validated exactly as for Story discovery (a malformed request fails the
  pass). A request from the last pass the limit of 10 allows fails that pass instead, since no pass could continue
  from the answer. The pass is recorded durably as `waiting_for_decision`; the run has ended, so no worker is held, and no new
  pass starts on the Objective while one waits (409). The decomposition dialog shows the question with one button per
  option. A person answers with `POST /api/v1/objectives/{id}/decompositions/{run}/decision` (`resolution`, one of the
  options, else 400); `as_delegate` callers and unauthenticated remote clients get 403. The answer is recorded on the
  pass (`decided`, with `answered_by` and `answered_at`), and a new pass on the same agent, checkout and workflow
  starts with the question and answer placed before the Objective in its pinned prompt; it records `resumes` and, like any pass, ends `proposed` awaiting batch approval. Replaying
  the identical answer returns 200 without a second pass; a different answer after the decision is 409, and an unknown
  run or a pass that never asked is 404. A person who can see the Objective but may not dispatch to the pass's checkout,
  or a pass whose run no longer exists, gets 409. Persisted state: loading accepts the new `waiting_for_decision` and `decided`
  statuses and requires a `decision` exactly on them. Rollback: binaries before this change still load the file (they
  did not check pass statuses) but ignore a waiting pass, drop `decision` and `resumes` on their next write, and
  their dashboard rejects the objectives list while such a pass exists; answer or let waiting passes go before rolling
  back.
- Workflow bindings (#626): the Live editor's **Workflow binding** sets `workflow_id` (Mock hides it). The Plan tab's
  **Use the effective workflow** strategy proposes with no explicit workflow; the server compiles the nearest bound
  workflow (item, then parent Objectives, then product default) and the revision shows "chosen by the ...". A broken
  binding is reported, never replaced. If both an item and its product bind a workflow the item wins; an explicit
  `workflow_id` on the proposal outranks both and is recorded as "request"; the plan pins the workflow version.
- Binding history (#626): every create or `PATCH` that sets, changes or clears `workflow_id` appends
  `{by, at, from, to, version}` to the item's `workflow_history`; entries are never rewritten. A caller who cannot
  see the item gets 404 and nothing is recorded. Items bound before history existed show "Bound before binding
  history was recorded". `by` is the request's user, so an agent acting through a person's session is recorded as
  that person. Changes to a product's default workflow are not recorded yet. The Structure tab lists the history oldest first (Live); Mock shows
  illustrative entries on a sample Task and writes nothing.
- Objective v2 dashboard (#624): New objective takes a Type (Objective, Task, Subtask) and a Parent limited to
  allowed kinds in the same product. `related` (API) links items that inform each other without ordering; the Structure
  card lists them as **Related** when there are any (`objective-hierarchy.spec.ts`). The editor changes Parent and **Depends on** (`depends_on`, same product, acyclic,
  at most 50). Live edits send the revision the editor loaded as `expected_revision`, so a concurrent change shows the
  server's conflict message instead of being overwritten. A **Structure** card spans the top of the Overview tab for any
  item with a kind other than objective, a parent, children or dependencies; each link selects that item. Plain
  top-level objectives keep the approved six-card overview. Mock shows a sample hierarchy under OBJ-1506 and never calls
  the API.
- Blockers and reparenting (#624): each item in `GET /api/v1/objectives` carries `blocked_by`, the `depends_on` ids
  that are not completed, computed on every read and never stored. The Structure card shows **Blocked by** with their
  titles. `PATCH` to `completed` is refused (409, naming the open item) while any descendant is not
  completed. A completed item returns to in progress, losing its acceptance and delivery, when a descendant is reopened
  (by edit or a Story contribution), moved under it, or added beneath it (by create, decomposition approval or GitHub
  issue import), so no item with an open descendant is reported completed. Reopening also moves its scope revision, so
  the earlier merge cannot complete it again; that merge's audit stays on its run. Its progress becomes 0, meaning it
  must be re-estimated for the reopened scope. A governed merge of an item that still has an open descendant is
  recorded as its delivery, but the item stays in progress. Changing **Parent** in the editor moves a Task to another
  Objective, and the Table view names each item's parent beside its ID ("· in <parent>"). At 390 px a long parent
  title wraps inside the Objective cell instead of being clipped, and neither the Table nor the Tree scrolls the page
  sideways.
  Checks: `go test ./cmd/zenchron -run 'TestObjectiveBlockedByAndParentCompletion|TestCompletedParentReopens|'`
  `'TestContributionReopensCompletedAncestor|TestDeliveryKeepsAnItemWithAnOpenDescendant' -count=1` and
  `npm run test:e2e -- e2e/objective-hierarchy.spec.ts --grep 'reparents'`.

- Recorded delivery evidence (#630, Live): the selected item and every descendant are read through existing
  endpoints only, at most four requests at a time: each item's plans, each approved plan's WorkGraph
  (`GET /api/v1/work-graphs/{id}`, archived included) and delivery report, and each Story a requirement ref names.
  - **Related PRs** lists every pull request a WorkGraph unit, report or governed merge recorded, linked, with its
    state: Merged (governed merge, with who and when), else the state GitHub reported in the delivery report (Open,
    Draft, Closed, Merged), else "Published" with "GitHub state not observed".
  - **Activity** lists, newest first and at most 50, plan proposals and approvals, WorkGraph starts and finishes,
    handoffs, findings, decision requests and resolutions, publication authorizations, governed merges and
    acceptances, each with its actor and time.
  - **Acceptance Criteria** shows each pinned requirement revision with its statement, acceptance criteria, story, the
    items delivering it (own or inherited, accepted or not) and "changed since approval: now revision N" when a later
    revision is in force.
  - The Plan tab adds **Plans and WorkGraphs**: one line per item with its highest plan revision, approver, WorkGraph
    status and start and finish dates.
  - **Blockers** names the open dependencies. It says none block the item only when every dependency is in the list
    read; a dependency the reader cannot see makes it say Unavailable.
  - Milestones are not recorded for objectives, so the Milestones tab says "None recorded"; **Milestone Progress**
    shows the direct child Tasks with progress, status and WorkGraph finish date ("N of M Tasks completed").
  - Each read keeps its outcome. A plan list answered 403 reads "plan not visible to you"; 404 or an empty list reads
    "no plan proposed". A WorkGraph answered 403 reads "WorkGraph not visible to you", and 404 "WorkGraph no longer
    exists". A Story answered 403 reads "Story not visible to you" with no revision, 404 "Story no longer exists", and
    "Revision no longer recorded in the story" appears only when the Story was read without it.
  - Related PRs, Activity and Plans and WorkGraphs add "N records not visible to you" for plans, WorkGraphs and reports
    answered 403, and "N records no longer exist" for WorkGraphs and reports answered 404. They say a section is empty
    only when nothing was left out. Milestone Progress has its own notes, which count only the WorkGraphs left out,
    since only WorkGraphs give finish dates.
  - While the evidence loads, the cards, tabs, Plans and WorkGraphs and Milestone Progress say so. When no item's plans
    can be read ("None of these items' plans could be read.") or a read fails otherwise, all of them show the error
    with Retry; Milestone Progress then shows no child rows.
  - Mock keeps its fixtures and sends no request.
- Objective Planning & Capacity (Live) plots, per week of the current quarter, cumulative items **Created** (creation
  times, not plans; the series is named for that) and items whose acceptance or governed merge was recorded; a note
  counts completed items with neither time, which are not plotted. The card follows the list: while it loads it says
  so, a refused (403) or failed list shows that message, and an empty list says there is nothing to plot; it never
  draws a chart of zeros for a list it could not read.
- The detail panel scrolls when a tab is taller than the desktop frame, so the Structure tab's acceptance evidence,
  attestation checkbox and **Accept** button are reachable with the wheel above the pinned Milestone Progress card.
  Check: `cd dashboard && ZENCHRON_E2E_DASHBOARD_PORT=4199 npm run test:e2e -- e2e/objective-delivery-evidence.spec.ts`
  (routed API, 1672×941 and 390×844: evidence in every tab, 403 and 404 records, Accept fully in view and not covered
  after wheel scrolling, load failure with Retry, Mock sends no evidence request).

## Verification

- `go test ./cmd/zenchron -run TestObjectiveDelivery -count=1` and `npm run test:e2e -- e2e/objective-delivery.spec.ts`
  (isolated control plane and worker: propose for the ready child, approve its plan into a WorkGraph, then the
  dependant becomes ready).

- `go test ./cmd/zenchron -run 'TestObjectiveCoordination|TestCancellingOneChildGraph|TestFailedChildGraph|TestSiblingWorkStaysClaimable' -count=1`
  (an Objective with two independent child Tasks and one dependant: delivery states, graphs and the blocked
  dependant resume identically after the objective, agent-run and work-graph stores are reopened from disk; cancelling or failing one child's WorkGraph
  leaves the independent sibling's graph running while the dependant stays blocked with "waits for <title>"; a child
  waiting on a decision request does not stop the sibling's runs from being claimed).

- `go test ./cmd/zenchron -run TestWorkItemGitHubIssue -count=1` (fake GitHub API: link, duplicate refusal,
  marker-based idempotent creation, refresh, edit conflicts without overwrite, both resolutions, person-only
  refusal, legacy links without a hash) and `npm run test:e2e -- e2e/objective-github-issue.spec.ts`
  (intercepted API).

- `go test ./cmd/zenchron -run 'TestObjectiveDecomposition|TestInvalidOrStaleDecompositions|TestDecompositionBatchApproval|TestDecompositionApprovalDependsOn' -count=1`
  (issue reuse and its refusals, estimate validation, subset approval, revision-bound 409s, idempotent retry,
  delegate refusal, a later batch depending on an earlier one) and
  `npm run test:e2e -- e2e/objective-decomposition.spec.ts` (real isolated worker with the deterministic fake Codex
  CLI: labelled estimates, scope diff, batch approval; proves the pipeline, not decomposition quality).

- `go test ./cmd/zenchron -run TestImportGitHubIssuesAsTasks -count=1` (fake GitHub API: over-limit 400, unreadable
  issue and pull request refused with nothing created, import with body truncation and no GitHub writes, refusal of an
  already linked issue) and the import tests in `e2e/objective-github-issue.spec.ts` (intercepted API, both viewports,
  Mock disabled).

- `go test ./cmd/zenchron -run TestDecompositionDecision -count=1` (malformed requests fail the pass; waiting leaves
  nothing claimable and refuses a new pass; restart keeps the wait; delegate and unauthenticated remote answers are 403;
  answers must be an option; replay; the resumed prompt carries the decision; a request at the pass limit fails; a
  reader without dispatch rights and a missing run get 409) and the "Live decomposition waits for a
  person decision" test in `e2e/objective-decomposition.spec.ts` (fake Codex CLI asks, the dialog answers, the resumed
  pass proposes Tasks).

- `go test ./cmd/zenchron -run 'TestWorkflowBinding|TestProductDefaultWorkflow' -count=1` and
  `npm run test:e2e -- e2e/workflow-binding.spec.ts` (Task plan compiled from its parent Objective's workflow; Live
  binding history list; Mock history at 390×844 with no writes).

- `npm run test:e2e -- e2e/objective-hierarchy.spec.ts` (Live create-under-parent and navigation; Mock hierarchy at
  390×844 without overflow or API calls).

`go test ./cmd/zenchron` covers objective API updates, product linking, validation, and persistence. The focused E2E
suite covers the Mock frame with its KPI icons, overview shortcuts, row menus, and local-only create and edit; the Live frame with
honest unavailable parts, validation, and failed loads and saves; empty states, search and filters,
table/cards/Kanban/planning/roadmap views, full objective create/edit payloads, an edit that still reaches the
created objective when the table reports its first selection late, and responsive layouts. The mobile layout check asserts that every
milestone row remains inside the preview card:
`cd dashboard && npm run test:e2e -- e2e/objectives-views.spec.ts` also verifies view buttons stay outside the objective tablist.

Playwright review captures at the mock viewport are in `docs/screenshots/`.
