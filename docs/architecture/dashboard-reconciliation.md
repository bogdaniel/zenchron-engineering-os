# Dashboard reconciliation and regression inventory

Status as of 2026-12-01. This is a working matrix: `PASS` means a behavior was exercised and observed, not merely found
in source or a test. `INCOMPLETE` means the row has not had a full real-browser interaction audit in both modes.

## Evidence and boundaries

- The canonical managed dashboard is `http://127.0.0.1:8080`; its installed revision during this audit was
  `9abf0aca88517721ae843095da806e62e33e9cba`. The source branch under review is separate from that installed binary.
- The canonical authenticated Chrome session was inspected at the supplied URLs:
  `http://127.0.0.1:8080/?mode=mock#settings` and `http://127.0.0.1:8080/?mode=live#settings`. Switching only
  `mode` preserves the Settings route and uses the same page layout. The same parameter-only route pattern was
  observed for Overview: `?mode=mock#overview` and `?mode=live#overview`. Both modes use the same shell and page
  hierarchy while mode-specific providers supply their distinct data and capability states. Live showed real runtime
  facts and disabled settings writes for which there is no control-plane persistence. Mock showed illustrative sample
  settings. No settings data was changed or submitted.
- In a follow-up authenticated Chrome check, selecting Mock changed the address from `?mode=live#settings` to
  `?mode=mock#settings`, showed sample identity/settings/secrets and kept the Settings route. Selecting Live restored
  `?mode=live#settings` and the real session/runtime values. The user-facing mode switch did not submit settings.
- At the canonical installation, the Mock Overview screenshot was visually inspected against
  `mocks/overview-image-gen-1(4).png`; the major page hierarchy and card layout align. The Live Overview screenshot
  uses the same shell and page components, with an Action Required panel and real unavailable/loading states that
  change the vertical placement of lower cards. The pending-action link opened the exact persisted plan revision in
  Objectives and selected its Plan tab; the approval action was not submitted. This is a scoped visual/navigation
  check, not a full Overview interaction audit or a viewport-matched screenshot comparison.
- On the installed revision `9abf0aca88517721ae843095da806e62e33e9cba`, clicking the `Policies` rail item in both Mock
  and Live left `Organization Profile` highlighted; clicking `Permissions` in Live did the same. This reproduces issue #572
  in the canonical installation. The branch fix and isolated-browser regression checks are present but are not installed
  at port 8080 yet.
- An authenticated canonical Live browser sweep opened all ten non-login hash routes in `main.tsx` (`overview`,
  `objectives`, `workflows`, `agents`, `projects`, `workspace`, `reviews`, `integrations`, `reports`, and `settings`)
  and observed each route's page heading. `#projects` renders despite not being a top-level sidebar item. On Reports,
  pull-request and Actions history settled to explicit unavailable states. This verifies route mounting only; it does
  not certify the controls or data journeys on those pages.
- A separate headless browser context for the read-only Live route sweep reached the sign-in page because it had no
  authenticated session. It did not inspect the other installed Live routes; this is an environment limitation, not a
  route failure.
- `dashboard/e2e/dashboard-regression.spec.ts` uses the repository's isolated Playwright dashboard/control-plane
  fixture. Its Live route checks use stubbed API responses; they are browser tests, not integration evidence against
  the managed installation.
- The 15 tracked image assets in `mocks/` were opened and inspected. Several show conceptual sample data or controls
  the current API does not provide. Their values and apparent success states are not backend contracts.
- The route and control inventory below is source-derived. Only rows with observed browser actions/screenshots are
  marked `PASS`; the rest remain `INCOMPLETE` until their interactions are exercised.

## Dashboard reconciliation matrix

`INCOMPLETE` means the full reference and interaction audit has not been completed. A scoped pass is named explicitly;
it does not imply the whole page is complete.

| Area | Visual | Mock | Live |
|---|---|---|---|
| Overview | INCOMPLETE; canonical Mock desktop hierarchy visually inspected against `overview-image-gen-1(4).png`; Live keeps the shared shell and adds a real Action Required panel and availability states; viewport-matched comparison remains | INCOMPLETE overall; canonical Mock fixture render inspected; `overview.spec.ts` and `overview-live.spec.ts` passed 12 isolated Playwright tests across desktop crops, mobile summary, action dialogs and Mock/Live boundaries | INCOMPLETE overall; canonical Live render and pending-plan deep link inspected read-only; `overview.spec.ts` and `overview-live.spec.ts` passed 12 isolated Playwright tests, including no-write and unavailable/error states; no canonical write journey was attempted |
| Objectives | INCOMPLETE; canonical desktop Mock/Live render pair inspected against the reference, with the same page structure; full viewport comparison remains | INCOMPLETE overall; canonical Mock fixture view inspected and the 16-test page suite passes | INCOMPLETE overall; canonical Live route, empty-result filter/reset, and persisted Plan/WorkGraph detail inspected without writes; the 16-test page suite passes on isolated APIs |
| Planner and WorkGraph | INCOMPLETE | INCOMPLETE | INCOMPLETE |
| Product Workspace | INCOMPLETE; canonical Live product overview and Repositories section visually inspected; full reference and viewport comparison remains | INCOMPLETE overall; preview overview and no-protected-API behavior have focused coverage; canonical Mock section sweep remains | INCOMPLETE overall; canonical Live product, linked checkout, objectives, workflows and WorkGraph/configuration history inspected; section navigation highlights the selected section; Files/Knowledge/Decisions explicitly show unavailable or empty states; no writes submitted |
| Workflow Builder | INCOMPLETE; canonical Live builder screenshot inspected against illustrative reference; the persisted E2E graph is narrower than the 7-node concept and exposes unavailable settings honestly | INCOMPLETE overall; canonical Mock route shows a 7-node simulated run and estimated outputs; local-only behavior is covered, but every preview action remains unaudited | INCOMPLETE overall; canonical Live builder and Runs, Versions, Schedules, Permissions, and Settings sections inspected read-only; run history is empty, only the current saved version exists, schedules and per-workflow permissions are unavailable, and direct Run/Publish are disabled |
| Agents | INCOMPLETE; canonical Mock and Live desktop layouts compared with the reference at a near-review viewport; a long-description profile clipped its status and action labels in Live, fixed in branch with desktop/mobile label-width assertions and inspected Darwin/Linux screenshot baselines; exact viewport comparison remains | INCOMPLETE overall; preview filters/sorting/local mutations have focused E2E coverage; canonical Mock render inspected; no mutations submitted | INCOMPLETE overall; canonical Live profiles, tool permissions, worker-enforced governance, run history, current-only versions, and search/no-match/reset inspected read-only; long-description detail-header clipping reproduced and fixed in branch; no run or profile mutation submitted |
| Projects | INCOMPLETE; no dedicated image reference | PASS: fixture-free empty state and no inventory/run API reads covered on local browser host; other Mock behavior incomplete | BROKEN_INTERACTION reproduced on canonical installed revision: search filters the grid but keeps details for hidden checkout; fixed in branch. Loading/error copy also fixed after controlled E2E reproduction. Changes are not installed yet. |
| Reviews | INCOMPLETE; canonical Live queue and selected local-run detail inspected; no viewport-matched reference comparison | INCOMPLETE overall; preview fixture and request contract have focused coverage; canonical Mock interaction sweep remains | INCOMPLETE overall; canonical Live showed 0 open PRs and 33 local runs for the selected repository; provider/evidence/policy states are unavailable where records are absent; GitHub approve/merge controls were disabled; no write submitted |
| Integrations | INCOMPLETE; canonical Live provider grid inspected; full viewport comparison to integration concept remains | INCOMPLETE overall; category/filter/preview behavior covered by focused tests; canonical Mock interaction sweep remains | INCOMPLETE overall; canonical Live showed control plane, worker, GitHub and CLI readiness; unsupported providers and storage were explicitly unavailable/unconnected and their switches disabled; Infra category filter changed results without writes |
| Reports | INCOMPLETE | INCOMPLETE | INCOMPLETE; canonical authenticated Live Last 90 Days apply and Reset to Last 30 Days verified; provider history settles to explicit unavailable states; other controls remain unaudited |
| Settings | INCOMPLETE; branch selected-rail fix inspected at desktop and mobile; canonical installed selection is stale | REGRESSION reproduced on installed revision: clicking Policies scrolls to the card but leaves Organization Profile highlighted; branch fix passes isolated-browser checks | REGRESSION reproduced on installed revision: clicking Policies scrolls to the card but leaves Organization Profile highlighted; branch fix passes isolated-browser checks; BACKEND_MISSING for organization-setting persistence (#573) |
| Mode switching | NOT_APPLICABLE | PASS: route preserved; mock-only secret returns | PASS: route preserved; mock-only secret absent; no write requests in isolated browser test |

The focused Settings results do not certify every Settings control. The detailed table below records the rest of each
page as incomplete until audited. Settings subviews are explanatory overlays, not distinct routed sections; the
Settings route remains `#settings` while they are open.

## Reference catalog

| Reference | Mapped page / route | Purpose and observed structure | Reconciliation note |
|---|---|---|---|
| `overview-image-gen-1(3).png` | Overview, `#overview` | Monitor-framed overview with navigation, metrics, workflow summary, activity, approvals, runs, evidence, timeline, and analytics | Several shown metrics/actions are unavailable in the actual API; see Overview source and feature docs. |
| `overview-image-gen-1(4).png` | Overview, `#overview` | Same overview content in a full-screen crop | Framing differs from the monitor image; source has one layout and existing desktop crop/proportion specs. No owner decision is recorded choosing one crop. |
| `objectives-image-gen-2(4).png` | Objectives and Planner, `#objectives` | Filters, metrics, list/detail, tabs, milestones, blockers, related PRs, activity, capacity chart | Live reports fields absent from durable records as unavailable. The detail Plan tab is a documented later orchestration feature (`objective-orchestration.md`), so its absence from this older image is not treated as a regression. |
| `product-workspace-image-gen-5(1).png` | Product Workspace, `#workspace` | Product directory and overview, roadmap, objectives, repositories, workflows, files, decisions, stakeholders, releases, delivery metrics | Current product persistence supports a narrower projection; several image cards have no authoritative store. Issues #277, #531, #540, and #544 cover related capability gaps. |
| `agents-image-gen-4(2).png` | Agents, `#agents` | Profile directory, prompt/configuration tabs, performance cards, run history, governance controls | Run history and profile operations have real support; performance/governance fields shown in the image are not all persisted or available. |
| `reviews-image-gen-6(1).png` | Reviews, `#reviews` | PR queue, review detail, diff, evidence, policy gates, checklist, approval and merge actions | The source supports selected GitHub review operations; many scorecards and controls in the image are illustrative and are not inferred as available. |
| `inttegrations-image-gen-8.png` | Integrations and Settings, `#integrations`, `#settings` | Provider grid, configuration rail, profile, policies, permissions, budgets, secrets, controller, notifications, audit | Current approved behavior in `system-settings-and-integrations.md` separates the Integrations grid from Settings and disables unsupported Live writes. The image is not the Live capability contract. |
| `reports-image-gen-7(1).png` | Reports, `#reports` | Scope filters, metric cards, charts, outcome summaries, downloads and narrative | Only metrics backed by complete API evidence are shown in Live; fictional figures in the image are not accepted as requirements. |
| `workflows-image-gen-3(2).png` | Workflow Builder, `#workflows` | Canvas, node palette, inspector, run preview, validate/run/save/publish actions | A concept image; current persisted workflows and executable Objective WorkGraphs have narrower contracts. Unsupported execution controls remain disabled. |
| `workflow_tabs_overview.png` | Workflow Builder tabs | Collage of Runs, Versions, Schedules, Permissions, Settings and the builder | The individual tabs depict illustrative versions, schedules and roles. No persistence/API contract for those features was found. |
| `workflow_runs.png` | Workflow Runs tab | Run summary, history, stages, logs and approval action | Run history is not persisted as workflow-run records; do not show sample runs as Live. |
| `workflow_versions.png` | Workflow Versions tab | Version history, graph diff, restore and publish | Workflow versions/publishing are not implemented as durable operations. |
| `workflow_schedules.png` | Workflow Schedules tab | Calendar, recurring schedule editor and save action | No schedule backend or persistence was found. |
| `workflow_permissions.png` | Workflow Permissions tab | Collaborators, role matrix and protection switches | Organization/workflow RBAC is not enforced; Live Settings explicitly says so. |
| `workflow_settings.png` | Workflow Settings tab | Workflow identity, execution limits, retries, notifications and integrations | Only supported saved graph properties are persisted. Limits and notifications shown in the image have no matching backend configuration. |
| `image-gen-2(3).png` | Mobile concept: Overview, workflow detail, Agents/Reviews | Three phone screens with bottom navigation and quick actions | Composite concept only; it is not a page-by-page mobile reference. Existing mobile E2E specs are the current responsive evidence. |

The seven `workflow_*` tab images explicitly label sample content as “CONCEPT · ILLUSTRATIVE DATA” in the collage or
show values with no corresponding API contract. They are design references, not authority to fabricate Live data.

## Route, mode, and interaction inventory

Top-level links are declared in `dashboard/src/Sidebar.tsx`. `#projects` is a supported/searchable route and is opened
from Product Workspace, but intentionally has no top-level sidebar link. Planner and WorkGraph views are nested in
Objectives rather than separate sidebar routes. `#login` is an authentication route, not a dashboard page.

| Area / route | Reference | Discoverable controls and interactions | Mock behavior | Live dependency / persistence | Existing focused coverage | Status |
|---|---|---|---|---|---|---|
| Shell / all routes | All desktop images; mobile composite | Main navigation, route search (`⌘/Ctrl+K`), mode switch, workspace menu, account menu, notifications, sign-in/out, keyboard focus | Sample identity and fixtures; mode switch changes `?mode=` and keeps route | Session, auth, health, projects/workers/runs; auth and selected domain records persist | `shell.spec.ts`, `auth.spec.ts`, `dashboard-regression.spec.ts` | INCOMPLETE |
| Overview / `#overview` | Two overview images | Objective links, workflow details, activity filters/details, KPI and analytics details, timeline links, search/menu | Fixture projection and local detail dialogs | Objectives, projects, agent runs, workers, GitHub PR/CI history; no fabricated budget or approval data | `overview.spec.ts`, `overview-live.spec.ts`, `home.spec.ts` | INCOMPLETE |
| Objectives / `#objectives` | Objectives image | Product/owner/status/date filters, search, table/cards/Kanban, sort/select/pagination, create/edit, detail tabs, plan and WorkGraph actions | Local objective records and local-only operations | `/api/v1/objectives`, products, workflows, WorkGraphs and governed decisions; objective mutations persist | `objectives-views.spec.ts`, `orchestration.spec.ts`, `workflow-builder-plan.spec.ts` | INCOMPLETE |
| Planner / WorkGraph (nested in Objectives) | Objectives image; phone workflow screen | Plan tabs, graph selection, propose/revise/approve, objective-to-graph navigation, run/review/integration actions | Read-only or disabled for unsupported operations; no live mutation from Mock | Objective orchestration APIs and persisted plan/graph/decision state | `orchestration.spec.ts`, `workflow-builder-plan.spec.ts`, `action-required.spec.ts` | INCOMPLETE |
| Workflow Builder / `#workflows` | Main workflow image and five tab references | Workflow selection, graph canvas tools, palette/search, node selection/settings, drag/layout, validate/save, tab navigation | Local graph editing only; simulated preview is labelled and isolated | Workflow definitions and graph edits persist; Runs has no recorded run, Versions retains only the latest saved version, and schedules/per-workflow permissions are unavailable; direct execution routes through Objective WorkGraph | `workflows.spec.ts`, `workflows-live.spec.ts`, `workflow-builder-plan.spec.ts` | INCOMPLETE |
| Agents / `#agents` | Agents image; phone composite | Search/filter/sort/select profiles, create/edit/duplicate/disable, prompt tabs, import/export, queue/run, review continuation | Fixture-only mutations and clearly labelled sample data | Agent profiles, workers/providers and runs; profile mutations and authorized queue actions persist. Current profile versions are retained; profile variables and per-profile governance settings are unavailable. | `z_agents.spec.ts`, `agents-selection.spec.ts`, `agents-personas-errors.spec.ts`, `z_run_evidence.spec.ts` | INCOMPLETE |
| Projects / `#projects` | No dedicated image | No sample checkout data; route smoke plus fixture-free state and zero project/run requests verified | Search/filter/pagination, row selection, keyboard open, loading/error/empty states, and inventory link; search/detail mismatch fixed in branch | Worker project inventory, heartbeat and local branch state; worker owns filesystem paths | `home.spec.ts`, `keyboard-selection.spec.ts`, `dashboard-regression.spec.ts` | INCOMPLETE overall; search/detail in #574; loading/error copy in #575 |
| Product Workspace / `#workspace` | Workspace image | Product search/filter/select, create/edit/archive, section navigation, repository/workflow links, objective creation, decisions and knowledge actions | Fixture-only edits and local-only notices | Product/objective/repository/workflow/WorkGraph data and governed actions persist; files, release streams, workspace membership, and knowledge remain unavailable where unrecorded | `workspace-preview.spec.ts`, `workspace.spec.ts`, `repository-requests.spec.ts` | INCOMPLETE |
| Reviews / `#reviews` | Reviews image; phone composite | PR/issue queues, filters/search/pagination, detail tabs, diff, comments/review submission, sync, cancel, publish/merge where authorized | Fixture data only; no real review/write operations | GitHub and agent-run APIs; GitHub owns PR approval/merge; evidence/policy/check state remains unavailable without provider records; write actions require authorization and exact selected subject | `reviews-preview.spec.ts`, `github-reviews.spec.ts`, `z_run_evidence.spec.ts`, `action-required.spec.ts` | INCOMPLETE |
| Integrations / `#integrations` | Integrations image | Category filters, provider status menus, key reveal labels in Mock, audit dialogs, provider add controls | Tab-local fixture operations; no provider mutations | Runtime health, session, worker/provider readiness and GitHub checkouts; unsupported providers are Not connected; Live provider setup and status toggles are disabled without control-plane support | `integrations-preview.spec.ts`, `system.spec.ts` | INCOMPLETE |
| Settings / `#settings` | Integrations image | Settings rail, profile fields, policy/permission/budget/secret/controller/notification/audit controls, save/discard/test, update and companion controls; Manage Roles, View Usage, and Manage Secrets open explanatory subviews | Fixture changes are tab-local and reset on reload | No organization profile, policy, budget, secret, notification or audit settings API/store. Managed update and companion pairing use their supported APIs. | `integrations-preview.spec.ts`, `system.spec.ts`, `auth.spec.ts`, `system-update.spec.ts` | INCOMPLETE; rail selection PASS; organization settings BACKEND_MISSING (#573) |
| Reports / `#reports` | Reports image | Time/product/team/workflow/repository filters, apply/reset, chart options, summaries and CSV downloads | Fixture-only report projection | GitHub PR/Actions history and recorded agent-run usage; incomplete data remains unavailable | `reports.spec.ts`, `reports-preview.spec.ts`, `report-summary-metrics.spec.ts`, `reports-csv-export.spec.ts` | INCOMPLETE |
| Login / `#login` | No dedicated image | OAuth sign-in, return destination and retry/error handling | Direct sign-in explanation; no mock credential | Auth configuration/session and GitHub OAuth | `auth.spec.ts` | INCOMPLETE |

### Mode-specific verification

| Claim | Evidence | Status |
|---|---|---|
| Canonical Settings route renders in Live with real runtime facts and unavailable organization settings | Real Chrome tab at the installed `127.0.0.1:8080/?mode=live#settings`; API Online, one worker and real CLI/checkouts shown; config writes disabled with explanation | PASS (Settings only) |
| Canonical Settings route renders in Mock with sample values and local-only controls | Same Chrome tab switched to `?mode=mock#settings`; sample profile, secrets, budgets and notifications visible; no action was submitted | PASS (render only) |
| Mock Settings edits remain fixture-local and Save/Discard, audit export, and section navigation behave as preview actions | `integrations-preview.spec.ts`, 3 passed on 2026-12-01; intercepted API requests stayed non-mutating; Settings controls are explicitly labelled preview-only | PASS (Mock browser fixture; not persistence in Live) |
| Live Settings displays supported runtime facts and disables unsupported settings writes | `system.spec.ts --grep 'settings and integrations'`, 1 passed on 2026-12-01 with isolated control-plane responses | PASS (isolated API fixture); canonical Settings render was inspected, but no Live write is supported or submitted |
| Canonical Live Settings subview links are honest and reversible | Authenticated Chrome on `?mode=live#settings`: Manage Roles displayed that GitHub OAuth identifies users but roles are not enforced; Manage Secrets stated secret management is not implemented; View Usage stated spend, compute and storage are not measured. Escape returned to the Settings page each time. No writes or sensitive values were exposed. | PASS for these three read-only transitions on the canonical installation; other section controls remain unaudited |
| Canonical Live route sweep beyond Settings | Fresh headless context was redirected to sign-in; it had no authenticated session | INCOMPLETE |
| Canonical Live Reports time-range filter applies and Reset restores the default | Authenticated Chrome at `127.0.0.1:8080/?mode=live#reports`; selected Last 90 Days, applied, observed scope and chart captions update, then Reset restored Last 30 Days. Pull-request and Actions histories settled to explicit unavailable states; no report data was changed. | PASS (one read-only filter journey; not a full Reports audit) |
| Canonical Objectives Mock/Live route pair keeps the approved page structure while using mode-specific data | Chrome at the supplied `?mode=live#objectives` and `?mode=mock#objectives` routes; inspected both desktop renders. Live showed 12 persisted objectives and unavailable labels for unsupported fields; Mock showed 42 illustrative objectives. | PASS (render comparison only; not a complete viewport visual audit) |
| Canonical Live Objectives status filter handles no matches and reset, and Plan shows the persisted WorkGraph | Authenticated Live: selecting Completed showed “No objectives match these filters”; resetting restored 12 objectives. Selected `Order Page` and opened Plan; observed a persisted four-unit completed graph with run and PR links. No operation was submitted. | PASS (read-only browser verification; not a persistence mutation test) |
| Selecting each Settings section highlights its rail item and scrolling does not clear it | `npm run test:e2e -- e2e/integrations-preview.spec.ts e2e/system.spec.ts --grep 'local Settings section|settings and integrations routes'`, 2 passed on 2026-12-01. At desktop and mobile widths, the tests select Policies, Permissions, Budgets, Secrets, Controller Configuration, and Notification Rules, verify `aria-current="location"`, then scroll back to Profile and confirm the selected state persists. In canonical Chrome, clicking Policies left Organization Profile highlighted in both modes; clicking Permissions left it highlighted in Live as well. Darwin and Linux screenshot baselines cover the selected Policies state; the Linux image came from the failed CI run and was visually inspected before acceptance. | PASS in Mock and isolated Live test fixtures; canonical installed app still has the regression |
| Agents detail header keeps status and action labels visible with a long profile description | The new long-description assertion failed before the flex fix and passed afterward. `npm run test:e2e -- e2e/z_agents.spec.ts e2e/agents-desktop-preview.spec.ts --grep 'Agents populated desktop layout|Agents layout fits tablet and phone|Agents desktop preview can edit and save'`, 3 passed. Desktop and mobile renders were visually inspected in Chrome on Darwin and Linux; tests check status/action label widths and no mobile horizontal overflow, with platform-specific baselines. | PASS in the isolated Live profile fixture and Mock design preview; canonical installed Live still shows clipped labels until updated |
| Every page route renders in both modes and selected top-level navigation agrees | `dashboard/e2e/dashboard-regression.spec.ts`, isolated Playwright API/control-plane fixture | PASS (route smoke; not full interaction audit) |
| Route/mode navigation, Projects state regressions, and Settings section selection remain covered together | `npm run test:e2e -- e2e/dashboard-regression.spec.ts e2e/home.spec.ts e2e/integrations-preview.spec.ts`, 21 passed on 2026-12-01; isolated local control plane/worker fixture | PASS (browser regression suite; Live API behavior is simulated by the fixture, not canonical installation verification) |
| Sidebar navigation changes routes, Back/Forward restore routes, and Mock/Live mode persists | `dashboard-regression.spec.ts --grep 'sidebar navigation keeps the selected route and mode'`, 1 passed on 2026-12-01 in both modes | PASS (isolated browser/API fixture; does not certify canonical backend behavior) |
| Mode switching on Settings preserves route, drops mock-only secret values in Live, restores fixtures in Mock, and performs no writes | `npm run test:e2e -- e2e/dashboard-regression.spec.ts`, 3 passed on 2026-12-01; includes all routes in both modes and Mock/Live switching on `#settings`. | PASS (isolated browser/API fixture; not managed backend integration) |
| Objectives Mock create/edit stays local and Live reports unavailable fields without fixture leakage | `objectives-views.spec.ts`: Mock create/edit and Live layout/validation tests, 2 passed | PASS (focused browser tests; Live APIs stubbed) |
| Live objective workflow and plan provenance persist through the control-plane APIs | `workflow-builder-plan.spec.ts`: persona/profile/workflow configuration, objective creation, plan proposal and persisted API record checks, 2 passed | PASS (isolated control plane; not managed installation) |
| Live Workflow Builder loads saved node positions and persists graph edits | `workflows-live.spec.ts`: saved-position and edit/save tests, 2 passed | PASS (isolated control plane; not managed installation) |
| Live Agents persists personas and profiles across supported mutations | `z_agents.spec.ts`: persona create/edit/duplicate/disable/profile binding and profile save/disable, 2 passed | PASS (isolated control plane; not managed installation) |
| Live Product Workspace persists a product and objective, then reloads linked records | `home.spec.ts`: product create, objective creation, reload, and product/checkout/workflow linkage, 1 passed | PASS (isolated control plane; not managed installation) |
| Reviews Mock stays isolated and review/queue actions send the expected requests | `reviews-preview.spec.ts` and `github-reviews.spec.ts`; mocked GitHub/API boundary, 2 passed | PASS (UI/API contract only; no real GitHub write) |
| Reports Mock stays fixture-only and CSV exports neutralize formula text | `reports-preview.spec.ts` and `reports-csv-export.spec.ts`, 2 passed | PASS (preview isolation and export safety; report API data stubbed) |
| Reports scope filters apply to the Live snapshot and Reset restores the default scope | `reports.spec.ts --grep 'report scope filters live snapshots by product and resets them'`, 1 passed on 2026-12-01; test starts an isolated dashboard/control plane with stubbed provider histories | PASS (isolated browser/API test only); canonical authenticated Live page mount observed, but filter interaction was not exercised against the managed installation |
| Reports derives delivery metrics only from complete history and suppresses metrics for truncated history | `reports.spec.ts`: complete-history and truncated-history tests, 2 passed | PASS (Live UI/API contract with stubbed provider responses) |
| Objective plan and WorkGraph validation, persistence projection, and decision/review/remediation/integration journey | `orchestration.spec.ts`, 18 passed on 2026-12-01; isolated control plane/worker and fake CLI include offline gating, invalid selections, loading/error/Mock boundaries, and a complete governed run | PASS (isolated end-to-end harness; not canonical installation or real provider) |
| Overview reference hierarchy and canonical Live pending-plan navigation | Mock and Live Overview screenshots visually inspected at the canonical installation; Live Action Required link opened the referenced persisted plan revision and Plan tab without approval | PASS for scoped route and content checks only; image viewport dimensions were not matched to the reference |
| Overview desktop crops, phone summary, actions, and mode boundaries | `overview.spec.ts` and `overview-live.spec.ts`, 12 passed on 2026-12-01; browser tests use the isolated local Playwright fixture for Live API data | PASS for fixture-based browser verification; not managed-installation integration evidence |
| Live Overview reflects connected control-plane and worker facts | `overview-live.spec.ts`: browser page reads from isolated control-plane process, 1 passed | PASS (isolated control plane; not managed installation) |
| Canonical Live Workflow Builder tabs expose persisted state and backend limits | Opened Builder, Runs, Versions, Schedules, Permissions, and Settings without saving. Runs showed no records; Versions showed one current draft only; schedule and per-workflow role writes were disabled; Settings exposed identity/status while limits and providers were unavailable. Direct Run and Publish were disabled. | PASS for the observed read-only states only; no graph/configuration writes attempted |
| Canonical Mock Workflow Builder isolates illustrative graph and simulated run | Opened `?mode=mock#workflows`; the route remained `#workflows`, sample graph and run estimates were labelled simulated; no Run/Save/Publish action was submitted | PASS for mode-route and rendered-state observation; see `workflows.spec.ts` for local-only test evidence |
| Canonical Live Agents search, empty-result behavior, and selected profile context | Authenticated Live search returned two matching profiles, a no-match query showed `No profiles match this search.`, and clearing restored all 18 profiles. The selected profile detail remained visible while filtered out. No profile action was submitted. | PASS for read-only canonical search/filter behavior |
| Filtering an Agents profile preserves selection and unsaved edits | `agents-selection.spec.ts --grep 'Filtering preserves the selected profile and its unsaved edits'`, 1 passed on 2026-12-01; isolated browser with stubbed API responses | PASS for the selected-detail/filter contract in the isolated Playwright test; not managed-installation integration evidence |
| Canonical Live Product Workspace sections reflect available records | Selected the persisted product and visited Objectives, Repos, Files, Decisions, History, Knowledge, Configuration, and Templates. Repos and history exposed connected records; Files and Knowledge were unavailable/empty, Decisions reported no records, and section navigation highlighted Repos when selected. No product/configuration write was submitted. | PASS for observed read-only route, section navigation, and capability states |
| Live Product Workspace supported writes and reload persistence | `home.spec.ts`: product creation, objective creation, reload, and product/checkout/workflow linkage, 1 passed | PASS (isolated control plane; not managed installation) |
| Canonical Live Reviews shows provider-backed PR and local-run states without claiming unavailable evidence | For selected repository, Pull Requests showed 0 open PRs; Local Branches showed recorded runs. Review, evidence, policy, and CI fields were unavailable; GitHub-owned Approve/Merge and unsupported Export controls were disabled. No review operation was submitted. | PASS for the observed read-only states only |
| Reviews Mock fixture stays isolated and Live request contracts target GitHub/API operations | `reviews-preview.spec.ts` and `github-reviews.spec.ts`, 2 passed on 2026-12-01 | PASS (preview boundary and API contract tests; no real GitHub write) |
| Canonical Live Integrations filters and capability states | Control plane, local worker, GitHub credential, and worker CLIs reported connected/ready; storage and unsupported providers reported unavailable/not connected with switches disabled. Infra filter selected and narrowed the grid. No provider mutation submitted. | PASS for observed read-only connectivity and category-filter behavior |
| Integrations Mock filters and local provider actions stay isolated | `integrations-preview.spec.ts`, 3 passed earlier on 2026-12-01 | PASS (Mock preview behavior; no Live provider writes) |
| Projects shows the Live worker inventory and opens repository details | `home.spec.ts`: worker inventory/navigation test, 1 passed | PASS (isolated control plane; #531 and #544 remain open) |
| Projects search keeps selected details aligned and reports no-match state | `home.spec.ts`: regression failed before fix, then passed; no-match grid/detail messages also passed | PASS (isolated API fixture); defect reproduced in canonical authenticated Live before fix; branch fix is not installed |
| Projects Mock shows no sample inventory and makes no project/run API requests | `home.spec.ts`: local-only hostname test, 1 passed | PASS (browser test on local development host, Mock fixtures remain absent) |
| Projects reports pending and failed inventory requests honestly | `home.spec.ts`: controlled pending request and API error, 1 passed after fix | PASS (isolated browser/API boundary; delayed/error states not yet exercised on managed installation) |
| Mock Workflow Builder reference tabs, geometry, and local-only actions work without API traffic | `workflows.spec.ts`: concept tabs and 390×844 states, one test passed | PASS (Mock preview only; concepts are labeled illustrative) |
| Product Workspace Mock overview matches its reference and makes no protected API requests | `workspace-preview.spec.ts`, one test passed | PASS (Mock preview only) |
| Agents Mock labels illustrative data, filters/sorts profiles, and keeps actions fixture-local | `z_agents.spec.ts`: 3 preview tests passed | PASS (Mock preview only) |
| Header search shortcut focuses its input before navigating | Added a visible-ready check before Ctrl+K so the browser test waits for the shell before sending the shortcut. `npm run test:e2e -- e2e/shell.spec.ts --grep 'header search and menus navigate within the local preview' --repeat-each=5`, 5 passed on 2026-12-01; PR #577 CI run 46667084807 passed Go, macOS, and dashboard jobs. | PASS; #555 closed with the focused and CI evidence |
| Live persistence and backend behavior for every feature | Not yet exercised route-by-route against the canonical installation | INCOMPLETE |
| Visual parity for every reference at 1672×941 and 390×844 | Settings navigation, Objectives desktop render pair, and Overview canonical Mock/Live renders have been inspected; full reference-by-reference comparison at both review viewports remains | INCOMPLETE |

## Backend and persistence map

| Capability | Live source of truth | Persistence / operation | Honest current boundary |
|---|---|---|---|
| Dashboard identity and mode | URL plus auth-session response | URL history; OAuth session cookie where configured | Non-local hosts are always Live. Local Mock fixtures never authorize operations. |
| Health, worker readiness and checkouts | `/healthz`, `/api/v1/workers`, `/api/v1/projects` | Worker heartbeat is ephemeral; checkout files stay on worker | UI shows known worker facts, not worker filesystem paths. |
| Objectives, workflows, agent profiles, products | Control-plane API and versioned JSON snapshots | Supported create/edit/archive/workflow/profile operations use current APIs | Fields absent from persisted contracts remain unavailable. |
| WorkGraphs and decisions | Objective orchestration API and durable plan/decision records | Governed actions bind to current graph/decision records | Mock mode keeps operations local or disabled; unknown state is not treated as success. |
| Reviews and publication | GitHub plus agent-run/control-plane APIs | Authorized GitHub review, sync, publication and merge actions | Exact subject and authorization are required; illustrative scorecards are not available. |
| Integrations and organization Settings | Shell facts and worker/provider readiness | No organization-settings persistence API/store found | Live settings controls stay disabled. Secret handling, policies, RBAC, budgets, notifications and audit storage are not implemented. |
| Reports | Complete GitHub history and recorded agent-run usage | Read-only aggregation; CSV download | Missing/truncated source history is reported as unavailable; no synthetic PDF/XLSX data. |
| Workflow schedules/versions/permissions | No endpoint/store found | None | Concept image controls are not Live capabilities and need product semantics before implementation. |

The current architecture already feeds shared page layouts from mode-specific source objects in several domains; see
`docs/architecture/dashboard-modes.md`. The evidence does not justify a dashboard rewrite or cross-page consolidation
pass. Keep evaluating page-local conditionals when making a concrete fix and consolidate only when the shared behavior
is demonstrated.

## GitHub tracking checked

Draft [PR #577](https://github.com/bogdaniel/zenchron-engineering-os/pull/577) contains the branch fixes. CI run 46668735698 passed Go, macOS, and dashboard jobs on head `42f3ed58f38751c387993d626172d3d1dfe5f32f`; human review is pending. The canonical installation was previously observed at `9abf0aca88517721ae843095da806e62e33e9cba`, but its HTTP endpoint was unreachable to shell requests in a later verification attempt. Authenticated Chrome subsequently confirmed read-only Mock/Live switching on `#settings`. Keep issues #572, #574, #575, and #576 open until review, deployment, and canonical verification.

Relevant open issues found on 2026-12-01:

- [#573](https://github.com/bogdaniel/zenchron-engineering-os/issues/573): Live organization Settings persistence needs an approved product/security contract before implementation.
- [#572](https://github.com/bogdaniel/zenchron-engineering-os/issues/572): reproduced Settings rail active-section defect;
  reproduced again in the canonical Mock and Live installation at revision `9abf0aca8851`; fixed and covered in this
  branch, awaiting review/merge and deployment before closure.
- [#574](https://github.com/bogdaniel/zenchron-engineering-os/issues/574): Live Projects search showed a filtered-out checkout in the detail panel; reproduced in canonical browser, fixed in this branch and covered by focused browser tests, awaiting review/merge and deployment.
- [#575](https://github.com/bogdaniel/zenchron-engineering-os/issues/575): Projects grid/detail copy implied no inventory during loading and suggested starting the worker after API failure; controlled browser reproduction, branch fix and regression test recorded; awaiting review/deployment.
- [#576](https://github.com/bogdaniel/zenchron-engineering-os/issues/576): Agents long-description detail headers clipped the status and action labels; reproduced in canonical Live and a focused browser test, fixed in this branch with desktop/mobile label-width regression coverage; awaiting review/deployment.

- [#540](https://github.com/bogdaniel/zenchron-engineering-os/issues/540), [#531](https://github.com/bogdaniel/zenchron-engineering-os/issues/531), and [#544](https://github.com/bogdaniel/zenchron-engineering-os/issues/544): Product Workspace/project creation, folder selection, and unstable worker identity.
- [#277](https://github.com/bogdaniel/zenchron-engineering-os/issues/277) and [#269](https://github.com/bogdaniel/zenchron-engineering-os/issues/269): Product Workspace and broader product-orchestration scope.
- [#468](https://github.com/bogdaniel/zenchron-engineering-os/issues/468): canonical local sign-in and companion-pairing path.
- [#555](https://github.com/bogdaniel/zenchron-engineering-os/issues/555): closed after the five-repeat focused browser run and full PR CI passed.

Related closed issues checked include [#367](https://github.com/bogdaniel/zenchron-engineering-os/issues/367) (Projects Mock
does not fabricate checkouts), [#344](https://github.com/bogdaniel/zenchron-engineering-os/issues/344) (run evidence in the
dashboard), [#437](https://github.com/bogdaniel/zenchron-engineering-os/issues/437) (Settings integration wording),
[#366](https://github.com/bogdaniel/zenchron-engineering-os/issues/366) (first workflow creation), and
[#389](https://github.com/bogdaniel/zenchron-engineering-os/issues/389) (Live Reviews merge). The issue search did not
find an existing Settings rail active-section issue; the verified defect is fixed in source and its regression is covered.

## Focused regression entry points

- Whole-route/mode smoke: `cd dashboard && npm run test:e2e -- e2e/dashboard-regression.spec.ts`.
- Settings navigation and preview interactions: `cd dashboard && npm run test:e2e -- e2e/integrations-preview.spec.ts`.
- Live Settings boundary: `cd dashboard && npm run test:e2e -- e2e/system.spec.ts --grep "settings and integrations"`.
- Objectives Mock/Live behavior: `cd dashboard && npm run test:e2e -- e2e/objectives-views.spec.ts --grep 'Objectives in Mock renders|Objectives in Live uses the approved layout'`.
- Live objective/workflow integration: `cd dashboard && npm run test:e2e -- e2e/workflow-builder-plan.spec.ts --grep 'Live connected journey'`.
- Workflow graph persistence: `cd dashboard && npm run test:e2e -- e2e/workflows-live.spec.ts --grep 'Live workflow keeps saved node positions|workflow graph can be edited and saved to the control plane'`.
- Agents persistence: `cd dashboard && npm run test:e2e -- e2e/z_agents.spec.ts --grep 'Live personas persist through create, edit, duplicate, disable, and profile binding|agent profiles can be saved and disabled from the dashboard'`.
- Product Workspace persistence: `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Product Workspace groups live repositories into persisted products'`.
- Reviews Mock and request contract: `cd dashboard && npm run test:e2e -- e2e/reviews-preview.spec.ts e2e/github-reviews.spec.ts --grep 'local Reviews mock uses its fixture|Reviews syncs provider queues and submits GitHub PR reviews'`.
- Reports preview and CSV safety: `cd dashboard && npm run test:e2e -- e2e/reports-preview.spec.ts e2e/reports-csv-export.spec.ts`.
- Reports complete/truncated history: `cd dashboard && npm run test:e2e -- e2e/reports.spec.ts --grep 'Reports derives GitHub delivery metrics from complete pull-request history|Reports suppresses GitHub delivery metrics when PR history is truncated'`.
- Objective plan end-to-end harness: `cd dashboard && npm run test:e2e -- e2e/orchestration.spec.ts --grep 'plan approved in the dashboard runs through decision, review, remediation, and integration'`.
- Live Overview connection state: `cd dashboard && npm run test:e2e -- e2e/overview-live.spec.ts --grep 'dashboard displays the connected control plane and local worker'`.
- Projects worker inventory: `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects page shows the live local worker inventory'`.
- Projects search/detail, Mock isolation, and loading/error copy: `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects search keeps checkout details aligned|Projects Mock remains empty|Projects loading and failure states'`.
- Workflow Builder Mock references: `cd dashboard && npm run test:e2e -- e2e/workflows.spec.ts --grep 'local Workflow Builder mock preview uses its fixture without API reads or writes'`.
- Product Workspace Mock overview: `cd dashboard && npm run test:e2e -- e2e/workspace-preview.spec.ts`.
- Agents Mock preview: `cd dashboard && npm run test:e2e -- e2e/z_agents.spec.ts --grep 'Agents local design preview labels illustrative metadata without API reads|Agents local preview filters and sorts profiles without API writes|Agents preview actions update only the local fixture'`.
- Header search regression: `cd dashboard && npm run test:e2e -- e2e/shell.spec.ts --grep 'header search and menus navigate within the local preview'`.
- Keep page-specific contract tests in their existing specs; this matrix is not evidence that every interaction has been exercised.

## Remaining audit work

All non-Settings interactions, full Live persistence journeys, visual comparisons for the remaining references, and the
remaining desktop/mobile states are `INCOMPLETE`. Do not mark those areas complete based only on the source, this
matrix, or the route smoke suite. Continue adding item-level rows and evidence here as each page is audited.
