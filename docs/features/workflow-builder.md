# Workflow Builder

The Workflows page has one layout, taken from the supplied node-editor mockups, and two data sources. **Live** shows
the workflows saved in the control plane and keeps them fully editable: an xyflow canvas with ELK auto-layout,
component properties, graph validation, and save. **Mock** (local addresses only) shows the approved fixture workflow
with its illustrative run, schedules, permissions, and settings. See `docs/architecture/dashboard-modes.md` for the
mode rules.

The control plane stores versioned workflow definitions and validates which nodes can compile into the existing
objective plan and WorkGraph. The canvas does not run a separate workflow engine: Objective Workspace compiles a saved
workflow into the same plan that is inspected, approved, and executed by WorkGraph.
Live workflows retain saved node positions on load; graphs whose nodes are all at the origin still use ELK auto-layout.

## Feature diagram

```mermaid
flowchart LR
    Link["Workflow deep link"] -->|Select workflow; clear workflow parameter on navigation away| Page
    User[Engineering user] --> Page["WorkflowsPage · dashboard/src/workflows.tsx<br/>one layout"]
    Page -->|reads| Source{"WorkflowsSource · workflowsView.ts<br/>workflows, save, create, describe"}
    Source -->|Mock| Fixtures["useMockWorkflows · workflow-preview-data.ts<br/>useState only, no requests"]
    Source -->|Live| Hook["useLiveWorkflows · TanStack Query"]
    Hook -->|GET /api/v1/workflows| API[Go control plane]
    Hook -->|POST /api/v1/workflows| API
    Hook -->|"PUT /api/v1/workflows/{id}"| API
    Hook -->|"POST /api/v1/workflows/{id}/validate"| API
    API --> Validate[Validate node types and edge references]
    Validate -->|"record superseded version first"| Revisions[("workflows.json.revisions/{id}.json<br/>append-only revision history")]
    Validate --> Store[(Versioned JSON snapshot)]
    Reader["API client"] -->|"GET /api/v1/workflows/{id}/versions[/{version}]"| History["workflow_revisions.go"]
    History --> Revisions
    History --> Store
    Store -->|Non-zero saved node positions| Canvas
    Page --> Menu["Workflow menu (version badge)<br/>switch · New workflow · version history · Auto layout"]
    Page --> Palette["WorkflowPalette<br/>search · categories · click or drag to add"]
    Palette -->|"@dnd-kit drop centred at cursor"| Canvas[React Flow canvas]
    Menu -->|Auto layout| ELK["ELK layered layout<br/>compact card sizes"]
    ELK --> Canvas
    Canvas -->|select| Inspector["Inspector<br/>name · description · delete · WorkflowNodeSettings"]
    Inspector -->|"Acceptance textarea keeps line breaks; save and validate omit blank lines"| Hook
    Page --> RunPreview["Run Preview · WorkflowRun.tsx<br/>Mock: fixture timeline · Live: select workflow in Objective Plan"]
    Page --> Phone["Phone run detail · WorkflowPhoneRunCards<br/>six stages from the saved graph"]
    Page --> Sections["WorkflowSections.tsx<br/>Runs · Versions · Schedules · Permissions · Settings"]
    Sections -->|"Live: Save Settings (name, description, status)"| Hook
    Page -->|"Select workflow for objective"| Objective[ObjectivePlanPanel]
    Objective -->|"POST /api/v1/objectives/{id}/plans"| Compiler[workflow_compile.go]
    Compiler -->|typed produce, review, integrate plan| WorkGraph[Existing WorkGraph]
```

## Behavior

- Role resolution (#54): a step may name a persona (its role) instead of a profile. When the persona has several
  eligible profiles (active, CLI-backed, and allowed to write code for producing steps or not allowed to for review
  steps), compilation chooses the one with the fewest tools, then by name, and records the reason on the plan unit
  ("persona … has 2 eligible profiles; chose … which has the fewest tools"). The Plan tab shows it as "Why this
  profile". The plan is still approved by a person (or a delegation) before anything runs.
- **Purpose** (#625): the New Workflow dialog sets a fixed scope: Engineering (compiles into plans and WorkGraphs),
  Discovery, Decomposition or Acceptance. Only engineering workflows can be product defaults, item bindings or compiled
  plans. Older workflows without a scope are engineering.

### Both modes

- One frame: page heading with the status badge, the workflow menu, Validate / Run / Save / Publish, the six section
  tabs, the component palette, the canvas with its tool and zoom groups, the Execution Flow card, the resizable Run
  Preview, and the inspector. Desktop reference size is 1672×941; the editor is desktop and tablet only.
- The workflow menu opens from the version badge. It lists every workflow (the open one is marked), then "New
  workflow…", "Open version history", and "Auto layout".
- A Live graph with at least one non-zero saved node position keeps its layout; an all-origin graph is auto-laid out.
- The palette groups all node types the control plane accepts. Search filters names and descriptions; the All, Agents,
  Actions, Control, and Integrations chips narrow the list; group headings collapse, and Integrations starts
  collapsed. A component is added by clicking it or by dragging its handle onto the canvas, where it is centred under
  the cursor. "Custom Block" adds an Agent Task named Custom Block.
- The canvas supports dragging nodes, connecting ports, select and pan modes, fit, fullscreen, zoom, and a mini-map
  toggle. Node icons and accent colours follow the component type; connectors take the colour of the component they
  lead to and are dashed around a Loop.
- The inspector shows the selected component's name, read-only type, and description. Its overflow menu resets the
  selection to the Agent Router or deletes the component with its connectors; closing the inspector gives the canvas
  its width, and selecting a node opens it again. Opening a workflow selects its Agent Router; a graph without one
  opens unselected.
- Validate calls the control plane and shows typed compiler problems. A failed validation, save, layout, or fullscreen
  request is shown in the alert colour and wraps instead of being clipped.
- The `react-resizable-panels` separator adjusts the canvas and Run Preview heights with the pointer or arrow keys.
- On phones the page is the run-detail view: back / brand / overflow header, the four in-page tabs, the six-stage
  overview graph, and the Run Status, Task Progress, and Approvals cards. The builder toolbar, section tabs, editor,
  and the shell header are hidden there, as in the mockup.

### Live

- `GET /api/v1/workflows` fills the menu and the canvas. While it loads the page says so; a failed request shows the
  error and an empty list says "No workflows available". Fixtures are never used as a fallback.
- Save sends `PUT /api/v1/workflows/{id}` with the name, description, status, nodes, and edges, and confirms with the
  new version. "New workflow…" sends `POST /api/v1/workflows` and opens the result; a rejected create is reported in
  the dialog, a rejected save in the Execution Flow card or the section note.
- Acceptance criteria keep line breaks while editing; blank lines are omitted on save and validation.
- A new Live workflow starts with Trigger, Agent Task, Integrate and publish, and a Code Reviewer node that reviews
  the integrated candidate; a workflow compiles only with such a review, because publication requires it, and a
  workflow without one is told to add a Code Reviewer node after Integrate. Agent Task, Test Generator, and Code
  Reviewer nodes compile to produce/review WorkUnits; Integrate is the existing deterministic WorkGraph
  integration unit. Agent and persona assignments, dependencies, acceptance criteria, workflow ID, and version flow
  into the proposed plan. The plan is inspected and approved in Objectives.
- Planner, Agent Router, Coverage Analyzer, Human Approval, Merge Gate, Publish Report, Condition, and Loop are
  design-only. Saved legacy definitions remain readable and editable; validation explains that unsupported nodes
  cannot execute. They are not silently removed or mapped to other behavior.
- A saved graph is arranged by ELK when it opens, using the compact card sizes from 1051px up and the full cards
  below. Auto-layout preserves model order, so Code Reviewer stays above Test Generator and Coverage Analyzer.
- The shared desktop editor uses uniform 89×94 cards for its six primary workflow nodes, with labels sized to fit;
  reviewer/test nodes are 128×53, coverage is 128×68, condition is 126×48, and loop is 154×53.
- Initial fit and “Fit graph to canvas” cap at 100% without extra padding; larger graphs zoom out as needed to keep every
  node in view.
- The Settings tab edits the saved name, description, and status in the General card; "Save Settings" is the same
  save. Repository, target branch, execution limits, connected services, and notifications are Unavailable.
- The version badge reads `v<version> (<Status>)`. Versions lists the current persisted revision and its save time
  and says that earlier versions are recorded but cannot be browsed, compared, restored, or published here yet (#1044
  needs the owner-approved #578 amendment for those).
- The canvas Run action remains unavailable because plans are approved from Objectives. The Run Preview makes no
  claim that a workflow ran; it directs the user to compile the workflow in an Objective plan. WorkGraph run history
  remains visible from Objectives and Product Workspace.
- The inspector's Prompt, Variables, and Advanced tabs are disabled. Node names, descriptions, profile and persona
  assignments, and acceptance criteria are stored with the graph. Routing Parameters, Budgets & Limits, Retry Rules,
  and Execution Conditions remain unavailable because the control plane has no persistence contract for them.
- Runs explicitly state that workflow-linked history is unavailable because WorkGraph runs cannot be reliably
  associated with the selected workflow and version; execution and run review stay on the Objective's WorkGraph.
  Schedules and Permissions show "Unavailable" with the reason and disabled controls.
- On phones, Run Status shows the component and connection counts and "Not run", Task Progress lists the stages
  derived from the saved graph as "Not run", and Approvals lists each Human Approval component as "Not requested".

### Mock

- Uses the fixture workflow (`designPreviewWorkflow`) at hand-arranged positions and sends no workflow request.
- Save acknowledges the draft locally, Publish marks only the preview, "New workflow…" adds a workflow "in this
  preview only", and added blocks are local. Run shows the illustrative PR #4827 timeline; the Simulate Run switch
  hides and restores it. Green check markers on the cards belong to that illustrative run.
- The Agent Router shows its fixture's routing rules, budgets, retry rules, execution conditions, and labelled
  illustrative prompt and variables. Other components do not reuse that router sample; their advanced settings are
  unavailable. Added rules and switches change local state only.
- Runs, Versions, Schedules, Permissions, and Settings show fixture data marked "CONCEPT · ILLUSTRATIVE DATA". Their
  actions answer "previewed · no workflow changes were saved"; Export logs downloads a sample log. The phone shows
  sample run #8821 at 78% with its tasks and approvals.
- Layout proportions asserted for the mockups: Runs keeps 397px history / detail panels at 0.88:1 with 32px metric
  values and 159px primary actions; Versions splits 43 / 57 with 160px compare frames; Schedules splits 32 / 68 with
  90px trigger cards and 144px calendar days; Permissions splits 1.6:1 and fits the 941px frame.

### Control plane

- Existing seeded design graphs remain stored; unsupported nodes are identified as design-only during validation.
- Workflow definitions survive API restarts through an atomic versioned JSON snapshot. The compiler creates ordinary
  plan units and records the selected workflow ID and version in the approved plan and WorkGraph.
- Revision history (#1044): before a save replaces a version, the control plane records that version, immutable, in
  the workflow's own append-only file `workflows.json.revisions/<id>.json`; if that write fails the save fails and
  nothing changes. `workflows.json` keeps its schema, so an earlier release still loads it. A plan or WorkGraph pinned
  to a version can read exactly that definition with `GET /api/v1/workflows/{id}/versions/{version}`; a later edit
  changes neither the graph nor that revision.
- `GET /api/v1/workflows/{id}/versions` lists recorded versions newest first (version, name, status, save time, node
  and edge counts) and reports as `missing` ranges the versions an earlier release saved over without recording.
  Versions are never fabricated. Reads follow the workflow read rule: every signed-in user. An unknown workflow or
  unrecorded version is 404; a non-positive or non-numeric version is 400.
- History that cannot be read (invalid, another workflow's, or a recorded copy of the current version that differs from
  `workflows.json`, as after a reset main file) fails the read and the save with 500 instead of serving the wrong
  definition. Recorded versions above the current one mean `workflows.json` was restored or rolled back without its
  history: they stay readable, but saving that workflow is refused with 409 so no pinned version number is reused.
  Recover by restoring `workflows.json` and `workflows.json.revisions/` together from the same backup.
- Nothing is pruned, because pinned versions must stay readable; one workflow's history is capped at 16 MiB, after
  which that workflow's saves fail closed without affecting other workflows.

## Outstanding

- Workflow execution is through Objective plans and WorkGraph; direct canvas execution, schedules, per-workflow
  permissions, browsing, comparing, and restoring historical workflow versions in the dashboard, restore as a new
  revision, publishing, and component settings beyond supported assignments and acceptance criteria are not
  implemented. History is recorded and readable through the API (#1044); the rest waits for the #578 amendment.
- The workflow menu is a plain list without a filter field.
- On phones a workflow cannot be switched or edited; the page shows the first saved workflow's run detail.

## Verification

```sh
go test ./cmd/zenchron -run 'TestWorkflow|TestDefaultWorkflowCompilesToAPlanWithTheFinalReview|TestPersistentMuxRestoresObjectivesAndWorkflows' -count=1
go test ./cmd/zenchron -run 'TestWorkflowRevision|TestSavedWorkflowCompilesToVersionedObjectivePlan|TestProfilesAndWorkflowsAreReadable' -count=1
cd dashboard && npm run test:e2e -- e2e/workflows-live.spec.ts
cd dashboard && npm run test:e2e -- e2e/workflow-builder-plan.spec.ts
cd dashboard && npm run test:e2e -- e2e/workflows.spec.ts
cd dashboard && npm run test:e2e -- e2e/workflow-mobile-preview.spec.ts
```

`workflows-live.spec.ts` covers the frame in Live against the test control plane: the workflow menu, canvas select/pan,
zoom/fit and minimap controls, toolbar custom-block add/delete, palette search/add, automatic layout, honest unavailable
parts on every tab, add, rename, delete, drag placement, save and its request body,
create, the Settings rename, resizing, and the phone view; and, with stubbed responses, failed loads, an empty list,
and rejected saves and creates. A separate empty-state case simulates only the initial empty list response, then
creates, edits, saves, and reloads through the real local control-plane API. `workflow-builder-plan.spec.ts` configures an assignment and acceptance criterion in
the visual builder, saves and validates it against the control plane, then confirms the selected objective plan retains
the workflow version, profile, persona, and acceptance criterion. `workflows.spec.ts` and
`workflow-mobile-preview.spec.ts` cover the same frame in Mock with local-only actions and no workflow requests.
The Mock size assertion checks all five compact variants; the Live size assertion checks the shared reviewer card and
the populated screenshot at desktop and mobile sizes.
