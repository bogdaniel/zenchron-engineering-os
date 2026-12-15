# Product workspace

The Product Workspace manages durable products and links them to repositories reported by local workers. The approved
layout has a product directory, a product heading with actions, four metric cards, and shared section tabs/cards.
**Mock** keeps its browser-local fixture behavior. **Live** reads product-scoped WorkGraph and configuration history
from the control plane and says "Unavailable" where that runtime has not recorded a fact.
Mock does not show the Configuration tab; it does not fabricate durable revisions or actors.
The Mock Knowledge tab remains navigable and displays the fixture's explicit unavailable note; it does not call the
Live knowledge API or fabricate knowledge records. The Knowledge section is already the full view, so it has no
redundant View All action.

Live Repos includes a read-only repository intelligence projection. `GET /api/v1/products/{id}/repository-intelligence`
requires a visible product and filters linked repositories through the caller's repository access. Each repository
reports availability (`admitted`, `running`, `failed`, or `not_modelled`), freshness (`current`, `stale`, or `unknown`),
model details and architecture source URLs, shown as labelled badges. Model collections are bounded and set `truncated`
when values are omitted; problem truncation has its own `problems_truncated` flag. Repositories hidden by access
policy are counted without exposing their identity; a linked repository whose name is not known yet cannot be
authorized, so it is counted as hidden for repository-restricted callers and listed as `not_modelled` only for
unrestricted ones. A model commit is shown only for a modelled repository, and the current checkout commit only when an
online worker reports it. A source URL is given only for a host/owner/name repository; empty or SSH
remotes list the source path without a link. Freshness is `unknown` when there is no admitted model or no online
checkout reporting its HEAD. Live Knowledge includes a separate read-only engineering projection.
`GET /api/v1/products/{id}/engineering-knowledge` returns findings and resolved decisions of finished WorkGraphs (live
and archived) and regression obligations, filtered to visible objectives and repositories, findings and decisions newest
first. A finding's `source_commit` is the candidate commit the finding was recorded on; it is empty (shown as unrecorded) when
the finding recorded none, including findings taken from the archive index. Live graphs are read under the store lock; archived
records are read after it is released, at most the 50 newest per request. Older archived graphs contribute the findings
their archive index entry keeps (#744) and no decisions. `history` counts archived graphs read, missing, unreadable
and not read (an older graph indexed before findings were recorded contributes nothing); an obligation with no
history omits `since` and the UI shows it as unrecorded. Any of the last three history counts makes `complete` false with an `incomplete_reason` naming each cause. Fully read
archived history is complete, and run archival never affects completeness. Incomplete is not empty: records that were
read are still returned. Per-collection `truncated` flags and `limits` report the caps. Both panels preserve unknown freshness or
incomplete coverage as such, link findings, decisions and obligations to their source objective/WorkGraph, and show
unavailable notes in Mock without calling these endpoints. A 404 is presented as denied or unavailable because the
control plane intentionally hides inaccessible products as not found.

## Feature diagram

```mermaid
flowchart LR
    Shell["App shell · main.tsx<br/>mode, projects, objectives, workers, agent runs"] -->|"designPreview, WorkspaceFacts"| Page["WorkspacePage · workspace.tsx<br/>one layout, focus and UI state"]
    Page -->|"Share link includes selected product ID"| URL["Workspace URL · ?product={id}"]
    URL -->|"Restore selected product on mount"| Page
    Page -->|"Roadmap / Timeline · accessible labels on short bars"| Roadmap["Shared roadmap views · workspace.tsx"]
    Page -->|"delivery.metrics(range), optional chart"| Metrics["Shared Delivery Metrics renderer<br/>chart layout when present · wrapping rows when absent"]
    Page -->|"source.view(product, quarter)"| Source{"WorkspaceSource"}
    Source -->|Mock| Mock["useMockWorkspace<br/>workspace-preview-data.tsx · useState"]
    Source -->|Live| Live["useLiveWorkspace<br/>workspaceView.tsx · TanStack Query"]
    Live -->|"GET /api/v1/products"| CP[(Go control plane)]
    Live -->|"GET /api/v1/workflows"| CP
    Live -->|"GET /api/v1/agents"| CP
    Live -->|"GET /api/v1/personas"| CP
    Live -->|"GET /api/v1/products/{id}/environment"| CP
    Shell -->|"GET /api/v1/projects · GET /api/v1/objectives"| CP
    Shell -->|"GET /api/v1/agent-runs"| CP
    Page -->|"Add / Edit product"| Editor["ProductEditor · productEditor.tsx"]
    Editor -->|"source.saveProduct"| Source
    Live -->|"POST /api/v1/products · PUT /api/v1/products/{id}"| CP
    CP -->|"append workflow_history entry when default_workflow_id changes"| Store
    Editor -->|"Default workflow history list · Live from product, Mock illustrative"| History["product.workflow_history"]
    Page -->|"Create objective for selected product"| Objective["ObjectivesPage · product_id prefilled"]
    Page -->|"product default + linked checkout"| Start["WorkspaceObjectiveStart"]
    Start -->|"project/workflow IDs carried to Plan form"| Plans
    Objective -->|"create objective, then select repository and workflow in Plan"| Plans["ObjectivePlanPanel"]
    Plans -->|"POST /api/v1/objectives/{id}/plans"| CP
    Plans -->|"product config revision, workflow and profile snapshots"| Workflow
    Plans -->|"planned profile and persona versions"| Agents
    Plans --> Report["ObjectiveDeliveryReport"]
    Report -->|"workflow ID"| Workflow["WorkflowsPage · current saved definition"]
    Report -->|"profile ID"| Agents["AgentsPage · current saved profile"]
    Report -->|"run ID"| Reviews["ReviewsPage · run evidence"]
    Execution -->|"exact WorkUnit run ID"| Reviews
    Mock -->|"add or rename in fixture state"| Tab["This browser tab only"]
    CP --> Store[(products.json)]
    Page -->|"Objectives tab"| Execution["WorkspaceExecution · WorkGraphView"]
    Live -->|"History and Configuration tabs · exact plan links and frozen revisions"| Environment
    Execution -->|"GET /api/v1/work-graphs"| CP
    Execution -->|"POST /api/v1/work-graphs/{id}/decisions/{messageID}"| CP
    Execution -->|"recorded workflow/profile IDs and versions"| Report
    Execution -->|"objective ID · Plan tab"| Plans
    Client["API client"] -->|"GET /api/v1/products/{id}/environment"| Environment["product_environment.go<br/>reference-only projection"]
    Environment --> Store
    Environment -->|"configuration revision snapshots and recorded provenance"| Page
    Environment -->|"scoped product and organization knowledge"| KnowledgeUI["WorkspaceProductKnowledge · exact source links"]
    Page -->|"Knowledge tab"| KnowledgeUI
    Mock -->|"Knowledge tab · unavailable fixture note"| KnowledgeNote["No product knowledge in preview fixture"]
    Page -->|"Repos tab"| RepositoryIntelligenceUI["RepositoryIntelligence · schema, freshness, architecture sources"]
    RepositoryIntelligenceUI -->|"Live"| RepositoryEndpoint["GET /api/v1/products/{id}/repository-intelligence"]
    RepositoryEndpoint --> RepositoryProjection["repository_intelligence.go · product/repo access"]
    RepositoryProjection -->|"bounded model + truncation"| RepositoryModel["ProjectModel admissions + worker HEAD"]
    RepositoryIntelligenceUI -->|"Mock · unavailable note; no request"| Mock
    Page -->|"Knowledge tab"| EngineeringKnowledgeUI["EngineeringKnowledge · findings, decisions, obligations"]
    EngineeringKnowledgeUI -->|"Live"| EngineeringKnowledgeEndpoint["GET /api/v1/products/{id}/engineering-knowledge"]
    EngineeringKnowledgeEndpoint --> ArchiveProjection["engineering_knowledge.go · objective/repo access"]
    ArchiveProjection -->|"store.mu · finished live graphs + archive index snapshot"| GraphStore["workGraphStore live graphs + archived index"]
    ArchiveProjection -->|"after unlock · newest 50 archived records"| ArchiveFiles["archived WorkGraph records"]
    ArchiveProjection -->|"obligations.mu"| Obligations["regression obligations"]
    EngineeringKnowledgeUI -->|"source objective and WorkGraph links"| Objective
    EngineeringKnowledgeUI -->|"Mock · unavailable note; no request"| Mock
    Execution -->|"finding + user-curated bounded text"| Capture["WorkspaceFindingKnowledge"]
    Capture -->|"POST product knowledge with exact graph and finding IDs"| Knowledge
    KnowledgeUI -->|"POST explicit organization promotion"| Knowledge
    Environment --> Graphs[(objectives.json · work-graphs.json)]
    Store -->|"read product context, revision and default workflow"| CP
    Store -->|"append immutable configuration snapshot on change"| Store
    User["Authenticated product knowledge caller"] -->|"POST /api/v1/products/{id}/knowledge · source graph + finding"| Knowledge["product_knowledge.go"]
    Knowledge -->|"Append immutable product entry"| Store
    Admin["Existing access policy administrator"] -->|"POST /api/v1/products/{id}/knowledge/{entry}/promote"| Knowledge
    Knowledge -->|"Append organization copy with promotion actor and source ID"| Store
    User -->|"POST /api/v1/products/{id}/knowledge/{entry}/withdraw · reason · kind correction · source readable"| Knowledge
    Admin -->|"POST /api/v1/products/{id}/knowledge/{entry}/withdraw · kind security"| Knowledge
    Knowledge -->|"Append withdrawal; entry kept, excluded with its organization copies from new context"| Store
    Store -->|"POST /api/v1/objectives/{id}/plans/{revision}/approve · 409 when the plan froze withdrawn knowledge"| Graphs
    Store -->|"reconcile and worker claim · security withdrawal in frozen context holds new and queued unit runs"| Graphs
    Store -->|"GET /api/v1/products/{id}/environment · scoped provenance"| Environment
    Store -->|"Pin knowledge revisions, IDs and content in plan hash"| Graphs
    CP -->|"resolve default only for new plans; pin workflow version"| Graphs
    Graphs -->|"matching objective, revision and hash"| RunContext["planner / WorkUnit runContext"]
    Graphs -->|"durable planner-run link gates worker claim"| RunContext
    RunContext -->|"reconcile unlinked planner runs after restart"| CP
    Graphs -->|"frozen product/workflow/profile/persona revision references"| Environment
    Page -->|"Product actions → Open repository inventory"| Projects["#projects"]
    Page -->|"Product actions → New repository…"| RepoUI["RepositoryRequests · RepositoryRequests.tsx"]
    RepoUI -->|"POST /api/v1/repository-requests · POST …/{id}/authorize · POST …/{id}/retry"| CP
    RepoUI -->|"open authorization URL"| GitHub["GitHub user authorization"]
    GitHub -->|"GET /auth/github/callback → /api/v1/repository-requests/callback · POST /user/repos once"| CP
    CP -->|"heartbeat reply clones · request + attempt"| Worker["zenchron-worker · cloner / deleter"]
    Worker -->|"heartbeat clone_results · project ID + HEAD"| CP
    CP --> Requests[(repository-requests.json)]
    Requests -->|"registered product under pre-assigned ID"| Store
    Page -->|"Product actions → Archived products…"| ArchivedUI["ArchivedProducts · CheckoutDeletions"]
    ArchivedUI -->|"POST /api/v1/products/{id}/restore · refused while a deletion reserves a checkout"| CP
    ArchivedUI -->|"POST /api/v1/checkout-deletions · typed name · POST …/{id}/retry"| CP
    CP -->|"heartbeat reply deletions · name, origin, HEAD, attempt"| Worker
    Worker -->|"heartbeat deletion_results · deleted or refused"| CP
    CP --> Deletions[(checkout-deletions.json)]
    Worker -->|"holds project worktree lock; removes only the confirmed, fully pushed checkout"| Checkout[("<projects root>/<name>")]
    Page -->|"Configuration tab · Live only"| Authority["ProductAuthority.tsx<br/>review policy and delivery authority, read-only"]
    Authority -->|"GET /api/v1/products/{id}/engineering-policy"| CP
    Authority -->|"product.delivery_delegation from GET /api/v1/products"| CP
```

## Knowledge withdrawal

`POST /api/v1/products/{id}/knowledge/{entry}/withdraw` with `{"reason": "..."}` corrects curated knowledge without
rewriting it (#815). The entry, its provenance and its revision stay in the product; a withdrawal record with the
reason, actor and time is appended. New planner and WorkUnit context no longer carries the entry, nor any organization
copy promoted from it. Plans proposed before the withdrawal keep the context they froze. Only a caller who may read the
entry's source finding, or an administrator, may withdraw it; a second withdrawal is refused so the first reason
stands. Knowledge whose source graph is no longer readable can be withdrawn only by an administrator. The product
environment shows each withdrawal on its entry and on organization copies of it (without the actor when the caller
may not read the source), and a new promotion of withdrawn knowledge is refused.

A withdrawal has a `kind` (#824): `correction` (the default; withdrawals recorded before kinds existed read as
corrections) or `security`, which only an administrator may file (403 otherwise). A proposed plan whose frozen
context carries a withdrawn entry or an organization copy of one cannot be approved, whatever the kind: approval
answers 409 naming the entry and asking to propose the plan again, and the proposal stays in history unchanged. A
correction does not stop a graph already executing on such a plan. A security withdrawal fails closed: reconcile
dispatches no new unit run of a graph whose plan froze the entry, and its waiting units show a held reason naming the
entry until a new plan is proposed and approved. Its runs already queued are not leased to a worker, and a change
request (`POST /api/v1/agent-runs/{id}/request-changes`) on one of its runs is refused with 409; a GitHub change
request is still recorded, but a pass it queues is not leased while the hold lasts. Recorded runs and results are not
rewritten. A graph whose stored plan cannot be read is held the same way. Verified by
`go test ./cmd/zenchron -run TestKnowledgeWithdrawalGatesApprovalAndSecurityHoldsDispatch`.

## Integration boundaries

| KEEP | CONNECT | EXTEND | REMOVE |
|---|---|---|---|
| Existing product/repository records, agent profiles, workflow definitions, objective plans, WorkGraphs, report API, dashboard shell, and Mock/Live boundary. | Product → repository/objective; workflow → compiled plan; persona → profile/run snapshot; objective → WorkGraph/report; workspace cards → authoritative APIs. | Reusable personas and eligibility reasons; supported workflow compilation; objective delivery report and safe export. | Any second scheduler, execution store, prompt truth, or evidence store; Live claims that unsupported visual nodes execute. |

## Behavior

Both modes:

- Default workflow history (#626): `POST` and `PUT /api/v1/products/{id}` append a `workflow_history` entry (who,
  when, from, to, saved workflow version) only when `default_workflow_id` actually changes; earlier entries are never
  rewritten and refused updates (no access, unknown workflow) record nothing. It uses the same entry type as a work
  item's binding history. The Edit product dialog lists it under the default workflow picker. Live shows the stored
  entries; Mock shows illustrative entries for Nova Platform and never writes them.

- Delivery trend (#277): in Live, Delivery Metrics charts WorkGraphs started per week over the last 8 weeks, from
  the recorded WorkGraph creation times in the product environment. With none started in that window the card stays
  chartless with "No time trend". Completions are not charted because no completion time is recorded.
- Repository model (#57): `POST /api/v1/products/{id}/repository-model` queues a read-only agent run on an online product
  checkout that describes the repository's modules, dependencies between them, the tests covering each module and the
  build and test commands. The admitted model is bound to the exact commit the run read and marked as inferred, with its
  agent and commit as provenance; it is advisory planning context, never authority. Invalid models (for example a
  dependency on an unlisted module) are refused. `GET` lists models for repositories the caller may access; product
  records never carry them. Decomposition receives the latest admitted model as context. When the checkout's reported
  head is no longer the commit a model read, the model is reported stale and decomposition is told to verify each fact.
- Design references (#558), Live: `POST /api/v1/products/{id}/design-references` records a document committed to one of
  the product's repositories at an exact 40-character commit, after GitHub confirms the file exists there; it needs
  access to that repository. `GET` lists only references whose repository the caller may access, and product records
  never carry them. `POST .../{reference}/check` re-verifies a reference: a file that no longer exists at that commit
  marks it unavailable, and it is never re-pointed to another file or commit. Zenchron stores no design files and
  renders no previews; the Design / Docs / Files card links each reference to its exact commit on GitHub.
- Stakeholders (#560), Live: `GET /api/v1/products/{id}/team` lists the identities the current access policy grants
  any of the product's repositories (and policy administrators), disclosing only repositories the caller may see. The
  policy is read on every request, so revoking a grant removes the reference at once. Without an access policy (an
  unauthenticated local workspace) the card says no operator identity is verified. Repository access is shown as a
  reference only: it never grants plan approval, publication, merge or acceptance, which keep their exact-action checks.
  Team references change only through access administration; there is no separate membership store.
- The directory lists products with a search box, a status filter, and "All Products (N)", which clears both. Below
  1050px the directory is hidden, as in the design; the Product actions (⋯) menu lists the products under "Switch
  product" so selection stays reachable.
- "Workspace focus" narrows navigation and Overview cards for Product owner, Engineer, Designer, Security reviewer,
  or Platform operator. It changes only the dashboard projection; it does not grant permissions or hide data from
  APIs. Missing role-owned data remains visibly unavailable in its relevant view.
- "＋ New Workspace", "＋ Add Product", and "Add another product" open the product editor; "Edit product" in the
  Product actions menu opens it for the selected product. The editor validates the name (required, at most 100
  characters) and description (at most 2000) and shows a save error in place.
- "Open repository inventory" in the Product actions menu goes to the Projects page.
- "Remove product…" (Live) archives the selected product with `POST /api/v1/products/{id}/archive` after a confirmation
  that states what is kept. The product leaves the catalog and its name becomes free. Its record, configuration
  history and knowledge stay readable, and objectives keep their links. No local checkout or GitHub repository is
  touched. The control plane refuses while any of the product's WorkGraphs is unfinished and shows the reason in the
  dialog. Archived products accept no edits, new objective links or new plan execution, while existing linked
  objectives remain editable for historical metadata. Deleting a local checkout or a GitHub repository is
  not part of removal (#540).
- Repository creation for a new product (#540) is being built in steps. The first step is
  `POST /api/v1/repository-requests`. It validates the GitHub owner and repository name against GitHub's naming
  rules; a signed-in user may only target their own account. It requires an online worker the caller may dispatch to,
  and records a durable request in `repository-requests.json` with private visibility by default and the state
  `awaiting_authorization`. `GET /api/v1/repository-requests` lists the caller's requests, including when
  GitHub sign-in is enabled without an access-policy file; unsigned local mode retains local-only visibility.
  No GitHub call, clone, or product registration happens yet.
- Step 2 creates the repository. `POST /api/v1/repository-requests/{id}/authorize` (creator only, sign-in required,
  503 when sign-in is not configured) returns a GitHub authorization URL with a single-use state that expires after
  10 minutes. GitHub redirects to the app's one registered callback, `GET /auth/github/callback`, which hands states marked `repo.` to `GET /api/v1/repository-requests/callback` in the same signed-in session. The
  callback exchanges the code for a user access token and refuses when the token belongs to a different account.
  The selected worker and dispatch permission are rechecked before creation. On success, the returned GitHub
  repository identity, canonical URL and visibility must match the request before it is considered created. It
  marks the request `creating` before the one `POST /user/repos` call (private by default), then `created` with the
  repository URL, or `failed` with the reason. The token is never stored. An existing repository (422) is never
  adopted. A request left in `creating` means the outcome is unknown and must be checked on GitHub. The GitHub App
  needs the Repository creation permission; no callback URL beyond the sign-in one.
- Step 3 clones and registers the repository. Each step's state is saved before its side effect. A clone command
  is sent only after `cloning` and a new `attempt_id` are saved, and a registration starts only after
  `registering` and its pre-assigned product ID are saved. A created request is sent once per attempt to its worker
  in the heartbeat reply (`clones`). The worker clones in the background, so heartbeats continue. It clones
  repositories directly under its own GitHub account without any configuration: at startup it reads the
  credential its Git already uses for github.com (from Git's credential helper, never the control plane), asks
  GitHub `GET /user` for its login, and discards the token. If that finds no account, nothing is widened.
  A different Git sign-in changes the account at the next worker restart; to prevent that, set
  `"github_account": "<login>"` in `worker.json`, and a sign-in to any other account then grants nothing by default. It
  refuses any other repository its `worker.json` does not list, either by name or under an account wildcard such as
  `github.com/<account>/*` (GitHub host only, one valid GitHub account, direct repositories only; no `*`,
  host-wide or nested forms; only the operator edits this file, never the control plane).
  GitHub name matching is case-insensitive, exact repository grants take precedence even with different case,
  and conflicting case-variant entries are rejected when the worker loads its configuration. A worker without `worker.json` clones only its own account's repositories, and it
  applies the same name rule as creation (`.github` is allowed; `.`, `..`, `*.git` and its staging prefix are
  not). It clones `https://github.com/<owner>/<name>.git` with its own Git credentials (the owner's token was
  discarded) into an exclusive, randomly named `.zenchron-clone-*` folder that discovery ignores. It requires
  the origin to be exactly that repository, checked out on `main` at `origin/main`. It then claims
  `<projects root>/<name>` with an exclusive `mkdir` and moves the clone in, never removing, overwriting, or
  adopting a folder it did not create. A published clone gets a receipt in the worker's config directory
  (`zenchron/clone-receipts`). The receipt is replayed after a restart while the folder is still that checkout,
  and removed once a heartbeat delivers it. Results are taken before project discovery. A result
  (`clone_results`: request, attempt, project ID, HEAD, or an error) applies only to the current attempt. An
  error records `clone_failed`; a success records `cloned` with that evidence. A `cloned` request becomes
  `registering` when a heartbeat reports that project with the created origin and that commit, and it waits
  otherwise. In the background, the control plane checks that GitHub still reports the `github_id` recorded at
  creation for owner/name, then registers the product under its pre-assigned ID. That makes registration idempotent
  after a crash. A mismatch, an unavailable check, or a name clash records `registration_failed`. A pre-existing
  checkout with the same origin is never adopted. Failed or uncertain steps wait for the creator's explicit
  `POST /api/v1/repository-requests/{id}/retry`. A retry dispatches a new clone attempt (late results of the old
  one are ignored; an existing folder is still refused) or verifies the registration again.
- "New repository…" (Live, Product actions menu) is the dashboard for repository creation. The owner is the signed-in
  GitHub login (the local workspace is asked to sign in), and the repository name, an online worker, and the private
  checkbox (on by default) are chosen. "Create request" saves the request without touching GitHub. "Authorize on
  GitHub" opens the authorization URL. Each request shows its state in words, its error, and its GitHub link; the
  list refreshes every 5 s. "Retry" appears for `cloning`, `clone_failed` and `registration_failed`. "Open
  product" refetches the product list before selecting the registered product. Failed loads of the session, workers,
  or requests are shown with "Try again". Only the latest operation's error is shown.
- Deleting a removed product's local checkout (#540) is separate from removing the product and never touches GitHub.
  Deleting the GitHub repository is not part of this workflow; it is tracked separately as #567.
  - `POST /api/v1/checkout-deletions` (`product_id`, `project_id`, `confirm_name`) records the confirmed checkout's
    name, origin, and HEAD as reported by its worker.
  - It first reserves the checkout and then checks that it is eligible:
    - the product is removed and visible to the caller;
    - the checkout is one of the product's repositories;
    - the worker is online and the caller may use it;
    - the typed name matches exactly;
    - no active product links the checkout;
    - no agent run is queued or running on it.
  - While the reservation is held, restoring the product and linking the checkout to a product are refused. The
    product side checks reservations under its own lock after the deletion side reserves, so the two never both
    proceed.
  - Eligibility is checked again at dispatch. If it no longer holds, the deletion is `refused` and nothing is sent.
    A retry repeats the creator's worker-access check and the eligibility check.
  - Each attempt is saved before it is sent once in the heartbeat reply (`deletions`), and results apply only to their
    attempt. The reservation is released when the deletion settles as `deleted` or `refused`.
  - The worker deletes in the background while holding the project's worktree lifecycle lock, the same lock run
    setup takes, so no run can add a worktree between the checks and the removal.
  - It deletes only `<projects root>/<name>`, a plain folder, and only when all of these hold:
    - its project ID, origin, and HEAD still match the confirmation (a replaced or updated checkout is refused);
    - it has no uncommitted or untracked files and no stash;
    - every commit on any local ref, detached HEAD, or reflog is on a remote;
    - it has no linked worktree and no submodule.
  - Ignored files are deleted with it. The checkout is moved to this deletion's `.zenchron-delete-<deletion>` folder
    (never served) and then removed.
  - It reports `deleted` only when both the folder and that staging folder are confirmed absent: a retry finishes a
    partial removal. An uninspectable or unserved checkout is refused.
  - `GET /api/v1/checkout-deletions` lists deletions. The product stays removed with its history.
  - In the dashboard, "Archived products…" lists each removed product's checkouts. It offers no delete control when
    the checkout inventory fails to load. "Delete local checkout…" opens a warning, and the delete button is enabled
    only after the checkout's name is typed exactly. Each deletion's state, its refusal reason, and Retry with its
    failure are shown.
- "Archived products…" (Live) lists the caller's archived products (`GET /api/v1/products?archived=true`). Restore
  returns one to the catalog with `POST /api/v1/products/{id}/restore`, keeping its history and knowledge. It is refused
  while an active product uses the same name.
- The Share dialog's link includes the selected product ID, and opening it restores that product.
- Tabs narrow the cards: Objectives (roadmap and all objectives), Repos (all repositories and workflows), Files,
  Decisions (decisions and stakeholders), Knowledge (provenance-linked product and organization knowledge),
  Configuration (product revision history), Templates (workflow and agent templates, release streams).
- At phone widths, section tabs use three columns and the workspace-focus selector occupies a full row so labels stay
  readable and do not overlap.
- The roadmap has Roadmap and Timeline views and a "Quarterly" menu that chooses the first quarter shown.
- Roadmap bars keep their date-scaled width. When a bar is too short to fit its status label, the text is hidden rather
  than clipped; the bar exposes status and due/progress details to assistive technology and on hover, and Timeline
  keeps the full visible status.
- A card with no rows shows one line saying why; failed requests are announced with `role="alert"`.

Mock:

- Shows the approved fixtures; selecting a product rewrites the fixture names for that product. Favorites, added
  products, and edits are held in `useState`. The editor says products stay in the preview only and disables the
  repository picker. No protected API request is sent.

Live:

- The History tab shows the product's durable WorkGraph references in newest-first order. Each opens the exact
  objective plan and graph. The row exposes plan hash/revision, graph revision, frozen workflow and assignment
  revisions, run IDs, handoffs, and findings; it does not copy run evidence. The Mock preview keeps its existing
  layout and does not invent WorkGraph history.

- Products come from `GET /api/v1/products`; create and edit use `POST` and `PUT /api/v1/products/{id}` and select the
  saved product. The editor links repositories from the worker inventory and can store a default saved workflow. A
  product default fills an omitted workflow choice when a plan is compiled or delegated to a planner. An explicit
  manual plan stays independent of that default; workflow identity and version are pinned only when selected.
- A product's health is `Healthy` when at least one linked repository's worker is online, `Offline` when linked
  repositories are reported but none is online, `No repos` when nothing is linked, and `Unavailable` when no linked
  repository is in the current inventory. It appears as the directory badge, the status filter, the heading line
  ("N of M repositories online"), and the Product Health card.
- "Open Objectives" counts the selected product's objectives that are not completed. The objectives card lists up to
  five of them with status and owner; the Objectives tab lists all of the product's objectives.
- If the objective list fails before product scope is known, the execution panel reports that WorkGraph scope is
  unknown instead of claiming the product has no approved plan. Existing cached objective IDs remain usable while
  their refresh error is shown on the objective card.
- The roadmap shows up to four of the product's earliest objectives due on or after the first quarter shown, across
  five quarters starting at the earliest due quarter. A bar runs from the objective's creation date to its due date and
  is coloured by status; it is not an estimate of when work starts. Today is marked when it falls in the quarters
  shown. Objectives without a valid due date stay in the objectives card.
- Repositories show name, worker, worker status, and branch. A linked repository missing from the inventory stays
  linked and is shown as unavailable.
- "Available Workflows" lists workflow definitions with their version and status. A workflow can be selected in an
  objective's Plan tab, where the saved graph is compiled into inspectable WorkUnits. Workflows remain workspace-wide,
  not linked to a product. The Templates tab lists agent profiles with their linked persona, provider, model, and
  current local worker readiness; profile and workflow names open the saved records. Definitions remain workspace-wide,
  while executed assignments are associated with the product through its objectives and WorkGraphs.
- In Live, "Create objective" on the selected product opens the existing objective form with that product selected.
  Optional repository and workflow choices are carried into the Plan tab after creation. Only online linked checkouts
  are offered; the Plan form checks the selected IDs against its scoped options before enabling proposal. Selecting a
  saved workflow does not certify it as executable: existing compilation/validation still rejects unsupported semantics.
- Regression evidence: `orchestration.spec.ts` creates an objective through this Product Workspace entry point,
  reloads the retained selection, approves the compiled plan, and follows real backend/fake CLI decision, review,
  remediation and integration through delivery-report JSON export. It also curates an actual control-plane finding
  into product knowledge, follows its exact source link, and reloads to verify persistence. This is deterministic
  regression evidence; installed CLI and GitHub publication acceptance is recorded separately.
  The Plan tab then offers only online repository checkouts linked to that product; legacy objectives without a product
  keep the existing all-checkouts choice.
- The Objectives tab projects each linked objective's current WorkGraph, pending decisions, findings, review and
  integration states, and observed pull-request link from existing product-environment records. Its WorkGraph view
  resolves a pending decision against that exact graph and request through the existing governed API action. Opening
  an objective shows its plan and delivery report. A reviewed, publishable integration candidate appears in Action
  Required and the exact WorkGraph unit; its existing publish action requires a person to authorize that candidate
  SHA before the worker pushes. Unrecorded measurements remain unknown in that report.
- The Knowledge tab reads the selected product's revisioned entries from the existing product environment. Product
  entries link to their exact source graph and objective when visible; hidden provenance is identified as unavailable.
  A finding can be curated into a bounded product note only after a user writes its content. The server validates the
  graph, finding, product, and current access. Organization promotion is explicit; the UI reports the server's
  authorization result and does not infer a user's authority. Mock does not call these endpoints.
- WorkGraph-linked run IDs are joined to the app shell's agent-run records to show provider-reported token totals and
  cost with explicit run coverage. Providers that do not report cost remain unknown.
- A product may record a monthly budget in US dollars (stored as `monthly_budget_cents`, part of the versioned product
  configuration). It is reporting only and never enforced. Delivery Metrics shows "Spent this month": the sum of
  provider-reported cost for the product's WorkGraph runs created in the current UTC calendar month, against the budget
  when one is set, with run coverage. Runs without reported cost are counted as unknown, never as zero; when no run
  reports cost the amount is Unknown. Missing product history or run records make the total Unknown rather than
  fabricating a zero. If the bounded run inventory omits linked records, or some recorded runs have unknown
  cost, any reported subtotal is marked partial (at least the recorded amount) and incomplete coverage is shown.
- The selected product's environment projection supplies the pending-decision count, decision links, current
  WorkGraph/handoff/finding counts, observed PR-link count, and a newest-first list of its historical WorkGraphs.
  History entries reference the durable graph, plan hash/revision, product configuration revision, graph revision, run IDs, status and timestamps;
  evidence bodies remain in their owning graph. These are recorded facts, without a time trend or implied merge state.
  A failed projection shows an error, and a missing product shows an empty explanation.
- Delivery report workflow and profile links open the referenced saved record using
  `/?workflow=<id>&mode=live#workflows` and `/?profile=<id>&mode=live#agents`. The Live mode parameter keeps local
  navigation from switching to Mock.
  The report retains the executed versions; the editor shows the current saved configuration.
- Execution links use `?run=<id>#reviews` to open that run's Evidence tab, including review runs without a diff.
- Product objective rows and execution headings open that objective's Plan tab. Each historical WorkGraph lists its
  recorded workflow version and profile/persona assignments with links to the saved records. Current provider/model
  and profile status are labeled as current configuration, distinct from the executed versions. These relationships
  come from the product's objectives and WorkGraphs; workspace-wide definitions remain available separately.
- Live WorkGraph units link each recorded run ID directly to its Reviews evidence. Mock execution fixtures do not
  create Live run links.
- Plan revisions link to their selected workflow and assigned profiles, with profile/persona versions labeled as
  planned configuration. Cross-page links preserve Live mode on local dashboards.
- A planner and each WorkUnit receive the linked product description captured when the plan revision was proposed.
  The snapshot is part of the plan hash and does not change when the current product description is edited; it is
  passed as user-supplied task data, not as instructions. Unlinked objectives receive no product context.
- Planner runs receive workflow guidance from the same pinned plan. A planner run cannot be claimed until its link is
  durable; after restart, an unlinked planner run is cancelled before workers can claim it.
- Unavailable, with the reason on the card: files and evidence, stakeholders, release streams, and time-series
  delivery trends. The favorite star and the delivery range are disabled with a reason. Sharing shows the page link
  and says no invitation is sent.
- While the worker inventory or the product list loads, the directory says so; a failed product list shows "Product
  list unavailable." Fixtures are never used as a fallback.

- Live adds a **Stories** tab (also in the Product owner focus) for the product's discovery records; see
  [Story workspace](story-workspace.md). Mock hides it, as it hides History and Configuration. Live tabs are
  content-sized so all ten tabs and the focus selector fit at 1672 px.

### Review policy and delivery authority (#1030)

The Live Configuration tab shows a read-only "Review policy and delivery authority" card next to Plan approval
delegation. It has no control that changes policy or authority; the only button is Retry after a failed read.

- Engineering policy: "No engineering policy is configured for this product." until a first version is saved;
  otherwise the version, a short `sha256:` digest, who changed it ("Editor not recorded" for an anonymous local
  caller) and when, the required reviews of each produce unit, the reviewer role, the independence dimensions by their
  backend names, and whether routing is deterministic. A policy with `min_reviews: 0` reads "No review obligation:
  plans are not checked for reviews." The card states that approved plans keep executing as approved, that proposals
  are checked against the current version at approval, and that earlier versions are not kept.
- Delivery delegation: "No delivery delegation" when the product has none; otherwise the delegate, who granted it and
  when, its source, its repositories (by name, or by ID marked "name not visible to you"), and a state of Active,
  Paused or Expired. Expired follows `deliveryDelegation.covers` (`expires_at` at or before now) but uses this
  browser's clock, which the card says. A paused or expired grant reads "No effect while paused/expired."
- The effects list follows every consumer of the grant: in its repositories, publish verified candidates, cancel runs,
  record work graph changes and run evidence, and merge (only with `merge`, still subject to every governed merge
  check and the delegating person's GitHub permission); in this product, create objectives, requirements,
  decomposition requests and story proposals, and approve plans (only with `approve_plans`). Missing permissions are
  listed as "Not granted". The card says the grant and Plan approval delegation are separate.
- `deliveryGrant` accepts a grant from any visible product that lists the repository, so grants on other products
  that cover this product's repositories are listed too.
- The grant is validated in the card, not in the shared product schema: an unreadable grant shows an alert in the card
  and never reads as "No delivery delegation", and the rest of the workspace still loads.
- Mock hides the Configuration tab, so the card has no preview data. Autonomy levels (ADR #1102, proposed), merge
  queue state (#1043, #1086, #1099) and service identities (#1074) are not shown.

## Data boundaries

- Products, descriptions, default workflow IDs, configuration revisions, and repository ID links persist in `products.json`; product names are
  unique without regard to case.
- Repository IDs are stable for a worker identity and checkout path. Names, branches, worker names, and heartbeat state
  come from current worker inventory; local paths remain on the worker. Only repository names and worker IDs are shared
  with the control plane.
- New fields are additive: prior products without a default workflow, profile records without personas, and plans
  without configuration snapshots load
  with their previous behavior. The strict state reader rejects unknown fields, so rolling back after personas, pinned
  plans, product-context snapshots/default workflows, or workflows with the `integrate` node have been saved requires
  restoring pre-upgrade copies of `agents.json`, `products.json`, `work-graphs.json`, and `workflows.json`; retain a
  local data-directory backup before a downgrade.
- A worker restart does not erase product configuration. Moving a checkout changes its ID and requires relinking.
- Objectives link to products by ID. Unlinked and legacy free-text objectives remain visible on the Objectives page.
- File search, evidence artifacts, decisions, stakeholder membership, release streams, and delivery history require
  integrations or records that are not implemented yet.

## Verification

`dashboard/e2e/product-authority.spec.ts` seeds policies and grants through the existing APIs and checks the
review policy and delivery authority card: configured, unconfigured and `min_reviews: 0` policies, a grant with its
effects and a grant on another product covering the same repositories, Active, Expired, Paused and unreadable grants,
loading, error with Retry, long values, the absence of editing controls, and no horizontal scroll at 1672×941 and
390×844.

Focused Go tests cover product validation, create/update/list, default-workflow plan pinning, and restart persistence.
`repository_intelligence_test.go` covers access, freshness and collection bounds; `engineering_knowledge_test.go` covers
objective/repository filtering, complete/missing/unreadable/not-read archived history, the archived record read bound,
unfinished and unresolved exclusion, newest-first order, concurrent reads with graph mutation (run with `-race`),
unknown and SSH repositories, and collection limits:

```sh
go test ./cmd/zenchron -run 'TestRepositoryIntelligence|TestEngineeringKnowledge' -count=1 -race
```

The E2E checks cover the Live layout with isolated API fixtures, the default workflow carried into objective creation,
the create flow against the real control plane, and the Mock layout:

```sh
go test ./cmd/zenchron -run 'TestProducts|TestProductDefaultWorkflow|TestPersistentMuxRestoresObjectivesAndWorkflows'
# default workflow history list, Live and Mock: npm run test:e2e -- e2e/workspace.spec.ts --grep 'default workflow'
cd dashboard
npm run typecheck
npm run test:e2e -- e2e/workspace-intelligence.spec.ts
npm run test:e2e -- e2e/workspace.spec.ts e2e/workspace-preview.spec.ts
npm run test:e2e -- e2e/workspace.spec.ts --grep 'Product Workspace links runs to Reviews|server denial for organization knowledge promotion'
npm run test:e2e -- e2e/workspace.spec.ts --grep 'local Live product navigation stays Live when opening objective creation'
npm run test:e2e -- e2e/home.spec.ts --grep 'Product Workspace groups live repositories'
```

`workspace.spec.ts` checks that an inline Product Workspace decision submits the selected graph ID, request ID, and
resolution to the existing action endpoint. The multi-WorkUnit provider and publication journey remains partially
verified; deterministic fake-CLI coverage lives in `orchestration.spec.ts`.

`workspace-intelligence.spec.ts` intercepts both projection endpoints at 1672×941 and 390×844, covering source links,
stale and unknown freshness, truncation, incomplete archive coverage, loading, empty, denied/404, error, and explicit
Mock unavailability without fabricated records.

Live Delivery Metrics uses a wrapping single-column layout when its source has no chart; chart-present Mock data keeps
the reference chart layout. `workspace.spec.ts` checks metric row overlap and page overflow at 1672×941 and 390×844.

## Product environment

`GET /api/v1/products/{id}/environment` returns the engineering world of one product by reference: its repository
ids and current configuration revision; each objective linked to it with its status, the number of plan revisions,
and the id, status, plan revision,
handoff and finding counts, and pull-request URL of its newest work graph; every visible WorkGraph in newest-first
history order with its plan hash/revision, product configuration revision, graph revision, run IDs, status and timestamps, workflow identity/version,
and each assigned unit's agent profile/persona identity and frozen revision; and every decision asked in those graphs
with the unit that asked, the question, and who resolved it.

- It is a projection of the product, objective, plan, and work-graph records and stores nothing.
- Historical work survives a control-plane restart through the existing durable WorkGraph store; history entries
  point to the graph and run records rather than copying their evidence bodies.
- Workflow and agent/persona references come from the approved plan snapshot recorded in each WorkGraph. Editing a
  current profile or workflow does not change the historical reference. The product environment does not own product
  defaults or copy configuration contents.
- A plan revision snapshots the linked product description and includes it in the plan hash. Planning runs and
  WorkUnit attempts use that same text across retries; editing a product affects only later plan revisions. The text
  is user-supplied task data and does not grant authority or change the result contract.
- Planner workflow guidance is persisted with its plan revision and delivered separately from the bounded run prompt.
  A planner's durable plan link gates worker claim, and reconciliation cancels any planner run left unlinked after a
  crash between the run-store and plan-store writes.
- Configuration revision advances when product name, description, default workflow, or repository links change. Each
  plan pins the revision alongside its product context and the environment projection associates that revision with
  the historical WorkGraph. Older product records without the field read as revision 1.
- Product knowledge is a human-curated reference to an exact recorded WorkGraph finding. The authenticated caller
  must be able to read that graph, and its objective must still belong to the selected product. Agent output is never
  promoted automatically. Entries retain the source product, objective, graph, plan hash, finding, run, unit, and
  candidate when recorded.
- Product knowledge is isolated by default. When an access policy is enabled, only its administrator can explicitly
  promote a product entry; with policy disabled, the existing unrestricted local workspace requires a signed-in,
  recorded actor. Promotion appends an immutable organization-scoped copy with its source entry ID, actor, and time.
  Repeating the same promotion returns the existing copy. Promotion uses the current access policy; it adds no role,
  approval engine, audit store, or second knowledge store.
- The product environment returns both knowledge revisions and provenance. It omits product entries whose source
  graph the viewer cannot read and redacts private source identifiers from explicitly promoted organization entries.
- A new plan freezes product and organization knowledge revisions and bounded content into the existing product-
  context snapshot and plan hash. Product entries include their entry and source graph/finding IDs; explicitly
  promoted organization entries include their organization entry ID and curated content without private source IDs.
  WorkUnits receive this pinned text as untrusted task data, not instructions; edits and later promotions affect new
  plans only. At most eight recent entries per scope, each bounded to 400 bytes, are included in a plan context.
- Product updates append immutable configuration snapshots to the existing `products.json` record. The Live
  Configuration tab shows each recorded revision, its values, timestamp, and actor only when the request had a
  recorded signed-in actor. Repository IDs outside the current caller's grants are redacted. Older records with no
  history show the latest known snapshot and mark history incomplete when earlier revisions cannot be recovered;
  their actor remains unrecorded.
- Configuration history belongs to the product store; it is not a second environment or evidence store. Updating
  current product values does not alter the product context or revision frozen into existing plans or WorkGraphs.
- Configuration and knowledge fields are additive in `products.json`. The strict state reader in a binary that
  predates these fields rejects the upgraded file at load time. Back up the data directory before upgrading and
  restore that backup before running an older binary.
- Only objectives whose `product_id` is this product appear, so two products that share a repository share no work.
- A product the caller may not see answers 404. Objectives, plans, and graphs the caller may not see are left out.
- Product and organization knowledge are appended to the existing `products.json` store; old files load with empty
  knowledge and no migration. Organization promotion uses the configured administrator role, or the existing
  authenticated unrestricted-local mode when no role policy is configured. This does not
  make the product environment the owner of repository intelligence, engineering policy, or team data. Repository
  intelligence and engineering knowledge remain read-only projections owned by their existing model, graph, and
  obligation stores; team and access-policy management remain unsupported here.

Verified by `go test ./cmd/zenchron -run 'Test(ProductEnvironment|ProductConfigurationHistorySurvivesRestartWithoutInventingActors|ProductKnowledge|WorkUnitContextIncludesOnlyItsLinkedProduct|PlannerReceivesLinkedProductDescription)' -count=1`,
including product isolation, configuration and knowledge history across restart, administrator-only auditable promotion, exact-source validation, and frozen knowledge delivery to WorkUnits. The Playwright E2E uses route fixtures to verify the Configuration view at desktop and mobile sizes, including unknown actors, empty product history, tab layout, and Mock/Live separation.
