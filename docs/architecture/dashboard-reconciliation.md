# Dashboard reconciliation and regression inventory

## Current integration status (2026-12-05)

PR #577 was merged to `main` at `d62422d71dc887cdebf5aed79975279a26c11189`. The canonical installation now runs
`b47258d52ec355ee37b6df903a4de1112721d0f1`. Authenticated read-only Chrome verification on 2026-12-04 mounted all ten
Live routes and confirmed the Settings rail's visible selected state and in-page scroll. Issue #572 was closed after
that deployed check and focused Mock/Live regression coverage; #578 was closed on 2026-12-03 after canonical
Workflow Builder save/reload verification. Issue #593 was closed after canonical Mock Reviews confirmed filtered-out
selection does not expose stale PR details. Issue #573 remains open because the operator-managed organization/access
policy is not configured, so its authorized Live profile write cannot be exercised. Issue #594 remains open for
reference-by-reference and remaining-state visual review. The dated notes below preserve evidence and GitHub state
as observed when written; older open-PR, pre-deployment, and issue-state references are historical, not current claims.

Latest canonical check: `zenchron-engineering doctor` resolves the valid entrypoint to installed revision
`b47258d52ec355ee37b6df903a4de1112721d0f1`, but `GET http://127.0.0.1:8080/healthz` returned connection refused.
The authenticated Chrome tab rendered the installed Live Overview after switching from Mock, showing 13 open
objectives and one pending Action Required item while Plan Approvals remained unavailable. This was a current-tab
observation, not a fresh service-health check. `./dev.sh` then ended with `managed control plane did not report the
active release; dashboard was not opened` and `context deadline exceeded`. No Live write was submitted; fresh canonical
service verification remains unavailable.

Current reconciliation evidence and its focused empty-state assertion are in open PR
[#617](https://github.com/bogdaniel/zenchron-engineering-os/pull/617). The current application/test head
`4f45bd9b0f6a4430af34bfa9057d08ed30eb9716` passed exact-head push CI [47455031291](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47455031291)
and PR CI [47455035869](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47455035869) on 2026-12-05.
The PR is a progress checkpoint; it does not claim completion of the full dashboard audit. Its documentation records
the worker's origin-comparison bypass conditions.

Issue #538's publication error path is covered by isolated control-plane and browser tests. A follow-up worker check
now distinguishes unrelated local/origin history before the planner creates a worktree or starts its provider, and
the control-plane regression verifies the refusal is persisted as the planner's invalid-plan problem. These checks
use a local bare Git remote and fake CLI; canonical Live planner verification remains unverified. Code head
`45598b3458fb421bec0f6820fda790e902c851ee` passed exact-head CI in push run
[47403531485](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47403531485) and pull-request run
[47403542283](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47403542283).

A follow-up compact-card size check exposed a remaining one-pixel Mock mismatch: the reference condition node is
126×48, while its text-driven grid rendered at 126×49. The condition node now has an explicit 48px height and a
3px row gap; all five compact node variants are asserted against reference dimensions in the Mock browser test,
and the Live browser test verifies the shared 53px reviewer-card height. The focused Mock/isolated-Live checks passed
2 tests with `cd dashboard && ZENCHRON_E2E_DASHBOARD_PORT=4183 npm run test:e2e -- e2e/workflows.spec.ts
e2e/workflows-live.spec.ts --grep 'local Workflow Builder mock preview uses its fixture without API reads or writes|workflow graph can be edited and saved to the control plane'`.
The first exact-head Linux CI runs on `f4bf50a` failed the all-route screenshot by 566 pixels; the local Darwin run
differed by 530 pixels because the Workflow Builder page baseline still showed the old condition-card height. I
inspected the local and retained Linux captures against the workflow mock, refreshed both platform baselines, and
reran the focused all-route, Mock/Live Workflow Builder screenshot and persistence checks (3 passed).
The canonical installation remains on its pre-fix revision until PR #617 is reviewed and deployed.

Projects issues [#574](https://github.com/bogdaniel/zenchron-engineering-os/issues/574) and
[#575](https://github.com/bogdaniel/zenchron-engineering-os/issues/575) are closed after authenticated canonical Live
verification of filtered selection, no-match feedback, pending/error/empty states, and worker recovery guidance.
Their earlier "pending canonical check" entries below record the state at the time; final acceptance evidence is in
the Projects follow-up section.

An earlier dashboard behavior change on draft PR #617 corrected the Live Workflow Builder card sizing issue
(`f5b653e`). It shares the 89×94 compact CSS with Mock and now verifies both CSS and rendered dimensions in Live. The
first exact-head full CI run [47344592639](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47344592639)
passed Go and macOS and 240 dashboard tests, but failed the populated Live screenshot because the Linux baseline still
showed 99% zoom. I inspected the retained actual/diff images, confirmed the intended 100% canvas fit and 89×94 cards,
and updated the Linux baseline. The focused Mock/Live Workflow Builder suite passed locally (5 tests), including Live
CSS/rendered-size and title-fit assertions. The Linux baseline correction at `5ac60cadd54c5c457756e35e93a08a6d2e1e0cdf`
passed exact-head full CI in [run 47351323974](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47351323974)
(Go, macOS, dashboard typecheck/build, full Playwright, first-workflow browser check, and file-size check). The earlier
Objective unavailable-deep-link screenshot change and inspected Darwin/Linux baselines passed
exact-head full CI in [run 47328086670](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47328086670). Issue #618 awaits the
owner's choice of mobile WorkGraph navigation; #573 still requires the operator-managed access policy for a canonical
settings write. Follow-up commit `cf97ed8a07e5e305a4b103a1190295c96ae62c6d` adds the missing Agent Task card
assertion for exact compact dimensions and title fit; its focused Live browser test passed 1 test, and full exact-head
CI passed in [run 47377586154](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47377586154).

The latest evidence-only branch head `04eea8cfb1d78a13c629b824c50bd123ad0cd8f6` also passed exact-head full CI in
[run 47354066277](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47354066277), including Go, macOS,
dashboard typecheck/build, full Playwright, first-workflow browser verification, and the file-size check.

Exact-head full CI for `6ffcb3c797e0a7f0fc7d25bd9c5c2861b618c0b3` passed in
[run 47358551279](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47358551279), including Go, macOS,
dashboard typecheck/build/full Playwright, first-workflow browser verification, and the file-size check.

Authenticated read-only Chrome verification on 2026-12-04 confirmed the deployed Settings rail updates its selected
state when Policies is clicked, correcting the installed #572 behavior. Live Organization Profile fields and
unsupported policy, secret, notification, and audit actions are disabled and describe their control-plane limits;
runtime and worker values are populated from the installed system. No settings write was submitted. Exact-head CI
run [47230087513](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47230087513) passed Go and macOS;
dashboard typecheck/build passed, but Playwright had 233 passes and 2 failures because the new scrolled-state
screenshots lack Linux baselines. This run is failed and must not be reported as green.
The two retained Linux screenshots were inspected and added as platform baselines. The focused Mock/isolated-Live
Workflow Builder screenshot specs then passed locally (2 tests). Exact-head full CI on commit
`e627a93f87d650d534dd4fba1f5ebb747f7f69da` passed in [run 47232162894](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47232162894): Go, macOS, dashboard typecheck/build and all 235 Playwright tests, plus the first-workflow browser test.
The follow-on reconciliation-only commit `ddadfe63e36ea3fe60db37e095a27a7a61820c07` also passed exact-head full CI in [run 47233518275](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47233518275).

Latest canonical check during this continuation: `zenchron-engineering doctor` reports the canonical entrypoint is
valid and resolves to installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1`; an authorized local
`curl http://127.0.0.1:8080/healthz` returned HTTP 200 at that revision. Authenticated Chrome loaded Live
`#workflows` and the persisted `E2E executable flow` v4 without submitting a workflow write. On initial load the
canvas reported 166% zoom. Read-only inspection measured a standard 89×94 CSS card at 148×156 rendered pixels and
the Agent Task card at 89×102 CSS pixels / 148×170 rendered pixels because its title wrapped. This reproduces the
reported mismatch in the installed app. Branch fix `f5b653e` caps the initial fit at 100%, fixes compact card sizing
and prevents title wrapping; its isolated-Live browser test now explicitly covers Agent Task width, height and title
fit. The focused test passed locally, but the canonical installed dashboard remains on the pre-fix revision pending
PR #617 review and deployment. An earlier branch-UI check at `127.0.0.1:4173` showed the same Live workflow at 100%
and at the reference card scale; that did not install the branch into the canonical dashboard.

Status as of 2026-12-04. This is a working matrix: `PASS` means a behavior was exercised and observed, not merely found
in source or a test. `INCOMPLETE` means the row has not had a full real-browser interaction audit in both modes.

## Historical issue and PR status before the accidental merge (2026-12-03)

- The current branch contains fixes for 22 tracked dashboard defects: #303, #572, #574–#576, #579–#585,
  #591–#593, #595–#601. These issues remain open until the reviewed branch is deployed and their acceptance
  checks are verified; implementation and isolated tests do not count as issue closure.
- The owner-approved Live Settings and Workflow Builder scopes (#573 and #578) are implemented on the branch but
  remain open pending review, deployment, and canonical authenticated verification. They are feature issues, not part
  of the 22-defect count.
- #594 has deterministic desktop/mobile screenshots for all ten routes in both modes, but reference-by-reference and
  additional-state comparisons remain incomplete. The unrelated shell E2E flake #555 is closed.
- At the time this status was recorded, PR #577 was open and unmerged. Latest application/test head
  `d4087a24f657b7b927c4239529382e1e3c4beda4` passed
  full CI [47059198600](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47059198600). The later
  documentation-only head `26b04e32a4ba72ab5275b8c449cac59dbddaf42c` also passed exact-head full CI
  [47063133393](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47063133393). GitHub reports the PR
  mergeable; the recorded reviews are comments, not an owner approval. The canonical service remains on older revision
  `9abf0aca`, so authenticated post-deployment checks remain pending.

## Evidence and boundaries

- The documented `./dev.sh` launcher restored the canonical service when run with local-network access. `/healthz` returned HTTP 200 at installed revision `9abf0aca88517721ae843095da806e62e33e9cba`. Fresh authenticated Chrome opened Live `#settings`: organization profile fields and unsupported writes were disabled; the runtime panel showed actual controller, worker, and checkout facts. Clicking Policies still left Organization Profile highlighted, reproducing #572 on the installed build; the desktop screenshot was visually inspected. Switching Live → Mock → Live preserved `#settings`, changed from the real signed-in identity/runtime facts to the illustrative Alex/Core Product fixture and back, and submitted no operation. This confirms the installed mode boundary and the outstanding #572 baseline, not the unmerged branch fix.
- Fresh verification on checkout `f79b340` passed `npm run test:e2e -- e2e/dashboard-regression.spec.ts` (4 tests) and `npm run test:e2e -- e2e/system.spec.ts` (9 tests). The first covers all ten routes in Mock/Live at desktop/mobile sizes, navigation, mode isolation, and Settings history; the second covers unsaved drafts, failed/successful Settings saves, the section rail, and runtime capability states. Both use the isolated test control plane/worker, not the canonical installation. The existing Mock/Live Settings baselines at 1672×941 and 390×844 were visually inspected against `mocks/inttegrations-image-gen-8.png`; the reference has no mobile counterpart. A current `/healthz` request to the canonical `127.0.0.1:8080` fails with connection refused, so no authenticated Live verification was possible.
- In this continuation `./dev.sh` returned exit status 0, but follow-up probes to `127.0.0.1:4173`, `:8080`, and `:8083` all failed to connect. A prior retry reported `managed control plane did not report the active release: context deadline exceeded`. No authenticated canonical interaction or Live write was performed; treat post-deployment checks as pending.
- The canonical managed dashboard is `http://127.0.0.1:8080`; its installed revision during this audit was
  `9abf0aca88517721ae843095da806e62e33e9cba`. The source branch under review is separate from that installed binary.
- Earlier canonical evidence below records authenticated read-only inspection on the installed build. On the latest
  continuation, both `127.0.0.1:8080` and `127.0.0.1:4173` refused connections and the CUA browser bridge reported its
  access host unavailable. No canonical state was inspected or changed during that check. Focused browser suites use
  isolated fixtures.
- During this continuation, the sandboxed loopback probe returned `operation not permitted`. An authorized local
  network check returned HTTP 200 from `/healthz` at installed revision `9abf0aca88517721ae843095da806e62e33e9cba`.
  Native Chrome initially showed sign-in; continuing with the already-authenticated GitHub session loaded Live
  `#settings`. Clicking Policies again left Organization Profile selected, reproducing #572. This was read-only; no
  settings form or operation was submitted. The browser bridge's inventory remains unavailable, but native Chrome
  access works.
- Authenticated Chrome on `9abf0aca8851` inspected Product Workspace Live: actual persisted products, objectives,
  linked checkout and WorkGraph/configuration history appeared; Knowledge reported no recorded entries. Switching
  Settings Live → Mock preserved `#settings` and changed the values/source. In both modes clicking Policies left
  Organization Profile highlighted. On installed Mock `#workspace`, selecting Knowledge changed the active tab but
  rendered a blank section. No product, organization or settings data was changed. The Mock blank-section fix passes
  branch E2E and awaits PR #577 deployment.
- On this resumed turn, the authenticated browser bridge reported that its browser access host was unavailable.
  `curl http://127.0.0.1:8080/api/v1/system/status` could not connect; the documented `./dev.sh` launcher returned
  successfully, but the port remained unavailable. No canonical Live state was inspected or changed in this turn.
- At one status check on 2026-12-02, `./dev.sh` exited with `managed control plane did not report the active release:
  context deadline exceeded`; ports 8080 and 4173 refused connections, and the CUA browser access host was unavailable.
  Later in this audit, the existing authenticated Chrome session reached the canonical installation again; the
  read-only evidence is recorded below. This was an availability interruption, not an application test failure.
  At the time of this observation, PR #577 was open; GitHub reported `mergeable: true`, with no conflict, but
  `mergeable_state: blocked`. The
  connector does not expose the exact blocking branch rule. Full CI run
  [46955937579](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46955937579) passed on exact
  application/docs head `c58a93e87ca31df02d79c7663678d94f85fd59ed`, including Go formatting/vet/tests/build and
  file-size checks, macOS, dashboard typecheck/build/full Playwright, and first-workflow browser checks. Four older
  review threads are resolved/outdated; the current Playwright clock review is also resolved after the fix and
  repeated focused test recorded below. Issues #573 and #578 remain open pending canonical authenticated
  persistence verification.
- Source branch `fix/dashboard-reconciliation` is proposed in
  [open PR #577](https://github.com/bogdaniel/zenchron-engineering-os/pull/577) against the installed revision above.
  Code/test head `f0cf295` passed full CI run
  [46876277255](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46876277255) (Go, macOS, full
  dashboard Playwright, and first-workflow browser suite). Run
  [46877711955](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46877711955) on `6ff9cc1` passed
  Go and macOS but found one intermittent Mock Integrations dialog failure (205 browser tests passed). The focused
  rerun passed after the spec began waiting for the context menu's exit before asserting Escape closes the dialog;
  updated full CI on `f77a6ea` passed run
  [46879054320](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46879054320), including Go, macOS,
  full dashboard Playwright, and first-workflow browser checks. The PR is unmerged and the branch is not installed at
  port 8080, so post-deployment verification remains outstanding.
- Latest Product Workspace code head `75d3b36` fixes the installed Mock Knowledge blank section and removes a
  redundant Knowledge “View All” button in both modes. The Mock preview and Live fixture Workspace suites passed 18
  tests; the new View All regression assertion failed before removal and passed afterward. Desktop 1672×941 and mobile
  390×844 screenshots were inspected. Typecheck, dashboard build, `go vet ./...`, gofmt, and the file-size check passed.
  The GitHub workflow-run query returned no runs and combined commit status returned no statuses for this head; no
  exact-head CI result was available yet. At that time, PR #577 remained open and the installed build still needed
  deployment.
- The canonical authenticated Chrome session was inspected at the supplied URLs:
  `http://127.0.0.1:8080/?mode=mock#settings` and `http://127.0.0.1:8080/?mode=live#settings`. Switching only
  `mode` preserves the Settings route and uses the same page layout. The same parameter-only route pattern was
  observed for Overview: `?mode=mock#overview` and `?mode=live#overview`. Both modes use the same shell and page
  hierarchy while mode-specific providers supply their distinct data and capability states. Live showed real runtime
  facts and disabled settings writes for which there is no control-plane persistence. Mock showed illustrative sample
  settings. No settings data was changed or submitted.
- In a follow-up authenticated Chrome check, selecting Mock changed the address from `?mode=live#settings` to
  `?mode=mock#settings`, showed sample identity/settings/secrets and kept the Settings route. Selecting Live restored
  `?mode=live#settings` and the real session/runtime values. Repeated this check on 2026-12-02 at the supplied local
  installation: the same Settings layout rendered for both modes, the identity and capability data changed, and the
  route remained `#settings`. The user-facing mode switch did not submit settings.
- On this resumed turn, authenticated Chrome rechecked the canonical installation after the existing launcher
  restored it; the verified installed revision remains `9abf0aca88517721ae843095da806e62e33e9cba`. Live `#settings`
  showed unavailable organization fields and actual runtime facts; clicking Policies left Organization Profile
  selected, reproducing #572. Switching only `mode` produced Mock `#settings` with fixture values and preserved the
  route. No settings or other operation was submitted; this does not verify PR #577's not-yet-installed fix.
- On the latest resumed check, `./dev.sh` restored the canonical local service at revision `9abf0aca8851`. Authenticated
  Chrome again showed Live Settings with unavailable organization fields and real runtime facts; clicking Policies
  left Organization Profile highlighted. No data operation was submitted. This reconfirms installed #572, not the
  branch fix. GitHub CI run [46973708376](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46973708376)
  is running on PR head `126b67a44c4fcd92123e9101e6c4d603095f700a`: Go and macOS have passed; dashboard Playwright is
  still running.
- The authenticated canonical Live browser reproduced issue #592: after scrolling down Integrations, clicking the
  fixed Settings sidebar link navigated to `?mode=live#settings` but retained the prior deep vertical offset, leaving
  Settings initially scrolled to its lower cards. The screenshot showed the lower Settings content while the fixed
  main Settings navigation was highlighted. No form was submitted or data changed. This is the installed revision
  `9abf0aca8851`; the shared `goToPage` fix is on open PR #577 and is not installed yet. Full CI run
  [46804262488](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46804262488) passed all jobs on
  branch head `e367285003c35e0314ad89cf309c9ec75957d72a`.
- Authenticated Chrome on the installed revision `9abf0aca8851` switched Live → Mock → Live on all ten supported
  routes: Overview, Objectives, Workflows, Agents, Projects, Product Workspace, Reviews, Integrations, Reports, and
  Settings. Each switch changed only `mode`; the route hash and selected radio matched the chosen mode. Projects was
  opened directly because it intentionally has no top-level sidebar item. No data operation was submitted; this
  verifies canonical route/mode behavior, not every page's provider data or network traffic.
- At the start of the resumed audit, `127.0.0.1:8080` refused connections and the browser bridge inventory was
  unavailable. The documented `./dev.sh` launcher restored the existing canonical installation (it runs the installed
  `~/.local/bin/zenchron-engineering start` command); both supplied Settings URLs returned HTTP 200. Authenticated
  Chrome then confirmed that switching Live → Mock → Live changes only `mode`, keeps `#settings`, and changes identity,
  settings data, and capability states without submitting settings. The Live page visually showed unavailable,
  disabled organization-setting writes and real runtime facts; Mock showed editable sample configuration and secret
  names. Clicking Policies in Live still left Organization Profile highlighted, reproducing the installed regression;
  the branch fix is not installed yet. The local browser sweep was read-only. Focused Playwright tests remain isolated
  fixture tests and do not replace this canonical observation or certify other Live operations.
- On the next continuation, port 8080 was down again. `./dev.sh` first timed out while checking the active release;
  rerunning the canonical launcher with local-network access restored it. The supplied Live URL returned HTTP 200.
  Authenticated Chrome displayed installed revision `9abf0aca8851`; clicking Policies again left Organization Profile
  highlighted, and the screenshot confirmed the installed #572 regression. No settings or other Live data was changed.
- On the authenticated canonical installation (`9abf0aca8851`), a reload initially redirected to sign-in;
  continuing with GitHub restored the session and `/?mode=live#workflows` loaded the persisted `E2E executable
  flow` draft at v2. Runs showed no associated history and disabled execution actions; Versions showed one current
  revision; schedule and permission actions were explicitly unavailable; Settings displayed persisted name,
  description, and status with Save enabled. The side-effect-free Validate action succeeded with “Executable
  workflow configuration validated · saved identity v2”. No create or save was submitted: saving increments the
  revision and creating a workflow would leave a durable test record. Switching Mock then Live changed only the
  mode and preserved `#workflows`; the Mock fixture did not appear in Live. This corrects the earlier 401
  observation: it was an expired session, not a workflow-list API failure. The reviewed PR build remains
  undeployed, so its save journey still needs canonical verification.
- Latest authenticated canonical Live `#workflows` review (2026-12-02, installed revision
  `9abf0aca8851`) visually inspected the Builder canvas and Settings tab, and opened Runs, Versions, and Schedules.
  Runs has no associated records and disabled run/export/review actions; Versions shows only the persisted v2
  revision and disables publish/restore; Schedules has explicit unavailable copy and disabled actions. Settings
  loads the saved name, description, and Draft status; repository, target branch, limits, retries, connected
  services, notifications, and audit are unavailable. The installed Settings subtitle still promises execution
  budgets, recovery, and integrations; the source branch already replaces it for Live with an accurate supported-
  fields explanation. This is a pre-deployment visual difference, not a new source defect. No control that writes
  data was activated; Live save/create persistence remains unverified against the canonical installation.
- Authenticated canonical Live save/reload verification (2026-12-02, installed revision `9abf0aca8851`): saved the
  unchanged `E2E executable flow` definition through the existing Save action. The UI confirmed “Saved v3”; after
  reload, Settings still loaded the same name, description, and Draft status, and Versions showed exactly one current
  persisted revision, v3. This real write verifies that the installed save path persists the definition and revision;
  it does not verify PR #577, which is not installed. Only revision metadata advanced (v2→v3); the graph and supported
  settings were unchanged. Keep #578 open until the reviewed build is deployed and verified.
- During objective form validation inspection, a titled audit record was submitted to the canonical Live control plane.
  The Create form correctly treats title as its only required field; the record is now persisted. The objective API
  exposes create and patch but no delete or archive operation, so there is no supported cleanup path. No further
  changes were made to it. This is an audit-side data mutation, not evidence that objective validation is defective;
  do not treat the record as a product fixture.
- At the canonical installation, the Mock Overview screenshot was visually inspected against
  `mocks/overview-image-gen-1(4).png`; the major page hierarchy and card layout align. The Live Overview screenshot
  uses the same shell and page components, with an Action Required panel and real unavailable/loading states that
  change the vertical placement of lower cards. The pending-action link opened the exact persisted plan revision in
  Objectives and selected its Plan tab; the approval action was not submitted. This is a scoped visual/navigation
  check, not a full Overview interaction audit or a viewport-matched screenshot comparison.
- On the installed revision `9abf0aca88517721ae843095da806e62e33e9cba`, clicking the `Policies` rail item in both Mock
  and Live left `Organization Profile` highlighted; clicking `Permissions` in Live did the same. This reproduces issue #572
  in the canonical installation. On 2026-12-02, the same `#settings` route was switched from Live to Mock by changing
  only `mode`; Policies left Organization Profile highlighted in both modes, as confirmed in the rendered screenshots.
  The branch fix and isolated-browser regression checks are present but are not installed at port 8080 yet.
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
- The 16 tracked image assets in `mocks/` were opened and inspected. Several show conceptual sample data or controls
  the current API does not provide. Their values and apparent success states are not backend contracts.
- Functional code head `eb95966c99895c190301017d4d8f9da1220ca033` passed exact-head full CI run
  [46920565066](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46920565066), including Go, macOS,
  dashboard typecheck/build, full Playwright, and first-workflow browser checks. The added all-route Mock network
  isolation check passed locally (3 tests); the Settings authorization middleware check passed with `-race`.
- Workflow Builder visual comparison: the Mock route screenshot and `workflows-image-gen-3(2).png` share the same
  shell, palette/canvas/inspector arrangement, and run-preview hierarchy. Their exact spacing and crop differ, and
  this comparison did not assess the 390×844 state. The tab collage depicts unsupported conceptual data. The owner-approved #578 contract now governs Live: current persisted version only, no workflow-linked run history without reliable association, and unavailable schedules, permissions, direct run, publish, and historical actions.
- Integrations visual comparison: `inttegrations-image-gen-8.png` and the Mock route baseline share the provider-grid
  and Settings-card arrangement. In the Live route baseline, genuine control-plane and worker cards create an
  additional grid row; dependent content moves down, while unsupported providers and secret values remain
  unavailable. These route baselines use isolated API fixtures; the comparison is not canonical Live evidence.
- Objectives visual comparison: `objectives-image-gen-2(4).png` and the deterministic Mock baseline share the KPI,
  filter, objective table/detail, and capacity-chart hierarchy. The reference is composed inside a monitor frame, so
  its image dimensions are not the dashboard viewport dimensions; exact visual comparison needs the application
  screen inset aligned to a browser viewport. The raw images do not establish a spacing regression.
- The all-route regression now captures viewport screenshots for all ten routes in both modes at 1672×941 and
  390×844, with a fixed locale, timezone, and browser clock. Its focused local Playwright run passed and generated
  40 macOS baselines from isolated API fixtures; the Live Overview image shows the explicit empty/unavailable state,
  not Mock sample values. CI run [46847093967](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46847093967)
  confirmed Linux needed separate platform snapshots (all 40 failures were missing snapshot files). I inspected the
  40 Linux screenshots from its retained test artifact and added them as Linux baselines. Full CI run
  [46849471300](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46849471300) then passed Go, macOS,
  dashboard typecheck/build, full Playwright, and first-workflow browser jobs on this baseline commit. These fixture
  images are not screenshots from the authenticated installation, and per-page reference comparisons remain
  incomplete, so #594 stays open.
- The route and control inventory below is source-derived. Only rows with observed browser actions/screenshots are
  marked `PASS`; the rest remain `INCOMPLETE` until their interactions are exercised.

## Mock/Live architecture findings

- The shell routes both modes to the same page components for Overview, Objectives, Workflows, Agents, Projects,
  Workspace, Reviews, Integrations, Reports, and Settings. Pages receive a preview flag or sample-data input, while
  Live queries use the control plane and workers. Mode-specific flags and fixture paths span 14 TSX modules; the target
  architecture is only partly realized.
- Workflow Builder and Settings already share their page layouts and controls. Their data/operation sources differ:
  `useMockWorkflows` versus `useLiveWorkflows`, and `useMockSystem` versus the organization API and Live system facts.
- The authenticated canonical Live → Mock Projects switch retained 52 cached Live checkouts under the Mock “No sample
  data” badge. Live-only queries are disabled in Mock but their React Query cache remains populated; `main.tsx` now
  withholds those cached values at the shared app-to-page boundary while preserving Live data when Live is selected.
  The canary-based Playwright regression failed before the fix and passed afterward. Issue #595 tracks post-deployment
  confirmation; no dashboard-wide architecture rewrite was needed.
- A reproduced Mock regression showed that workflow-level fixture data for Agent Router advanced settings was being
  reused for whichever node was selected. The repair scopes that fixture to Agent Router and labels other selected
  components' settings unavailable. It preserves the shared inspector and mode-specific source boundary.
- This evidence supports incremental consolidation at existing data-provider boundaries when a concrete page defect
  exposes duplicated or misplaced mode logic. It does not show a need for a dashboard-wide refactor; further shared
  extraction remains tied to a specific duplicated rule or regression.

## Dashboard reconciliation matrix

`INCOMPLETE` means the full reference and interaction audit has not been completed. A scoped pass is named explicitly;
it does not imply the whole page is complete.

| Area | Visual | Mock | Live |
|---|---|---|---|
| Overview | INCOMPLETE; both desktop references show the same card hierarchy: `(3)` is monitor-framed and `(4)` is a full-screen crop; the Mock 1672×941 baseline aligns closely with `(4)`. The mobile composite's Overview phone and 390×844 Mock baseline share KPI cards, activity, and bottom navigation. Both desktop references say “View Runs”; current Mock/Live show “Open Objectives” because there is no direct workflow-run destination (`#578`). The 2026-12-04 comparison of `overview-image-gen-1(3).png` with the 1672×941 Mock baseline confirmed the same five KPI cards, workflow/activity row, four status cards, and code-review/timeline/analytics row; the reference’s monitor frame prevents exact viewport-crop calibration. Text and sample values differ as expected. Live adds real Action Required and availability states; remaining mobile/reference-state comparisons remain | INCOMPLETE overall; canonical Mock fixture render inspected; focused `overview.spec.ts`, `overview-live.spec.ts`, and route/mode regression suite passed 22 isolated Playwright tests on 2026-12-02 across desktop crops, mobile summary, activity/analytics actions, route navigation, Action Required deep links, and Mock/Live boundaries | INCOMPLETE overall; canonical Live render, pending-plan deep link, All Activity overlay and Analytics selector inspected read-only; the same 22 isolated Playwright tests covered Live connection, no-write and unavailable/error states; no canonical write journey was attempted. On 2026-12-03, populated Live desktop/mobile screenshots were added to `overview-live.spec.ts`; focused local Playwright passed (1 test), and Darwin and Linux baselines were captured and visually inspected. Exact-head full CI [47041604474](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47041604474) passed with both snapshots. On 2026-12-04, `overview-live.spec.ts` added element screenshots for the Live approvals-loading and approvals-unavailable states; each focused local spec passed, and both platform baselines were inspected. Error-state exact-head CI [47305279842](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47305279842) passed with 240 dashboard tests. Loading-state CI [47308827412](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47308827412) had 239 dashboard passes and one failure because the Linux baseline was absent; the retained Linux capture was inspected and added. Exact-head full CI on `6c778b3733d612e8be2f90af105f56de8be21e8f` passed in [47310301363](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47310301363), with 240 dashboard tests and the first-workflow browser check. On 2026-12-04, branch Live at `127.0.0.1:4173` loaded canonical pending approval data: Action Required and Plan Approvals showed the same objective and revision-1 Pending destination; their links had the same URL. The screenshot was inspected and no operation was submitted. Installed Live `b47258d` still has the mismatch until deployment. The route and reference-state audit remains incomplete |
| Objectives | INCOMPLETE; re-inspected `objectives-image-gen-2(4).png` beside the deterministic 1672×941 Mock baseline on 2026-12-03: KPI/filter controls, selected table row, detail tabs/cards, and planning chart preserve the reference hierarchy. The monitor bezel prevents a direct viewport crop match; exact pixel spacing remains unverified. The 390×844 baseline was also inspected: filters stack, fixed bottom navigation remains visible, and the route screenshot regression asserts no horizontal overflow. There is no Objectives-specific phone reference. The unavailable deep-link desktop screenshot was added; the Darwin and Linux captures were visually inspected. The subsequent exact-head run [47328086670](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47328086670) passed all CI jobs after the inspected Linux baseline was checked in | INCOMPLETE overall; canonical Mock Table/Cards/Kanban and Planning/Roadmap transitions inspected; selected objective persisted across views. A Live-only objective deep link previously displayed the first unrelated Mock fixture; branch fix now shows an unavailable state, verified by a focused browser regression and desktop screenshot assertion. The focused test passed locally against the isolated fixture; broader page suite previously passed 16 tests | INCOMPLETE overall; canonical Live route, empty-result filter/reset, and persisted Plan/WorkGraph detail inspected. Form required-title validation rejected a blank submission; a subsequent titled audit submission created persisted Live data, and the backend has no delete/archive operation. Focused mode-switch regression confirms the exact Live objective and Plan tab return when switching back; its Live data is intercepted, not canonical API verification. Canonical installed mode switch visibly exposed the unrelated Mock fixture before the branch fix; deployment verification remains pending. The 16-test page suite passes on isolated APIs; the audit record is not a product fixture. |
| Planner (Objectives Plan tab) | INCOMPLETE; canonical Live Plan tab was inspected; the Objectives reference shows a planning chart, but exact Plan-tab viewport comparison remains | INCOMPLETE; sample Plan states that proposal, approval, and execution are Live-only; Propose plan is disabled without checkout/workflow sources; full fixture action audit remains | INCOMPLETE; canonical Order Page shows approved revision and persisted graph provenance. New revision form has no selected checkout/workflow and keeps Propose plan disabled; no revision was created. Full supported proposal and error journeys remain unverified |
| WorkGraph (Objective execution detail) | DECIDED for issue [#618](https://github.com/bogdaniel/zenchron-engineering-os/issues/618): the owner chose a dedicated mobile WorkGraph detail under Objective → Plan; at 390×844 it has Overview, Units, Decisions and Activity sections derived from the graph record (Mock and Live baselines re-inspected). Earlier note: the center phone in `image-gen-2(3).png` depicts Objective WorkGraph detail with Overview/Runs/Tasks/Approvals tabs and Workflows selected in bottom navigation. The documented app places WorkGraph under Objectives → Plan and renders its recorded decisions, units and messages there; the 390×844 Objective Plan screenshot is now inspected and snapshotted. The reference does not decide whether this route hierarchy or a mobile-specific subview is approved | INCOMPLETE; Mock shows an illustrative graph and keeps all operations disabled; no execution or mutation is simulated | INCOMPLETE; canonical four-unit graph was inspected, and governed create/decision/retry/cancel/publication journeys pass isolated API/worker E2E; no canonical mutation was submitted. Issue #618 tracks the visual/navigation decision; operation and canonical verification gaps remain |
| Product Workspace | INCOMPLETE; visually compared `product-workspace-image-gen-5(1).png` with the Mock 1672×941 route baseline: product list/detail, metric row, roadmap/objectives, repositories/workflows/files/stakeholders, and lower release/decision/analytics groups align. The reference is monitor-framed, so the app screen inset was not viewport-calibrated. Current Overview also exposes approved History, Knowledge, and Configuration sections and a Workspace focus selector documented in `docs/features/product-workspace.md`; these are intentional scope extensions, not evidence of a regression. Mock Knowledge now has a visible explicit unavailable section when selected; overview layout remains unchanged. The Live delivery-metric overlap and roadmap clipping fixes are present on the installed revision and were verified in canonical Live | INCOMPLETE overall; focused desktop/mobile test confirms the Knowledge tab is active, shows the fixture's unavailable note and makes no protected API requests; both Workspace suites passed 18 tests on 2026-12-02; canonical Mock Knowledge tab now shows the explicit unavailable-fixture panel; no Live write; issue #598 closed | INCOMPLETE overall; canonical Live product, linked checkout, objectives, workflows and WorkGraph/configuration history inspected; section navigation highlights the selected section; Files/Knowledge/Decisions explicitly show unavailable or empty states; 18 focused browser tests pass against isolated APIs; delivery-metric rows were inspected in canonical Live with no overlap; focused desktop/mobile regression passed; #581 closed; no writes submitted |
| Workflow Builder | INCOMPLETE; `workflows-image-gen-3(2).png` was compared with the isolated Mock 1672×941 route baseline and a populated Live Playwright screenshot. Both show the shell, palette, canvas, inspector, and run-preview hierarchy; Live correctly shows unsupported execution settings as unavailable. The five tab subviews now have Darwin and Linux desktop baselines at 1672×941; the Linux images were taken from current-head CI artifacts and visually inspected against the references and Darwin captures. Full CI run [47033902763](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47033902763) passed on exact snapshot-fix head `aba084d`, including the full Linux Playwright suite. Mobile Live overview baselines at 390×844 were also captured from the approved fixture. Exact crop and remaining responsive/reference states are unverified. Exact CSS and Mock bounds were already asserted at 89×94, but a Live assertion measured only transformed bounds and hid that its cards still used 190×110 CSS and were shrunk by React Flow. Compact card CSS now applies to both modes; Live verifies both 89×94 CSS/rendered bounds and fitting 11px titles. The corrected Live desktop screenshot and retained Linux CI render were visually inspected; all 5 Workflow Builder Mock/Live Playwright tests pass locally. Exact-head CI [47344592639](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47344592639) passed Go/macOS and 240 dashboard tests but failed the one Linux screenshot against its stale 99% baseline; the inspected 100% Linux render was checked in as baseline `5ac60ca`. Exact-head full CI then passed on `5ac60cadd54c5c457756e35e93a08a6d2e1e0cdf` in [run 47351323974](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47351323974). On 2026-12-04, `workflow_settings.png` was inspected beside the 1672×941 Mock and isolated Live Settings baselines: Mock preserves the reference's form/card hierarchy; Live replaces unsupported service, execution-budget, and notification values with explicit unavailable states and adds persisted Description/Status fields. Those added fields move the lower Execution & Recovery card below the initial viewport; paired Mock and isolated Live scrolled-state screenshots now cover the lower card, and Live shows unsupported values as unavailable. Exact monitor crop remains uncalibrated. The same side-by-side pass compared `workflow_runs.png` with its Mock and isolated Live baselines: Mock preserves the metric/history/detail hierarchy; Live replaces conceptual run values and rows with an explicit unavailable explanation and disables Run/Review actions. `workflow_permissions.png` was also inspected beside both 1672×941 baselines: Mock retains the reference's collaborator list, role matrix and protection controls; Live preserves the card hierarchy while clearly stating that per-workflow roles are unavailable, showing no fabricated grants/rules and disabling Invite/Save. `workflow_tabs_overview.png` and its five tab references show concept data and do not establish Live requirements | INCOMPLETE overall; the paired canonical Mock view showed an illustrative graph, simulated run timeline, estimates, and sample execution history. Focused run passed 2 Mock tests: no workflow API reads/writes and local canvas tools; full visual comparison and remaining interactions are unaudited | INCOMPLETE overall; authenticated Live review on installed revision `9abf0aca8851` inspected Builder, Settings, Runs, Versions, and Schedules. Runs has no associated history and disabled run/export/review actions; Versions exposes only the current revision and disables publish/restore; schedules and permissions are unavailable and disabled. Settings loads persisted name, description, and Draft status; repository, branch, limits, retries, services, notifications, and audit are unavailable. The installed Settings subtitle inaccurately promises budgets/recovery/integrations; source branch copy correctly limits its promise to persisted fields. Earlier Live Validate succeeded on v2. An unchanged supported definition was saved; the installed UI confirmed v3, and after reload Settings still showed the same values while Versions showed exactly one current persisted v3. The deployed PR #577 save/reload path was subsequently verified on `b47258d52ec355ee37b6df903a4de1112721d0f1`; issue #578 is closed. Isolated API-backed browser tests cover failure states; Mock/Live route preservation was verified. On installed revision `b47258d`, authenticated Chrome reproduced the card mismatch: initial canvas 166%, standard card 89×94 CSS / 148×156 rendered, Agent Task 89×102 CSS / 148×170 rendered with wrapped title. Branch `f5b653e` corrects fit and card sizing; the new isolated-Live E2E asserts Agent Task 89×94 and title fit and passes locally. The deployed installation still needs PR #617 review and deployment. The follow-up Mock size check found the condition card at 126×49 versus its 126×48 reference; CSS now fixes that height, and Mock/isolated-Live browser checks passed 2 tests. Full reference and interaction audit remains incomplete. |
| Agents | INCOMPLETE; on 2026-12-04, `mocks/agents-image-gen-4(2).png` was compared with the 1672×941 Mock baseline: five KPI values and the profile-list/detail, prompts, permissions, history, and performance hierarchy align. The reference is monitor-framed, so exact viewport-crop calibration remains unverified. The Agents phone in `image-gen-2(3).png` matches the 390×844 Mock baseline's run/review/evidence cards, recent runs, quick actions, and bottom navigation; Live preserves that structure and shows empty/unavailable provider states without Mock values. Exact crop and canonical Live mobile comparison remain. A long-description profile clipped its status and action labels in Live, fixed in merged PR #577; desktop/mobile assertions and Darwin/Linux screenshot baselines passed focused checks on current main (2026-12-04). Canonical Chrome on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` showed the wrapped Spec Vault reviewer description, Active badge, and all four action labels visible; no mutation was submitted. The route's generic greeting was already an `h1`, but the page-specific Agents title was an `h2`; #303's route regression was verified in canonical Live on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1`; the page-specific Agents title is an `h1` in the accessibility tree and issue #303 is closed | INCOMPLETE overall; preview filters/sorting/local mutations have focused E2E coverage; canonical Mock render inspected; route regression now requires the page-specific Agents `h1` in Mock; no mutations submitted | INCOMPLETE overall; canonical Live profiles, tool permissions, worker-enforced governance, run history, current-only versions, and search/no-match/reset inspected read-only; long-description detail-header clipping reproduced and fixed in merged PR #577; focused desktop/mobile regression passed on current main (2026-12-04). Canonical Chrome on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` showed the Live Spec Vault reviewer header and all four action labels fully visible; canonical Live exposed the page-specific Agents `h1` in the accessibility tree; issue #303 is closed; no run or profile mutation submitted |
| Projects | INCOMPLETE; no dedicated image reference | Source now has fixture-free Mock inventory, page-size default 8, search/detail alignment and truthful loading/error/empty states. Focused search/mode/loading tests pass; canonical Live → Mock switch preserved `#projects` and showed the fixture-free empty state. Other Mock controls remain incomplete. | On authenticated canonical Chrome at installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1`, filtering `ze-480-a` showed its matching detail; a no-match query showed consistent grid/detail feedback; clearing restored 52 checkouts; row selection updated detail. Live → Mock removed the 52 Live checkouts. Current-main Playwright passed search/empty/loading/error/Mock-boundary and Enter/Space/pagination tests. Issues #574, #575, and #595 closed with this evidence; remaining Live interactions are unaudited. |
| Reviews | INCOMPLETE; opened `reviews-image-gen-6(1).png` beside `dashboard-reviews-mock-1672-darwin.png` on 2026-12-02. The metric row, section tabs, queue/detail/summary columns, selected PR, diff and lower evidence/checklist/policy panels align; the reference is monitor-framed, so its screen inset and the browser's full-viewport crop differ. The phone composite `image-gen-2(3).png` depicts the Agents view of the combined Agents & Reviews feature, not the Reviews route; there is no dedicated Reviews phone reference. Exact desktop crop remains | INCOMPLETE overall; same `#reviews` route compared by changing only `mode`; Mock shows the five-item illustrative PR sample and preview-only approval/merge behavior. The all-route browser check now asserts the Mock Reviews source marker and sample PR title, plus the Live empty-provider state. Filtering out the pinned selection previously left unrelated PR summary/pipeline data visible; #593 records the defect and this branch now shows a neutral no-target state and item-specific fixture data, covered by focused E2E; other preview controls and visual states remain unaudited | INCOMPLETE overall; paired canonical Live view retained the same layout and showed 0 provider PRs, 33 local runs, unavailable provider governance data, and disabled GitHub write actions; selected local-run detail was inspected separately. Filtered-out selections remain pinned to avoid retargeting drafts/actions (#425), with an explicit neutral state covered by isolated Live E2E; no operation was submitted |
| Integrations | INCOMPLETE; compared `inttegrations-image-gen-8.png` with deterministic Mock and Live 1672×941 route baselines. Mock provider-grid hierarchy and Settings cards align; Live's real control-plane and worker readiness cards add a row, moving lower cards down. Exact pixel and mobile comparison remain; the reference badges conflict with the fixture (12 shown vs 10 fixture records), so badges now follow rendered data | INCOMPLETE overall; category/filter/preview behavior covered by focused tests; canonical Mock interaction sweep remains; category counts derive from the fixture and update after local additions; canonical Mock showed All (10), then 11 after a local preview add, and 10 again after Discard Changes; accessible empty state for Other is covered | INCOMPLETE overall; canonical Live showed control plane, worker, GitHub and CLI readiness; category counts use Live records only; unsupported providers and storage were explicitly unavailable/unconnected and their switches disabled; Infra category filter changed results without writes; canonical Mock and Live both show the accessible empty state for Other; canonical Live showed 11 actual integration cards and no preview-only provider after returning from Mock; #579 and #597 closed |
| Reports / Delivery Reports (`#reports`) | INCOMPLETE; canonical Mock screenshot captured at 1672×941 and inspected beside `reports-image-gen-7(1).png`; page hierarchy and chart/table grouping align. The reference is a staged monitor composition, so pixel overlay is not meaningful. Inspected the 390×844 route baseline: scope inputs and metrics use two columns and the fixed bottom navigation remains visible; there is no mobile reference image. Jan 30 delivery tooltip is now screenshot-tested against Darwin/Linux baselines; other reference states remain unaudited. On 2026-12-04, authenticated canonical Live Chrome screenshot was visually compared to this staged reference: the scope bar, seven KPI cards, chart rows, summaries, downloads and narrative panel retain the same hierarchy; Live shows actual spend and explicit provider-history error states. The screenshot was inspected at the native display viewport rather than reference-aligned 1672×941, so exact spacing/pixel parity remains unverified | INCOMPLETE overall; focused E2E covers all five scope selectors, Apply/Reset, all Insights views, P50/P75/P95 controls, chart hover tooltips, disabled downloads, responsive table scrolling, and the Jan 30 visual tooltip state. Mock charts remain aggregate fixtures when scope changes, as documented in `engineering-reports.md`; the same suite asserts no protected API reads or writes. `reports-preview.spec.ts` passed all 4 tests on 2026-12-03. Canonical Mock product filter and Reset were also observed; broader visual/reference-state review remains | INCOMPLETE overall; canonical authenticated Live time/product/team/repository apply/reset journeys and all three Insights views verified; Executive Summary CSV downloaded; switching from Mock preserved `#reports` and restored Live identity/data. On 2026-12-03, 15 focused Playwright tests passed across `reports.spec.ts`, `report-summary-metrics.spec.ts`, and `reports-csv-export.spec.ts`: scoped snapshot filters, history aggregation/truncation/failure states, disabled unsupported review latency, provider-reported spend, and all four CSV exports with formula-injection coverage. On 2026-12-04, authenticated Chrome on canonical Live selected Sandbox, applied the filter, observed recorded runs change from 37 to 21, objectives from 13 to 6, and reported spend from $1.59 to $0.97; Reset restored All Products and the original values. No write was submitted. Provider history remains unavailable with explicit explanations. These Playwright tests use isolated API fixtures; canonical checks remain read-only and other filter combinations/error paths remain unaudited |
| Settings | INCOMPLETE; `inttegrations-image-gen-8.png` and current 1672×941 Mock/isolated Live screenshots were visually inspected. The heading, Configuration rail, active section, three-column profile/policy/permissions, budget/secrets/controller, and notification/audit groupings align. The reference combines Integrations and Settings while the approved app exposes `#integrations` and `#settings` as separate hash views of one shared page; its integration cards are not shown in `#settings`. Mock/Live 390×844 baselines were inspected too, with no matching mobile reference. Exact monitor crop and remaining dynamic states stay unverified. | INCOMPLETE; canonical Mock rail section selection and active state were inspected; fixture edits remain local and reset on reload. Isolated browser coverage asserts the selected rail label, `aria-current`, and active styling at desktop/mobile, plus cross-route scroll reset. On 2026-12-04 the focused navigation command passed 3 tests: keyboard section navigation in Mock/Live, selected section state, and clearing prior-page scroll before opening Settings. Full form/action inventory remains unaudited. | INCOMPLETE; canonical Live rail selection/highlighting and cross-route scroll behavior were verified read-only. Organization identity/default fields and unsupported settings operations remain unavailable/disabled; no Live save was submitted. Named informational dialog controls, Escape/close dismissal, and focus restoration were verified in canonical Live for Roles, Budget Usage, and Secrets; issue #582 closed. Configured-admin organization profile persistence remains blocked on operator access (#573); isolated API/UI save tests do not establish canonical persistence. The selected Live Policies rail now has a dedicated screenshot assertion: the Darwin baseline passed locally and the Linux image from retained CI run 47251132406 was visually inspected against it. The initial CI run failed on the missing Linux baseline; after adding the inspected capture, exact-head CI [47252431910](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47252431910) passed Go, macOS, dashboard typecheck/build, full Playwright, and first-workflow checks on `8a6e114`.
| Mode switching | NOT_APPLICABLE | Verified fixes: cached Live project/worker data is withheld from Mock page props after a mode switch (#595); Mock makes no Live requests on any of the ten dashboard routes, beyond session verification, and stops Live health polling after switching back from Live (#596). Canary and controlled-clock Playwright checks failed before the respective fixes and pass afterward. Issues #595 and #596 are closed after their isolated boundary regressions passed. Canonical route/mode preservation was observed, but browser network traffic was not inspected. | PASS for route preservation and capability changes; authenticated canonical Chrome verified parameter-only switching on all ten routes without writes. Focused route/mode browser tests cover route hashes, no writes, Settings history, and non-local mode suppression. Canonical network requests were not inspected. Mock → Live cache restoration is preserved because Live continues to receive provider results. |
| Route screenshots | INCOMPLETE: 40 route/mode/viewport baselines exist for both macOS and Linux; `dashboard-regression.spec.ts` passed all 4 tests on application-code head `75d3b36` on 2026-12-02; the focused all-route test passed again on 2026-12-04, rendering all 40 route/mode/viewport combinations and checking screenshots, active routes, overflow and console/page errors; page-by-page comparison to all approved references remains | PASS in isolated fixture renders for all ten routes at desktop and mobile sizes; this is screenshot coverage, not a complete per-control visual review | PASS in isolated fixture renders for all ten routes at desktop and mobile sizes; Live uses stubbed API responses and this is not canonical visual evidence |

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
| `image-gen-2(3).png` | Mobile concept: Overview (`#overview`), Objective WorkGraph detail (`#objectives` → Plan), Agents (`#agents`) | Three phone screens with bottom navigation and quick actions; the center Objective screen has Workflow selected and separate Overview/Runs/Tasks/Approvals tabs | Composite concept only, not a page-by-page specification. The existing app routes WorkGraph through ObjectivePlanPanel/WorkGraphView under Objectives → Plan; issue #618 tracks the undefined mobile navigation/view decision. The right phone depicts Agents, not a separate Reviews page. |

The six `workflow_*` tab images explicitly label sample content as “CONCEPT · ILLUSTRATIVE DATA” in the collage or
show values with no corresponding API contract. They are design references, not authority to fabricate Live data.

## Route, mode, and interaction inventory

Top-level links are declared in `dashboard/src/Sidebar.tsx`. `#projects` is a supported/searchable route and is opened
from Product Workspace, but intentionally has no top-level sidebar link. Planner and WorkGraph views are nested in
Objectives rather than separate sidebar routes. `#login` is an authentication route, not a dashboard page.

| Area / route | Reference | Discoverable controls and interactions | Mock behavior | Live dependency / persistence | Existing focused coverage | Status |
|---|---|---|---|---|---|---|
| Shell / all routes | All desktop images; mobile composite | Main navigation, route search (`⌘/Ctrl+K`), mode switch, workspace menu, account menu, notifications, sign-in/out, keyboard focus | Sample identity and fixtures; mode switch changes `?mode=` and keeps route | Session, auth, health, projects/workers/runs; auth and selected domain records persist | `shell.spec.ts`, `auth.spec.ts`, `dashboard-regression.spec.ts` | INCOMPLETE; focused run on 2026-12-02 passed 25 isolated browser tests across auth retry/sign-out, route search/menus, keyboard project selection/pagination, record navigation, checkout inventory failure handling, and cost-data completeness; canonical screens are separately inspected, but full shell-control and Live-write audits remain incomplete |
| Overview / `#overview` | Two overview images | Objective links, workflow details, activity filters/details, KPI and analytics details, timeline links, search/menu | Fixture projection and local detail dialogs | Objectives, projects, agent runs, workers, GitHub PR/CI history; no fabricated budget or approval data | `overview.spec.ts`, `overview-live.spec.ts`, `home.spec.ts` | INCOMPLETE |
| Objectives / `#objectives` | Objectives image | Product/owner/status/date filters, search, table/cards/Kanban, sort/select/pagination, create/edit, detail tabs, plan and WorkGraph actions | Local objective records and local-only operations | `/api/v1/objectives`, products, workflows, WorkGraphs and governed decisions; objective mutations persist | `objectives-views.spec.ts`, `orchestration.spec.ts`, `workflow-builder-plan.spec.ts` | INCOMPLETE |
| Planner / Objective Plan tab in `#objectives` | Objectives image | Plan tabs, source selection, propose/revise/approve, objective-to-graph navigation | Read-only or disabled for unsupported operations; no live mutation from Mock | Objective plan API, approval state, selected checkout/workflow and persisted provenance; objective status/progress remain independently edited fields | `orchestration.spec.ts`, `workflow-builder-plan.spec.ts`, `action-required.spec.ts` | INCOMPLETE; canonical plan read-only inspected; proposal/approval journeys use isolated control-plane and worker fixtures |
| WorkGraph / Objective execution detail | Objectives image; phone workflow screen | Unit decisions, retry/cancel, review/integration actions, run/PR links, delivery report | No WorkGraph execution or mutation from Mock | Persisted graph, unit, decision, publication and report APIs; execution remains governed by approved Objective plans | `orchestration.spec.ts`, `workflow-builder-plan.spec.ts`, `action-required.spec.ts`, `z_run_evidence.spec.ts` | INCOMPLETE; canonical completed graph read-only inspected; governed operation journeys use isolated control-plane and worker fixtures |
| Workflow Builder / `#workflows` | Main workflow image and five tab references | Workflow selection, graph canvas tools, palette/search, node selection/settings, drag/layout, validate/save, tab navigation | Local graph editing only; simulated preview is labelled and isolated; only the Agent Router has illustrative advanced settings | Workflow definitions and graph edits persist; Runs has no recorded run, Versions shows only the latest saved version (earlier versions are recorded by the API since #1044), and schedules/per-workflow permissions are unavailable; direct execution routes through Objective WorkGraph | `workflows.spec.ts`, `workflows-live.spec.ts`, `workflow-builder-plan.spec.ts` | INCOMPLETE |
| Agents / `#agents` | Agents image; phone composite | Search/filter/sort/select profiles, create/edit/duplicate/disable, prompt tabs, import/export, queue/run, review continuation | Fixture-only mutations and clearly labelled sample data | Agent profiles, workers/providers and runs; profile mutations and authorized queue actions persist. Current profile versions are retained; profile variables and per-profile governance settings are unavailable. | `z_agents.spec.ts`, `agents-selection.spec.ts`, `agents-personas-errors.spec.ts`, `z_run_evidence.spec.ts` | INCOMPLETE |
| Projects / `#projects` | No dedicated image | Search/filter/pagination, row selection, keyboard open, loading/error/empty states, and inventory link | No sample checkout data; route smoke plus fixture-free state and zero project/run requests verified | Worker project inventory, heartbeat and local branch state; worker owns filesystem paths | `home.spec.ts`, `keyboard-selection.spec.ts`, `dashboard-regression.spec.ts` | INCOMPLETE overall; canonical stale-detail defect #574 re-reproduced on 2026-12-02 and the branch regression passed; loading/error copy in #575 |
| Product Workspace / `#workspace` | Workspace image | Product search/filter/select, create/edit/archive, section navigation, repository/workflow links, objective creation, decisions and knowledge actions; Roadmap/Timeline and quarter selection | Fixture-only edits and local-only notices | Product/objective/repository/workflow/WorkGraph data and governed actions persist; files, release streams, workspace membership, and knowledge remain unavailable where unrecorded | `workspace-preview.spec.ts`, `workspace.spec.ts`, `repository-requests.spec.ts`; short-bar label regression in #580 | INCOMPLETE |
| Reviews / `#reviews` | `reviews-image-gen-6(1).png`; no dedicated phone reference. The phone in `image-gen-2(3).png` is the Agents view within the combined Agents & Reviews feature | PR/issue queues, filters/search/pagination, detail tabs, diff, comments/review submission, sync, cancel, publish/merge where authorized | Fixture data only; no real review/write operations | GitHub and agent-run APIs; GitHub owns PR approval/merge; evidence/policy/check state remains unavailable without provider records; write actions require authorization and exact selected subject | `reviews-preview.spec.ts`, `github-reviews.spec.ts`, `z_run_evidence.spec.ts`, `action-required.spec.ts` | INCOMPLETE |
| Integrations / `#integrations` | Integrations image | Category filters, provider status menus, key reveal labels in Mock, audit dialogs, provider add controls | Tab-local fixture operations; no provider mutations | Runtime health, session, worker/provider readiness and GitHub checkouts; unsupported providers are Not connected; Live provider setup and status toggles are disabled without control-plane support | `integrations-preview.spec.ts`, `system.spec.ts` | INCOMPLETE |
| Settings / `#settings` | Integrations image | Settings rail, profile fields, policy/permission/budget/secret/controller/notification/audit controls, save/discard/test, update and companion controls; Manage Roles, View Usage, and Manage Secrets open explanatory subviews | Fixture changes are tab-local and reset on reload | Organization profile uses `/api/v1/system/organization`, existing admin access policy, and a versioned sibling settings snapshot through the existing atomic writer. Other unsupported setting contracts remain unavailable. Managed update and companion pairing retain their APIs. | `integrations-preview.spec.ts`, `system.spec.ts`, `system_settings_test.go`, `auth.spec.ts`, `system-update.spec.ts` | INCOMPLETE; rail selection branch checks and deployed Live Policies active state PASS; profile isolated UI/API checks pass; canonical Live profile save/reload blocked by operator-managed authorization; #573 |
| Reports / `#reports` | Reports image | Time/product/team/workflow/repository filters, apply/reset, chart options, summaries and CSV downloads | Fixture-only report projection | GitHub PR/Actions history and recorded agent-run usage; incomplete data remains unavailable | `reports.spec.ts`, `reports-preview.spec.ts`, `report-summary-metrics.spec.ts`, `reports-csv-export.spec.ts` | INCOMPLETE |
| Login / `#login` | No dedicated image | OAuth sign-in, return destination and retry/error handling | Direct sign-in explanation; no mock credential | Auth configuration/session and GitHub OAuth | `auth.spec.ts` | INCOMPLETE |

### Shell control-level inventory

This inventory covers the shared header, main navigation, responsive shortcuts, and auth affordances. Several rows
remain incomplete because their full interaction has not been exercised in both modes or in canonical Live.

| Control | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Brand and Main navigation links | Navigate to the selected route, retain the mode, and expose the active route | `PASS` for sidebar route navigation and Back/Forward in the isolated browser suite | `PASS` for the canonical ten-route mode-preservation sweep; individual links and active states remain unaudited on the installed build | `dashboard-regression.spec.ts`; canonical route/mode sweep |
| Search field and `⌘/Ctrl+K` | Focus search, show matching routes, submit by Enter/click, leave route unchanged for no matches, and close results with Escape | `PASS`: focused keyboard access, click and Enter navigation, no-match Enter, and Escape are covered | `PASS` in isolated Live fixture: Ctrl+K focuses search, a no-match Enter keeps Overview selected, Escape closes results, and Enter opens Workflows while preserving `mode=live`; canonical query/no-match behavior remains unverified | `shell.spec.ts`, `overview-live.spec.ts` |
| Mock/Live mode selector | Change only `mode`, keep the current route, switch the data source, and never write while switching | `PASS` in isolated tests and canonical route sweep | `PASS` for route/mode preservation in browser; data-provider details remain page-specific | `dashboard-regression.spec.ts`; canonical route/mode sweep |
| Notifications bell | Show a state supported by the active mode's actual notification capability | `PASS`: menu says notification data is not included in this preview; canonical Mock menu was inspected | `PASS`: canonical Live on `b47258d52ec355ee37b6df903a4de1112721d0f1` says “Notifications are not available in this workspace”; focused Mock/Live menu checks passed 2 tests | `shell.spec.ts`, `overview-live.spec.ts`; issue #584 closed after canonical evidence |
| Workspace menu | Open Product Workspace and retain the selected mode | `PASS` for local preview navigation | `PASS` in isolated Live fixture: opens `#workspace` and retains `mode=live` | `shell.spec.ts`, `overview-live.spec.ts`; shared `goToPage` handler |
| User profile menu | Open Settings and retain the selected mode | `PASS` for local preview navigation | `PASS` in isolated Live fixture: opens `#settings`, marks Settings active, and retains `mode=live` | `overview.spec.ts`, `overview-live.spec.ts`; shared `goToPage` handler |
| Sign-in and Sign-out | Preserve the requested destination; report failures without losing a valid session; clear protected cached data after confirmed logout | `NOT_APPLICABLE` for sample sign-in; local installation guidance is shown | `REGRESSION` on the canonical installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1`; branch isolated tests pass for failed logout retry, protected-cache clearing, managed-updater auth gating, and polling cessation. On 2026-12-04, authenticated Chrome on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` clicked Sign out from `?mode=live#reports`; the shell immediately showed sign-in and preserved `/?mode=live#reports` in the Continue with GitHub return URL. Continuing with GitHub restored the authenticated Reports route. DevTools then showed `/api/v1/system/update` returning 401 immediately and twice more over about 90 seconds while signed out on that installed revision. This confirms the installed build still polled after logout; the branch fix is not deployed, so canonical cache clearing and polling cessation remain unverified (#585 open) | `auth.spec.ts`; `npm run test:e2e -- e2e/auth.spec.ts` passed all 15 tests on the branch after the updater gate fix (2026-12-04); `/api/v1/auth/session`, `/api/v1/auth/logout`; #585 canonical logout verification pending |
| Overview mobile shortcuts | Navigate to Overview, Objectives, and Recent Activity without horizontal overflow | `PASS` in Mock responsive tests | `PASS` in isolated Live fixture: My Work opens `#objectives`, Alerts scrolls to Recent Activity, viewport has no horizontal overflow, and no writes occur | `overview.spec.ts`, `overview-live.spec.ts` |

### Integrations control-level inventory

This inventory covers the controls rendered on `#integrations`. Browser fixture tests exercise the local-only actions;
Live API tests use the isolated control plane unless a canonical browser observation is named explicitly.

| Controls | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Integrations / Settings tabs and Configuration rail | Preserve the selected route, filter or section and expose the active state | `PASS`: Connected Integrations resets to All; Settings opens `#settings` | `PASS` for route and category navigation; settings writes stay unavailable | `integrations-preview.spec.ts`, `system.spec.ts`; canonical route/mode checks |
| Category chips and More categories menu | Filter provider cards, expose the selected category, keep counts aligned with provider records, and restore all cards on request | `PASS`: All and standard category counts derive from the current fixture; adding a preview provider updates All from 10 to 11; Models, Other and Show all were exercised; empty categories show a status | Counts derive from Live provider records; canonical Mock and Live both showed the accessible empty state for Other, and Live showed only real provider records. Focused `system.spec.ts` covers counts; issues #579 and #597 are closed | `integrations-preview.spec.ts`, `system.spec.ts`; #579, #597 |
| Provider options and View status | Show the selected provider's current status and its full connection detail | `PASS`: status dialog opens and closes with Escape | `PASS`: status is read-only and connection changes are unavailable with an explanation | `integrations-preview.spec.ts`, `system.spec.ts`; canonical Live provider/filter inspection |
| Provider connection switches and Connect / Disconnect menu actions | Reflect connection state and execute only an operation supported by the active source | `PASS`: toggles and menu actions change fixture state in this tab only | `BACKEND_MISSING`: disabled; no provider setup/connection mutation API | Mock isolation asserts only session GET and no mutation; Live no-write assertions in `system.spec.ts` |
| Preview-key reveal controls | Reveal or hide a clearly synthetic fixture label without exposing a real credential | `PASS`: reveal toggles the OpenAI preview label | `NOT_APPLICABLE`: Live provider records contain no secret value or reveal control | `integrations-preview.spec.ts`; Live source omits provider secrets |
| Add Integration dialog | Validate a name, prevent duplicates, and add an honest preview item | `PASS`: adding `Preview Connector` works locally; duplicate name disables submit and Enter does not add a second item; no server write | `BACKEND_MISSING`: disabled with provider setup explanation | `integrations-preview.spec.ts`; focused duplicate-submit regression passed; `SystemSource.actions` is absent in Live |
| Provider link/detail line | Keep long status text readable, truncated only visually, with the full value available by tooltip or status dialog | `PASS`: provider detail and link layout are covered at desktop/tablet widths | `PASS` for read-only runtime detail; filesystem paths are not returned | `integrations-preview.spec.ts`, `system.spec.ts`; `liveSystemSource` |

### Settings control-level inventory

This inventory comes from the current `system.tsx` tree, the preview and Live boundary tests, and the authenticated
canonical Settings view. `INCOMPLETE` controls have not been individually exercised in both modes. Live mode intentionally
disables writes where the control plane has no matching store or API; a disabled control is not a completed feature.

| Controls | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Header Audit log, Import / Export, Activity & Audit | Open audit history and export the available audit data | `PASS`: canonical Mock opened the sample audit dialog and Import / Export downloaded `zenchron-preview-audit.json`. The installed revision's close button was unnamed; branch now names it and focused E2E verifies dismissal restores focus to the opener | `BACKEND_MISSING`: disabled; no audit store or events API | `integrations-preview.spec.ts` (4 passed; close-name assertion reproduced before fix); `system.spec.ts` Live no-write assertions; issue #582 closed after canonical Live close-name, Escape, and focus-return verification |
| Integrations / Settings tabs and Configuration rail | Navigate to the matching route/filter/section and show the current selection | `PASS`: Settings stays on `#settings`; six section buttons select and scroll to their cards; keyboard and roving-focus navigation work at 390×844 | `PASS`: isolated Live/Mock browser coverage verifies selection, `aria-current`, keyboard navigation, and responsive overflow; authenticated canonical Live on `b47258d` visibly selected Policies, Permissions, and Notification Rules, and scrolled to Notification Rules while retaining its active state | `integrations-preview.spec.ts`, `system.spec.ts`; issue #572 closed after canonical verification; focused active-rail rerun passed 2 tests on 2026-12-04 |
| Organization Name, Slug, Timezone, Default Product | Edit and persist profile values through the active provider; preserve drafts on errors and reject stale/invalid writes | `PASS`: canonical Mock edit/save remains tab-local; reload restores fixture. | `INCOMPLETE`: source branch adds configured-admin-only API persistence, revision conflict handling, validation, reload, and failure retention. `TestOrganizationSettingsRequireConfiguredAdministratorAndPersist` changes the singleton slug, reloads revision 2, and confirms the product ID remains stable; focused Go test and Playwright save/reload/failure test pass with controlled API responses. On 2026-12-03, the Live configured-admin profile card gained desktop/mobile screenshot assertions in `system.spec.ts`; focused save/failure test passed. Darwin and Linux baselines were visually inspected. Exact-head full CI [47045928768](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47045928768) passed on `4e8e91f`, including full Playwright. Canonical deployed UI shows the fields unavailable because no operator access policy or organization identity is configured; authorized save/reload remains blocked by #573. Focused Settings Playwright rerun on 2026-12-02 passed 3 tests for profile save/error feedback, active rail selection, and scroll reset. | `integrations-preview.spec.ts`, `system.spec.ts`, `TestOrganizationSettings`; #573/#594; `/api/v1/system/organization`; existing `products.json` snapshot |
| Policy add/remove controls | Add/remove a supported policy and persist it | `PASS`: sample add/remove exercised | `BACKEND_MISSING`: no policy store/enforcement; controls disabled | `integrations-preview.spec.ts`; canonical policy section |
| Role table, row menus, Manage Roles | Show role details and manage enforced grants | `PASS` for Manage Roles and row-menu role details: explanatory content, Escape dismissal, and focus return to the invoking control verified; role data remains illustrative | `BACKEND_MISSING`: no RBAC API/store; Manage Roles opens an explanatory dialog and no role membership is exposed; branch names its close control | Focused `integrations-preview.spec.ts` and `system.spec.ts` checks passed; the 2026-12-02 focused rerun passed the Live Settings route interaction; full CI run 1783 passed on `e5796a6`; issue #582; canonical Chrome read-only dialog |
| Budget values and View Usage | Display measured usage and open detailed usage | `PASS` for View Usage dialog: sample figures are identified as illustrative, Escape dismisses, and focus returns | `BACKEND_MISSING`: View Usage explains that model spend, worker compute and storage are not measured; branch verifies Escape and focus return | `integrations-preview.spec.ts` Mock dialog coverage; `system.spec.ts` Live isolated API coverage; no usage backend |
| Secret table, row menus, Add Secret, Manage Secrets | Protect secret material and support authorized create/rotate/remove operations | `PASS`: synthetic preview secrets can be added, rotated and removed locally; Manage Secrets explains that values are never stored, and its dialog dismisses with focus restored; no real secret request | `BACKEND_MISSING`: no secret management API; Add disabled, no secrets exposed; Manage Secrets explains the limitation | `integrations-preview.spec.ts` Mock dialog and mutation isolation; authenticated Chrome read-only dialog; control-plane boundary |
| Controller version, concurrency, timeout, auto-scale and evidence switches | Load configured values, validate and persist controller settings | `PASS`: sample select/range/toggle changes are available; tested edits and Discard restore preview values | `BACKEND_MISSING`: controls disabled; runtime facts remain visible and accurate | `integrations-preview.spec.ts`, `system.spec.ts`; no settings endpoint |
| Notification Add Rule, switches and row menus | Create, enable/disable, inspect and remove notification rules | `PASS`: local add/toggle/remove and discard exercised | `BACKEND_MISSING`: no notification store; Add disabled and no rules shown | `integrations-preview.spec.ts`; `system.spec.ts` no-write check |
| Recent Audit Log and View Full Audit Log | Show persisted events and open full history | `PASS`: sample table/dialog available in Mock | `BACKEND_MISSING`: no audit records/store; full history disabled | `integrations-preview.spec.ts`, `system.spec.ts` |
| Discard Changes, Test Connections, Save Changes | Reflect dirty state, preserve input on failure, expose pending state, and report only actual completion | `PASS`: preview save/discard and connection-test result are labelled preview-only; preview success uses a status announcement | `INCOMPLETE`: configured-admin profile saves use confirmed API responses, announce pending/success as status, announce failure as alert, prevent duplicate saves, preserve drafts on errors, and disable profile inputs during a pending save so success cannot discard edits made mid-request. A new Playwright assertion reproduced the enabled-input gap before the fix; focused Settings save and Mock/navigation suites pass after it. Other Live Settings writes remain unavailable. Concurrent writes with the same revision are covered: one succeeds, the other conflicts; the race-enabled focused Go test passes. | `integrations-preview.spec.ts`, `system.spec.ts`, `TestOrganizationSettings`; #573; `/api/v1/system/organization` |
| Menu Bar Companion Pair / Revoke | Create or revoke an authenticated local pairing grant | `NOT_APPLICABLE`: panel is not rendered in the design preview | `INCOMPLETE`: the isolated browser/API fixture covers grant creation, one-time credential display/copy, and revocation; no grant was created on the canonical installation because that changes access state | `SystemStatusCompanionPanel`, `auth.spec.ts`; `npm run test:e2e -- e2e/auth.spec.ts --grep 'local settings creates and revokes a one-time menu companion grant'` (1 passed); canonical buttons observed but not clicked |
| System Update Check / Retry | Request a local managed update check and show status/error progress | `NOT_APPLICABLE`: sample status only; update service not queried | `INCOMPLETE`: isolated `system-update.spec.ts` covers the check request and reconnect/reload behavior (3 passed, 2026-12-02); no check was triggered on the canonical installation because it can start the release lifecycle. Canonical Live GET showed `idle` on revision `9abf0aca8851`, with a stored 1 Dec 2026 failure caused by a GitHub check-runs request timeout | `system-update.spec.ts`; canonical authenticated Chrome; `GET /api/v1/system/update` reads persisted status; POST in `cmd/zenchron/system_update.go` |

### Reports control-level inventory

This inventory covers the visible controls and keyboard-scroll regions on `#reports`. E2E Live data comes from
isolated APIs; canonical Live observations are called out separately.

| Controls | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Time Range, Product, Team, Workflow, Repository; Apply Filters and Reset | Apply a selected report scope to summaries and restore defaults | `PASS`: all five selections, apply, status label, narrowed summary rows, and reset are exercised | `PASS` for time/product/team/repository apply/reset on isolated APIs and canonical read-only session; empty workflow linkage disables that filter with an explanation. The 2026-12-02 focused rerun passed the Mock Insights/filter isolation and Live scope apply/reset/error retry cases; these are fixture tests. | `reports-preview.spec.ts`, `reports.spec.ts`; canonical Reports filter journeys; Live derives from projects, objectives, workflows and run APIs |
| Review latency P50, P75, P95 | Select the illustrated percentile and update the chart while indicating the active button | `PASS`: all three button states and chart labels covered | `BACKEND_MISSING`: the Reports client has no review-event history source; it always supplies an empty series and keeps every percentile disabled. The only PR-history API returns created/closed/merged timestamps; webhook reviews are attached to matching agent runs. The feature contract keeps this metric unavailable until an event source exists; no metric semantics or backend capability are inferred | `reports-preview.spec.ts`, `reports.spec.ts`; `dashboard/src/reportsView.tsx`, `dashboard/src/reportPullRequests.ts`; `cmd/zenchron/github_pull_request_history.go`, `cmd/zenchron/github_webhook.go`; `docs/features/engineering-reports.md` |
| Insights view: Executive Summary, Delivery, Execution, Objectives | Filter narrative cards and restore the complete summary | `PASS`: all four views and their fixture card titles verified; fixture-only selector performs no report operation | `PASS`: all four views tested against isolated API responses; canonical read-only session exercised Delivery Execution, Objectives, and Executive Summary | `reports-preview.spec.ts`, `reports.spec.ts`; canonical Live selector inspection |
| Downloadable Reports rows and CSV actions | Start an available export; clearly disable formats the current mode cannot produce | `PASS`: four preview rows are disabled and identified as unavailable; no export or API write | `PASS` for four CSV controls and actual Executive Summary download on canonical installation; the focused 2026-12-02 CSV test passed formula neutralization and number preservation in an isolated browser. Remaining CSV contents and variants not inspected | `reports-preview.spec.ts`, `reports.spec.ts`, `reports-csv-export.spec.ts`; canonical download was 241 B |
| Delivery, CI, outcomes, latency, spend, acceptance charts and summary tables | Show source-backed or clearly illustrative values, tooltip details and accessible scrollable tables | `INCOMPLETE`: desktop hover checks now cover delivery, CI, outcomes, latency, spend, and acceptance tooltips; fixture summaries and mobile table keyboard-scroll are covered. Long-data states and remaining responsive chart interactions are unaudited | `INCOMPLETE`: missing provider history is explicitly unavailable; CI empty/percentile summaries and table values covered in isolated E2E, and both mobile Live summary tables are keyboard-scrollable. The 2026-12-05 isolated Live regression verifies the 12-month chart at 390×844: date ticks do not overlap, the hovered tooltip remains inside its panel, and the page has no horizontal overflow. Darwin and Linux screenshots were visually compared and checked in; the first exact-head CI failed only because the Linux baseline was absent. Rerun is pending. The broader Reports suite uses isolated API data; canonical provider-backed tooltips and longer histories remain unverified | `reports-preview.spec.ts`, `reports.spec.ts`, `reports-csv-export.spec.ts`, `report-summary-metrics.spec.ts`; provider APIs and local GitHub history |

### Reviews control-level inventory

Mock Reviews contains a fixture PR queue; it does not fabricate GitHub issues or local worker branches. Live provider and
worker actions use the control plane, while tests for writes are isolated API fixtures and not real GitHub writes.

| Controls | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Review sections, PR/issue search and status filters, date/repository filters, Reset | Preserve the pinned selection; if filters hide it, explain the no-target state and never retarget a draft or write action; selecting a visible item updates its matching details | `PASS`: local browser verifies pinned selection, neutral filtered-out state with no stale metrics/suggestions, item-specific #4819 risk/evidence, and no fabricated diff; the local Mock provider sends no API reads or writes | `PASS` in isolated Live fixtures: searching for a different PR keeps the prior selection pinned, clears the unsent draft, and exposes no composer until a visible item is selected; canonical Live had no provider PR data to exercise this state | Focused rerun: `npm run test:e2e -- e2e/reviews-preview.spec.ts e2e/github-reviews.spec.ts --grep 'local Reviews keeps its selected detail\|Reviews syncs provider queues and submits GitHub PR reviews'` (2 passed); broader spec run: `npm run test:e2e -- e2e/reviews-preview.spec.ts e2e/github-reviews.spec.ts` (7 passed, 2026-12-02); #425 selection safety; #593 stale Mock details |
| Queue pagination and empty/loading/error states | Show all results or explain current page limits; distinguish pending, empty and failed provider reads | `PASS`: one sample page is labelled, navigation buttons are disabled with a reason, and search/reset empties are tested | `INCOMPLETE`: canonical Live on 2026-12-04 loaded `aegis-codex` as 0 open pull requests and showed the explicit empty state with disabled single-page controls; isolated loading/error fixtures are covered; multi-page provider retrieval is unsupported and untested | `reviews-preview.spec.ts`, `github-reviews.spec.ts`; control-plane listings return a bounded single page |
| PR/issue cards, detail tabs, diff, external links, Copy link/branch, bookmarks | Open the selected item, load matching-revision content, expose supported navigation and make unsupported state explicit | `PASS`: sample detail and tabs, link copy, bookmark, diff and local-only operations are covered | `INCOMPLETE`: exact-head diff/merge guards, copied-link routing and empty/error loads have isolated E2E coverage; GitHub conversation, approval sync, bookmarks and evidence export remain unavailable | `reviews-preview.spec.ts`, `github-reviews.spec.ts`, `z_run_evidence.spec.ts`; GitHub REST through the control plane |
| PR review comment / Request changes; issue comment / close-reopen | Submit the selected item and report provider response or failure; retry requested work only when its linked run is eligible | `PASS`: preview PR actions report preview-only results and do not call provider APIs | `PASS` for isolated API request/response coverage, feedback syncing, eligibility and cache invalidation; no real GitHub write was submitted | `github-reviews.spec.ts`, `z_run_evidence.spec.ts`; repository-scoped GitHub credentials and authorization |
| Approve, merge, Export evidence, Auto-merge, New PR | Execute only supported operations and bind merge to the exact inspected head; explain unavailable capabilities | `PASS`: fixture actions and New PR are local-only; page reload restores sample state | `INCOMPLETE`: exact-head merge and `COMMENT`/`REQUEST_CHANGES` review journeys pass against intercepted APIs. Approve is disabled because the existing backend review contract rejects `APPROVE`; Auto-merge and Export evidence have no API contract, and New PR remains governed by WorkGraph publication. No canonical Live merge or review write was submitted. | `reviews-preview.spec.ts`, `github-reviews.spec.ts`, `ReviewSummary.tsx`, `cmd/zenchron/github.go`; merge endpoint requires current PR head SHA |
| Local branch grid, run evidence, comments, Request changes and Cancel run | Select the actual agent run, show evidence state, and apply an authorized action to that run | `NOT_APPLICABLE`: Mock has no worker runs and does not perform run operations | `INCOMPLETE`: canonical Live on 2026-12-04 showed 33 persisted runs (31 succeeded, 2 failed); selecting a successful run displayed its Objective context, evidence, and no-comment state, while a failed run showed its provider-reported failure. Isolated API regressions verify unrelated-history HTTP 422 becomes an actionable persisted error shown beside the local branch diff, while other provider failures retain generic copy; canonical publication failure remains unverified. No action was submitted. | `GOCACHE=/private/tmp/zenchron-go-cache go test ./cmd/zenchron -run 'TestPullRequestPublicationShowsUnrelatedHistoryReason\|TestPullRequestPublicationRetriesWithoutDuplicates\|TestGitHubPullRequest422ExplainsUnrelatedHistory' -count=1` (3 passed); `cd dashboard && ZENCHRON_E2E_DASHBOARD_PORT=4183 npm run test:e2e -- e2e/home.spec.ts e2e/z_run_evidence.spec.ts --grep 'Reviews page shows an isolated local branch diff and publication failure accurately\|Reviews evidence imports GitHub change requests and retries a failed pull request'` (2 passed, isolated API fixtures); #538 |
| Responsive queue/detail/summary panes and keyboard navigation | Keep queues and detail reachable at phone/tablet sizes with visible focus | `INCOMPLETE overall`: at 390×844, Tab reaches the selected PR card in queue order with visible focus, Enter selects it, Tab reaches Conversations from Code changes with visible focus, and Enter activates it; the document remains within the viewport and no Live endpoint is read beyond session verification. Other mobile controls and tablet/canonical Mock checks remain unaudited. | `INCOMPLETE overall`: at 390×844, Tab traverses the queue to the selected PR with visible focus, Enter selects it, Tab reaches Conversations with visible focus, and Enter activates it; keyboard Tab reaches Comment and Enter submits exactly once through the intercepted API, with no horizontal overflow. Actual GitHub write, canonical mobile, tablet, and other summary actions remain unverified. | `github-reviews.spec.ts` (focused mobile keyboard/action journey, 1 passed); `reviews-preview.spec.ts` (Mock keyboard journey, 1 passed); `home.spec.ts`, `keyboard-selection.spec.ts`; resizable Reviews panels |

### Workflow Builder control-level inventory

The six `workflow_*` references are concept screens. The existing Live API persists workflow definitions and their
current graph, while execution is initiated from Objective WorkGraph. Other tab concepts have no persistence contract;
the UI labels or disables those operations and issue #578 tracks undefined product semantics.

| Controls | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Workflow selector, New Workflow form, Open version history, Auto layout | Open or create a selected definition and keep graph selection coherent | `PASS`: sample selection, local create, and auto layout are covered without API requests | `PASS` for isolated API workflow creation, load/save errors and version-independent identity; version history remains unavailable beyond the current snapshot | `workflows.spec.ts`, `workflows-live.spec.ts`; `/api/v1/workflows` |
| Canvas select/pan, add/delete component, fit/fullscreen, zoom/reset, minimap; palette search/category/collapse | Operate on the displayed graph and keep selection and inspector synchronized; render each palette item as one full-width card with its drag grip inside | `PASS`: select/pan, zoom, minimap, fullscreen, custom block add/delete, search, category filters, group collapse/expand, auto layout and full-width palette card/grip bounds are browser-verified | `PASS` in isolated control-plane journey: select/pan, zoom/fit, minimap, fullscreen enter/exit, custom block add/delete, palette search/add, Agents category filter, Core collapse/expand, auto layout and the shared full-width palette card/grip bounds are browser-verified; presentation controls issue no API writes before explicit Save | `workflows.spec.ts`, `workflows-live.spec.ts`; React Flow local state |
| Primary workflow node card size and initial fit | Match the mock's compact 89×94 px cards at the initial 100% canvas zoom | `PASS`: exact dimensions and title fit asserted; desktop screenshot inspected against `workflows-image-gen-3(2).png` | `INCOMPLETE`: branch UI with canonical persisted v4 data first-rendered at 100% and matches the reference; current installed CSS has 89px width and 94px minimum height but no fixed height, so content makes cards vary in height. Earlier canonical Chrome also observed 166% initial zoom. The fix is not deployed | `workflows.spec.ts`, `workflows-live.spec.ts`; canonical read-only Chrome and static CSS; #594 |
| Node inspector tabs and graph fields (label, description, CLI profile, persona, acceptance criteria) | Keep component settings aligned with the selected node; validate supported graph fields and persist a complete saved workflow revision | `PASS`: Agent Router-only sample advanced settings; selecting Code Reviewer disables those tabs and resets selection to Properties | `PASS` for isolated graph edit/save and Objective plan provenance; worker/profile eligibility and API validation are exercised in the connected journey | `workflows.spec.ts`, `workflows-live.spec.ts`, `workflow-builder-plan.spec.ts`; versioned workflow snapshot |
| Run Preview, Component settings and Runs detail tablists | Provide one tab stop and support ArrowLeft/ArrowRight/Home/End across available tabs; keep unsupported Live tabs disabled and outside the tab sequence | `PASS`: keyboard navigation and roving focus verified in all three Mock tablists; Mock mode made no protected requests beyond session verification | `PASS`: selected Properties remains the single enabled inspector tab; unavailable prompt, preview and Run detail tabs are disabled with `tabindex=-1` | `workflow-tabs.spec.ts`, `workflows-live.spec.ts`; #601 |
| Validate, Run, Publish, Run Preview views and Simulate Run switch | Validate the actual definition, and never imply execution without a real WorkGraph run | `PASS`: Validate/Run and run-preview timeline are explicitly simulated; simulation toggle changes only preview state | `PASS` for Validate endpoint contract; Run and Publish remain disabled with reasons, since Run executes through Objectives → Plan and publish has no backend | `workflows.spec.ts`, `workflows-live.spec.ts`; `/api/v1/workflows/{id}/validate`; Objective WorkGraph APIs |
| Runs, Versions, Schedules, Permissions, Settings tabs and tab actions | Show current persisted state only; explain unavailable workflow-linked runs; disable unsupported schedules, permissions, approval, restore, publish and direct run | `PASS`: concept pages and actions identify preview-only results and do not write Live data | `INCOMPLETE`: Settings name/description/status save through the existing API; Versions shows current persisted revision only; Runs now explain that WorkGraph association is unavailable; schedules and permissions stay disabled. Backend creator/admin, persistence/reload, invalid and failure checks pass; focused 2026-12-02 Playwright run passed all 5 Mock/Live workflow tests and the focused Go authorization/reload, rollback, and invalid-graph tests pass. Canonical authenticated Live verification remains pending. | `workflows.spec.ts`, `workflows-live.spec.ts`, `TestWorkflowCreatorCanSaveButOtherUserCannotAndRevisionSurvivesReload`; #578; existing workflow store |
| Mobile overview/run summary/tasks/approvals navigation | Keep page sections reachable without presenting concept task/approval cards as actual execution | `PASS`: mobile concept states and no-request behavior are covered; Workflow Builder tabs are keyboard-reachable at 390×844, show visible focus, update `aria-current`, scroll their targets into view, and make no workflow API requests | `INCOMPLETE`: Workflow Builder mobile tabs are keyboard-reachable in an isolated control-plane browser test and update selection/scroll to Approvals; linked-run detail and canonical mobile verification remain unaudited | `workflow-mobile-preview.spec.ts`, `workflows-live.spec.ts`; shared `WorkflowOverview` |

### Agents control-level inventory

This inventory covers controls in the shared Agents page and its mobile summary. Live browser/API tests use isolated
control-plane and worker fixtures unless a canonical read-only observation is named.

| Controls | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Search, status filter, sort, profile selection, row options | Filter/sort profiles, retain a coherent selected detail, and offer profile-local actions | `PASS`: filter, sort, selection, open and duplicate actions run against the local fixture | `INCOMPLETE`: canonical search/no-match/reset and selected profile inspected; isolated selection-with-unsaved-edits regression passes | `z_agents.spec.ts`, `agents-selection.spec.ts`; canonical authenticated Agents search |
| Create, edit, duplicate, enable/disable profile; detail Save/Cancel | Validate profile fields and tool grants, persist supported changes, and preserve edits on failure | `PASS`: local profile actions and edit state remain fixture-only | `PASS` for isolated create/edit/save/disable, API-conflict feedback, and draft preservation; `INCOMPLETE` for exhaustive invalid-profile cases and canonical write verification | `z_agents.spec.ts`, `agents-selection.spec.ts`; versioned agent profile store |
| Agent Library and Import / Export JSON | Select a library profile and import/export validated profile JSON with honest capability states | `PASS`: sample library, JSON export/import, and local selection are exercised | `INCOMPLETE`: export uses loaded profiles; import is disabled with an explanation because the control plane has no import operation; actual canonical export not exercised | `z_agents.spec.ts`; shared `agentsSchema`; file-size and schema validation in the import handler |
| Overview, Prompts, Variables & Templates, Tools & Permissions, Safety & Governance, Run History, Versions tabs and cross-links | Navigate profile sections; edit only persisted fields; label unavailable histories/variables/version operations honestly | `INCOMPLETE` overall; `PASS` for Overview shortcuts from Performance, Recent Runs, Variables & Templates, Tool Permissions, and Safety & Governance to their target tabs; other tab actions and long-content states remain unaudited | `INCOMPLETE` overall; the same five shortcuts pass in an isolated Live fixture without writes. Prompt/profile Save is covered by isolated persistence; variables, profile governance settings and version history are unavailable or current-only; canonical writes remain unverified | `z_agents.spec.ts`, `z_run_evidence.spec.ts`, `agents-performance.spec.ts`; `/api/v1/agents`, `/api/v1/agent-runs`; capability notes in `agentsView` |
| Run Agent, project/issue selectors, prompt, Queue run | Queue only when the profile, worker, provider and project are eligible; show pending/error/result state from real execution | `PASS` for preview actions remain local/simulated; no real queue API request from Mock | `PASS` in isolated control-plane/worker E2E, including readiness gating, queue, run history, review continuation and cancellation; no canonical run submitted | `z_agents.spec.ts`, `z_run_evidence.spec.ts`, `z_run_evidence` worker harness; worker queue and run APIs |
| Personas list/editor and profile binding | Validate persona fields, persist supported persona mutations, and preserve bindings | `NOT_APPLICABLE`: Personas is not rendered in the design preview | `PASS` in isolated persistence/error tests for create, edit, duplicate, enable/disable and profile binding; duplicate validation and API failure have focused coverage; canonical Personas view opened read-only | `z_agents.spec.ts`, `agents-personas-errors.spec.ts`; `/api/v1/personas` and agent profile binding |
| Performance range and recent-run/review links | Select supported trend range and navigate to full run/review context | `PASS` for Last 7/30 Days chart changes and View Details/View All Runs shortcuts opening Run History | `INCOMPLETE`: range changes the truthful empty state and both history shortcuts open Run History in isolated Live without writes; individual run/review links and canonical range behavior remain unaudited | `agents-performance.spec.ts`; `AgentsMobileSummary.tsx`; run and review routes |
| Mobile section tabs, run/review shortcuts and profile management | Keep sections reachable, expose named actions, and avoid horizontal overflow | `INCOMPLETE`: 390×844 suite covers ArrowLeft/ArrowRight/Home/End tab navigation and no protected reads; remaining actions are not fully audited | `INCOMPLETE`: isolated Live 390×844 suite covers keyboard tab navigation, honest Evidence state, New Review, Manage profiles, All Runs, and Run Agent without writes; only the observed shell/Agents API reads occur in the fixture, while canonical mobile remains unaudited | `agents-mobile-preview.spec.ts`, `z_run_evidence.spec.ts`, `AgentsMobileSummary.tsx`; #600 |

### Projects control-level inventory

`#projects` is supported but has no top-level sidebar entry; Product Workspace opens it through its repository
inventory action. The page has no sample checkout data in Mock mode.

| Controls | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Repository search | Match repository and worker names; keep the detail panel on a visible row and show a useful no-match state | `PASS`: empty-state message is shown, with no fabricated inventory | `PASS` in isolated fixture for match, clear/reset, detail alignment and no-match result; canonical installed defect reproduced before the branch fix | `home.spec.ts`; issues #574 and #575 |
| Repository grid, pagination, row selection and keyboard Enter/Space | Show actual worker checkouts and allow pointer/keyboard detail selection | `PASS`: no sample rows are shown; search remains available | `PASS` in isolated fixture: pointer/keyboard selection, 10-row pagination, selected detail retained after page changes, and offline status/metric; canonical pagination/offline behavior remains unverified | `home.spec.ts`, `keyboard-selection.spec.ts`; `/api/v1/projects` worker inventory |
| Selected checkout details and agent run branches | Show worker, branch, sanitized remote, heartbeat and up to four associated agent-run worktrees without exposing local paths or remote credentials | `NOT_APPLICABLE`: checkout data is Live-only and explicitly labelled | `INCOMPLETE`: isolated Live data and redaction checks pass; canonical post-fix detail and run list were not rechecked | `home.spec.ts`; `/api/v1/agent-runs`; worker owns checkout filesystem paths |
| Inventory and run loading, empty, offline and request-error states | Distinguish pending, no-result, worker-offline and failed requests with truthful feedback | `PASS`: explains that worker checkouts are never mocked; no `/projects` or `/agent-runs` reads | `INCOMPLETE`: controlled isolated fixtures cover loading, API error, empty results and search no-match states; worker-offline detail and canonical failure states unverified | `home.spec.ts`; Projects E2E request interception |

### Objectives, Planner and WorkGraph control-level inventory

Objective records, plan revisions and WorkGraphs are separate persisted objects and state machines. Mock keeps
proposal, approval and execution operations disabled/local; Live routes governed work through the control plane and
worker. The full scenario tests use isolated APIs and a test worker, not the canonical installation.

| Controls | Expected behavior | Mock | Live | Evidence / dependency |
|---|---|---|---|---|
| Product/owner/status/quarter filters, search, Objectives/Planning/Roadmap tabs, Table/Cards/Kanban views, pagination | Filter one objective set consistently across views and show empty/loading/failure states with a usable retry | `INCOMPLETE`: keyboard section-tab focus and ArrowLeft/ArrowRight/Home/End navigation are covered; remaining controls and combinations are not fully audited | `INCOMPLETE`: keyboard section-tab focus and ArrowLeft/ArrowRight/Home/End navigation are covered with isolated APIs; other control combinations and canonical verification remain | `objectives-views.spec.ts`; `/api/v1/objectives` and product catalog; #599 |
| New Objective and detail Edit forms: title, owner, due date, status, progress, product | Validate inputs and persist only supported objective fields; preserve values on failure | `PASS`: create/edit are local and do not call Live mutations | `PASS` for isolated POST/PATCH payloads and persistence; canonical creation was verified but has no API delete/archive cleanup path | `objectives-views.spec.ts`, `home.spec.ts`; Objective API |
| Objective table selection, row actions, favorite, copy link, Overview/Plan/Pull Requests/Activity tabs | Keep selected details aligned with filtered rows and navigate to the correct related state | `INCOMPLETE`: explicit IDs missing from Mock now show an unavailable state instead of selecting the first fixture; focused regression passes; remaining detail actions are not all exercised | `INCOMPLETE`: isolated Live browser regression confirms disabled favorites without persistence, copied deep link targets the Live Objective, unavailable IDs do not change the selected entity across Mock/Live, and keyboard detail-tab navigation; canonical installed mismatch was reproduced before fix, and branch deployment is pending | `ObjectiveDetail.tsx`, `objectives-views.spec.ts`, `orchestration.spec.ts`; #599, #594 |
| Plan proposer: checkout, workflow/planner strategy, eligible planner, optional workflow guidance, Propose plan | Require linked online checkout and a runnable workflow or read-only planner; persist the exact selected provenance and refuse unrelated local/origin history before the planner starts | `NOT_APPLICABLE`: proposal is disabled and no real operation is sent | `INCOMPLETE`: isolated control-plane/worker integration covers workflow and planner provenance, validation, and readiness; the #538 regression now verifies unrelated histories stop before worktree/provider and the refusal is persisted as the invalid-plan problem. Canonical planner verification remains unverified | `ObjectivePlanPanel.tsx`, `orchestration.spec.ts`, `workflow-builder-plan.spec.ts`, `worktrees_stale_base_test.go`, `orchestration_source_check_test.go`; #538 |
| Plan revisions, retry load, Approve plan | Show the current revision/status/problems, gate approval on worker/readiness/policy state, and only approve the displayed proposal | `PASS`: sample plan is read-only and proposal/approval remain disabled | `PASS` in isolated API/worker tests for revision display, empty/error/retry paths, refused approval and eligible approval; canonical persisted plan was inspected read-only | `orchestration.spec.ts`, `workflow-builder-plan.spec.ts`; persisted plan revisions and decision APIs |
| WorkGraph units, status, decisions and handoff messages | Show each unit's persisted state; accept bounded decision text; keep the run/decision link on the correct graph revision | `NOT_APPLICABLE`: sample Plan is illustrative and does not create a WorkGraph | `PASS` in isolated governed run for approval, decisions, review, remediation, integration and persisted messages; loading/failure states covered; not a managed-worker execution | `orchestration.spec.ts`; WorkGraph and graph-message APIs; test worker |
| WorkGraph Cancel work, failed-unit Retry, publication authorization, run/PR links | Apply only supported operations to the selected graph/run and bind publication to the latest candidate/run evidence | `NOT_APPLICABLE`: Mock cannot execute or publish | `PASS` for isolated cancellation/retry/publication authorization and worker authorization checks; canonical graph was read-only and no operation was submitted | `orchestration.spec.ts`, `z_run_evidence.spec.ts`; worker and publication endpoints |
| Delivery report Expand/Hide/Retry/Export JSON | Load report data for the exact graph, expose retryable errors, stop refresh when hidden, and export only the returned report | `NOT_APPLICABLE`: illustrative preview has no persisted WorkGraph report and does not simulate one | `PASS` in isolated API/worker browser tests for loading, report contents, export of the served record, API failure, retry/recovery, and stopping periodic refresh on Hide; canonical report entrypoint was inspected read-only | `ObjectiveDeliveryReport.tsx`, `orchestration.spec.ts`; delivery-report API |
| Plan/graph/decision/publication query links and browser history | Validate deep-link identifiers, select the referenced revision or action, and preserve the route | `PASS` for sample objective selection links; no Live action occurs | `PASS` for plan-revision, graph and decision deep-link coverage in isolated browser tests; full Back/Forward through action links remains unverified | `orchestration.spec.ts`, `workflow-builder-plan.spec.ts`; query-parameter parsing |

### Product Workspace control-level inventory

The focused Workspace suites run against isolated preview/API fixtures. The Mock preview fixture intentionally has no
product knowledge, while Live knowledge actions use persisted control-plane contracts. Neither suite is canonical Live.

| Controls | Reference | Expected behavior | Mock | Live | Backend / persistence | Evidence / issue | Status |
|---|---|---|---|---|---|---|---|
| Product directory, search, status filter, selection, All Products | `product-workspace-image-gen-5(1).png` | Keep selected details aligned with visible products; search and status filters compose; reset restores all | `PASS`: sample filtering and selection exercised; added products stay in preview state | `PASS`: fixture product selection and no-match/error/empty states exercised | `GET /api/v1/products`; products persist through the control plane | `workspace-preview.spec.ts`, `workspace.spec.ts`; #580 | PASS for exercised states |
| Workspace focus selector and section tabs | Same image; sections documented in feature design | Select intended section, preserve active indicator, and never leave a tab with no rendered content | `PASS`: current canonical Mock Knowledge renders an explicit unavailable-fixture note and no no-op View All action; preview changes remain local and reset on reload | `PASS` for role-specific tabs, selected state, durable section cards, and the canonical Mock fix; authenticated canonical Live sections were inspected read-only | Local component state; Live sections read provider data | `workspace-preview.spec.ts`, `workspace.spec.ts` (18 tests on 2026-12-02); #598 closed after post-merge verification | PASS for checked states; other tab actions and long-content states remain unaudited |
| Favorites, Share, product actions, add/edit form | Same image | Make preview-only behavior explicit; validate and save supported Live product fields; preserve errors and avoid duplicate operations | `PASS`: favorite toggles and add/edit remain local; share dialog opens | `PASS` in isolated fixture for save, archive, refusal and restore guard; canonical product mutation not repeated | `POST /api/v1/products`, `PUT /api/v1/products/{id}`, archive/restore APIs; durable product configuration | `workspace-preview.spec.ts`, `workspace.spec.ts` | INCOMPLETE: canonical Live mutation/reload not verified |
| Roadmap/Timeline, quarter selector, delivery range | Same image | Change the displayed projection and keep long labels, empty values and responsive layouts readable | `PASS`: roadmap/timeline, quarter and metrics range exercised | `PASS`: canonical Live short markers have accessible status/date/progress labels; five Delivery Metrics rows were readable; focused desktop/mobile regression passed | Read-only objective and delivery projection | `workspace-preview.spec.ts`, `workspace.spec.ts`; #580 and #581 closed | PASS for verified visual states; remaining controls incomplete |
| Objectives, objective creation, execution cards, run/decision links | Same image and Objectives/WorkGraph contracts | Carry selected product and defaults into objective creation; link recorded runs and submit only governed decisions | `PASS`: sample objectives remain illustrative; no live execution request | `PASS` in isolated API fixtures for default workflow, product scope, Reviews link and decision action; canonical data inspected read-only | Objectives, plans and WorkGraph APIs; governed authorization and persistence | `workspace.spec.ts`, `objectives-views.spec.ts` | INCOMPLETE: canonical Live action verification remains partial |
| Knowledge tab and curated findings | Feature design | Explain empty/unavailable fixture state; Live entries retain exact source and only expose authorized actions; do not expose a no-op View All control | `PASS`: unavailable note is visible, no no-op View All action, no `/api/v1` request; canonical Mock state inspected | `PASS` for persisted entry save, server-denial feedback, and no no-op View All control in isolated fixtures; authorized organization promotion not exercised; canonical Live shows a real empty persisted state | `GET /api/v1/products/{id}/environment`, `POST /api/v1/products/{id}/knowledge`, guarded promotion endpoint; immutable persisted entries | `workspace-preview.spec.ts`, `workspace.spec.ts` (18 tests, 2026-12-02), product knowledge Go tests; #598 closed | PASS for checked states; authorized promotion and remaining actions unverified |
| WorkGraph history, configuration history, files, stakeholders, templates | Same image and feature design | Render real records or explicit unavailable/empty state; do not imply unsupported editing or fabricated history | `PASS`: fixture content labeled illustrative/unavailable; no Live history in preview | `PASS` for explicit empty/error states and persisted history display in isolated fixtures; all actions not swept | Product environment, WorkGraph, workflows and related projections | `workspace.spec.ts` | INCOMPLETE for full control and error-state sweep |

### Mode-specific verification

| Claim | Evidence | Status |
|---|---|---|
| Top-level navigation opens the target route at the top after a scrolled page | Issue [#592](https://github.com/bogdaniel/zenchron-engineering-os/issues/592). `system.spec.ts` failed before the fix: after scrolling Integrations, clicking Settings left `window.scrollY` at 328. Mock and isolated Live regressions assert the viewport returns to 0; the Mock case uses the phone review size. The focused run passed 3 tests with the Mock Settings section and isolated Live runtime/capability checks; the dashboard-wide route smoke passed 4 tests. Authenticated canonical Chrome on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` showed scrolled Integrations → Settings at the top. Issue #592 was closed after this check. | PASS in Mock, isolated Live fixtures and canonical Live; Settings data persistence remains separately blocked by #573 |
| Canonical Settings route renders in Live with real runtime facts and unavailable organization settings | Real Chrome tab at the installed `127.0.0.1:8080/?mode=live#settings`; API Online, one worker and real CLI/checkouts shown; config writes disabled with explanation | PASS (Settings only) |
| Canonical Settings route renders in Mock with sample values and local-only controls | Same Chrome tab switched to `?mode=mock#settings`; sample profile, secrets, budgets and notifications visible; no action was submitted | PASS (render only) |
| Mock Settings edits remain fixture-local and Save/Discard, audit export, and section navigation behave as preview actions | `integrations-preview.spec.ts`, 3 passed on 2026-12-01; intercepted API requests stayed non-mutating. On 2026-12-04 authenticated Chrome on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` changed the Mock organization name and saved; the UI said “Changes saved in this preview only,” and reload restored the sample name. Add Policy changed the local draft; Discard restored it. Test Connections opened “Connection test · preview only.” | PASS for these canonical Mock preview interactions and fixture-backed no-protected-write assertion; this is not Live persistence evidence |
| Live Settings displays supported runtime facts and disables unsupported settings writes | `system.spec.ts --grep 'settings and integrations'`, 1 passed on 2026-12-01 with isolated control-plane responses | PASS (isolated API fixture); canonical Settings render was inspected, but no Live write is supported or submitted |
| Live Settings reports success only after persistence is available | `TestOrganizationSettingsRejectInvalidUpdatesWithoutMutation` initially reproduced HTTP 200 and an in-memory revision change for an authorized update on a store with no persistence path. After the fix, `go test ./cmd/zenchron -run 'TestOrganizationSettings' -count=1` passes and the handler returns HTTP 500 while preserving the previous state. The focused Settings Playwright save/failure journey passed against its isolated API fixture. Tracked by issue [#573](https://github.com/bogdaniel/zenchron-engineering-os/issues/573). | PASS for backend failure handling and isolated UI contract; canonical Live Settings persistence remains unavailable until PR #577 is reviewed/deployed and an administrator policy is configured |
| Canonical Live Settings subview links are honest and reversible | Authenticated Chrome on `?mode=live#settings`: Manage Roles displayed that GitHub OAuth identifies users but roles are not enforced; Manage Secrets stated secret management is not implemented; View Usage stated spend, compute and storage are not measured. Closing each explanation returned to the Settings page. No writes or sensitive values were exposed. | PASS for these three read-only transitions on the canonical installation; other section controls remain unaudited |
| Settings informational dialogs expose an accessible close and return focus | Canonical Chrome accessibility tree exposed named “Close dialog” controls for Roles, Budget Usage and Secrets; Escape or Close dismissed them and restored focus to the opener. The focused `system.spec.ts` fixture checks the same accessibility/no-write contract. Issue #582 closed after canonical verification. | PASS in canonical Live and isolated Live/Mock Playwright fixtures |
| Canonical Workflow Builder uses separate Live and Mock data on the same route | Authenticated Chrome switched `?mode=live#workflows` → `?mode=mock#workflows` → Live. The hash remained `#workflows`; Live showed the persisted five-component E2E graph with Run disabled and execution preview unavailable, while Mock showed its illustrative PR Review workflow and simulated run timeline. No operation was submitted. | PASS for this read-only canonical mode-switch journey; browser network requests were not inspected |
| Agents Mock filters/actions and Live profile/persona forms remain covered by browser regression tests | `npm run test:e2e -- e2e/z_agents.spec.ts e2e/agents-selection.spec.ts --grep 'Agents local design preview labels\|Agents local preview filters and sorts\|Agents preview actions update only the local fixture\|agent profiles can be saved and disabled\|Live personas persist through create\|Filtering preserves the selected profile'`: 6 passed. `npm run test:e2e -- e2e/z_agents.spec.ts --grep 'Agents dashboard completes a run and resumes requested review changes on the same branch'`: 1 passed. | PASS for these isolated Mock and control-plane/worker fixture journeys; no managed-installation profile write or real provider run was attempted |
| Canonical Live Agents filtering preserves the selected profile detail | Authenticated Chrome on installed revision `9abf0aca8851`: filtered the profile list to `CSV engineer`; the matching row appeared while the selected `Spec Vault developer` detail remained open. Cleared the filter afterward. `docs/features/agent-profiles.md` and `agents-selection.spec.ts` define this as intentional so filtering cannot detach unsaved edits or the Run Agent target. No profile write or run was submitted. | PASS for documented selection-preservation behavior on the canonical Live page; filter-to-detail pinning is intentional |
| Projects search, Mock isolation, loading/error states, selection, pagination and offline checkout status | `npm run test:e2e -- e2e/home.spec.ts e2e/keyboard-selection.spec.ts --grep 'Projects search keeps checkout details aligned\|Projects Mock remains empty\|Projects loading and failure states\|Projects grid opens focused rows'`: 4 passed on 2026-12-01. `npm run test:e2e -- e2e/keyboard-selection.spec.ts`: 3 passed on 2026-12-02, including 10-row pagination, retained selection across page changes and offline badge/metric. | PASS in isolated browser/API fixtures for exercised states; loading/error empty-state controls remain covered; canonical pagination, offline behavior and failure states remain unverified |
| Reviews Mock isolation, filtered selection and Live provider request contracts | `npm run test:e2e -- e2e/reviews-preview.spec.ts e2e/github-reviews.spec.ts`: 7 passed on 2026-12-02. Includes Mock-only action/API isolation; search with selection pinned, neutral no-target state, per-item risk/evidence and no stale preview data; Live search preserving selected PR and clearing its unsent draft; exact-head merge contract, PR review/issue actions, copied-link routing, empty response and API failure. The added Mock assertion failed before the fix; all writes were isolated/intercepted. | PASS for these browser/API contracts in local fixtures; no real GitHub write was submitted |
| Workflow Builder Mock canvas stays local and Live definition/persistence uses the control plane | Focused `workflows.spec.ts`, `workflows-live.spec.ts`, and `workflow-builder-plan.spec.ts` run: 5 passed on 2026-12-01, covering no Mock API traffic, canvas controls, saved node positions, graph edits, and Objective WorkGraph provenance. | PASS for the exercised Mock and isolated Live control-plane/worker journeys; no workflow operation was submitted to the canonical installation |
| Objectives views/forms and governed Plan/WorkGraph journeys remain covered | `objectives-views.spec.ts` focused Mock/Live view, form, API and error tests: 5 passed. `orchestration.spec.ts` focused approval-gate, error/Mock boundary and governed-run tests: 4 passed on 2026-12-01. | PASS for these isolated Mock and control-plane/worker journeys, including persisted plan provenance, approval gating and run records; canonical objective creation predates this suite, while no canonical plan or WorkGraph mutation was submitted |
| Canonical browser access for post-deployment checks | Authenticated Chrome access to the installed `127.0.0.1:8080` dashboard succeeded on 2026-12-02. In this continuation, Live `#settings` showed real runtime facts and unavailable organization fields; clicking Policies rendered its panel but left Organization Profile highlighted. Changing only `mode` kept `#settings` and showed the illustrative Mock settings; clicking Policies left the same stale active highlight. No forms or operations were submitted. | PASS for read-only mode comparison; #572 was later verified fixed in canonical Live on `b47258d52ec355ee37b6df903a4de1112721d0f1` and closed |
| Unauthenticated headless Live route sweep | Fresh headless context was redirected to sign-in and could not inspect protected pages; the authenticated canonical route-mount sweep is recorded above | INCOMPLETE for this headless attempt; authenticated route mounting is separately verified |
| Canonical Live Integrations empty category | Authenticated Chrome on the installed `9abf0aca8851` selected More integration categories → Other. All provider cards disappeared while the disabled Add Integration notice remained with no explanation. No data was changed. Branch adds an accessible empty state to the shared page. Reran `npm run test:e2e -- e2e/integrations-preview.spec.ts e2e/system.spec.ts --grep 'local Integrations mock filters\|settings and integrations routes show live runtime'`: both passed on current branch head with isolated APIs. | Canonical Live on `b47258d52ec355ee37b6df903a4de1112721d0f1` showed the accessible empty state; issue #579 closed after this verification |
| Canonical Live Reports time-range filter applies and Reset restores the default | Rechecked in authenticated Chrome at `127.0.0.1:8080/?mode=live#reports`; selected Last 90 Days, applied, observed the scope label/chart range update, then Reset restored Last 30 Days. Pull-request outcomes briefly showed Loading before settling to unavailable; GitHub PR/Actions history remained explicitly unavailable, and no report data was changed. | PASS (one read-only filter journey; not a full Reports audit) |
| Canonical Reports mode switch changes the data source and keeps the route | Authenticated Chrome switched `?mode=live#reports` → `?mode=mock#reports` → `?mode=live#reports`; only `mode` changed. Mock displayed illustrative KPI/trend values and disabled downloads. Returning to Live restored real provider spend and unavailable PR/Actions metrics. No download or data write was triggered. | PASS for same-route mode/data separation in this browser session; network requests were not inspected |
| Canonical Live Reports product filter narrows scope, Reset restores it, and an export completes | Authenticated Chrome at `127.0.0.1:8080/?mode=live#reports`; selected Sandbox and applied, observed updated scope, provider-backed spend, acceptance metrics and product/workspace counts; Reset restored All Products and corresponding all-scope values. GitHub PR/Actions history settled to unavailable. Download Executive Summary CSV completed as `zenchron-executive-summary-2026-12-01.csv` (241 B). No report data was changed. | PASS for this read-only filter/reset/export journey; remaining filters, insights options and other exports are unaudited |
| Canonical Live Reports Team and Repository filters change scope and Reset restores all data | Authenticated Chrome: Team `Bogdan Olteanu` changed the in-scope objective total from 12 to 4; the completed count remained zero, and Reset restored the 12-objective scope. Repository `aegis-codex` changed recorded runs from 37 to 0 and showed no run/provider-cost state; Reset restored the all-repository report. | PASS for both read-only filter/reset journeys; combinations and remaining repositories remain unaudited |
| Canonical Live Reports Insights selector changes the displayed narrative and restores its default | Authenticated Chrome selected Delivery Execution and observed its run/worker narrative, selected Objectives and observed `0 of 12 completed in this scope`, then restored Executive Summary. | PASS for all three selector values; no report data was changed |
| Canonical Mock Reports product filter narrows the preview summary and Reset restores it | Authenticated Chrome at `127.0.0.1:8080/?mode=mock#reports`; selected Last 90 Days and AI Platform, applied, observed the `Preview scope applied` status and Product Summary narrowed to AI Platform plus Total / Avg.; Reset restored Last 30 Days, All Products, and all sample rows. Charts and KPI cards remained aggregate, as specified by `docs/features/engineering-reports.md`. `npm run test:e2e -- e2e/reports-preview.spec.ts --grep 'local Reports mock renders its fixture without protected reads or exports'`: 1 passed. | PASS (one read-only preview filter journey and focused preview-isolation E2E; no protected API reads or writes; not a full Reports audit) |
| Reports desktop layout follows the supplied reference while Live states remain honest | Canonical Mock and Live Chrome screenshots were inspected beside `mocks/reports-image-gen-7(1).png`; both modes retain the seven KPI cards, chart rows, summaries, Insights rail, and downloads placement. Mock values match the reference fixture; Live presents source-backed spend and unavailable PR/Actions/review metrics with explanations. | PASS for visual hierarchy and capability-state inspection only; viewport was not measured at exactly 1672×941 and mobile remains unverified |
| Canonical Objectives Mock/Live route pair keeps the approved page structure while using mode-specific data | Chrome at the supplied `?mode=live#objectives` and `?mode=mock#objectives` routes; inspected both desktop renders. Live showed 12 persisted objectives and unavailable labels for unsupported fields; Mock showed 42 illustrative objectives. | PASS (render comparison only; not a complete viewport visual audit) |
| Canonical Mock Objectives view controls retain selection and use the same filtered records | Switched Table → Cards → Kanban → Planning → Roadmap. The selected objective remained selected across views; Planning sorted by due date, Roadmap grouped the 42 fixture records into 2025 Q1. These were local preview view changes only. Focused Playwright: `npm run test:e2e -- e2e/objectives-views.spec.ts --grep 'Objectives in Mock renders\|objective quarter filter and table, cards, and Kanban views share records\|Objectives in Live uses the approved layout\|switching Objectives from Mock to Live resets the due-date filter'`, 5 passed. | PASS (observed Mock interactions; no fixture edits submitted; E2E uses isolated APIs) |
| Canonical Live Objectives status filter handles no matches and reset, and Plan shows the persisted WorkGraph | Authenticated Live: selecting Completed showed “No objectives match these filters”; resetting restored 12 objectives. Selected `Order Page` and opened Plan; observed a persisted four-unit completed graph with run and PR links. The objective itself remains `In Progress`, 0%; `docs/architecture/objective-orchestration.md` and `docs/features/objective-management.md` define objective status/progress as separately edited product fields, so graph completion is not treated as objective completion. No operation was submitted. | PASS (read-only browser verification; not a persistence mutation test) |
| Canonical Planner/WorkGraph state remains read-only until required sources are selected | Authenticated Chrome on `?mode=live#objectives`: the `Order Page` Plan tab showed approved revision 1, all four WorkGraph units complete, linked run/review records, a pull request, and the delivery report entry point. The “Propose a new revision” form had no repository checkout or executable workflow selected and its Propose plan button was disabled; no revision was submitted. Switching only to Mock kept `#objectives`; the sample Plan tab showed no plan yet, labeled planning as Live-only, and disabled checkout/workflow/proposal controls. | PASS for observed capability boundaries and mode separation; no live plan write or full proposal journey attempted |
| Workflow configuration compiles to an objective plan with pinned provenance | `npm run test:e2e -- e2e/workflow-builder-plan.spec.ts --grep 'Live connected journey: persona and CLI profile configure an executable objective workflow'`: 1 passed. The isolated control plane persisted the profile/persona, workflow v2 graph and acceptance criteria through the API; the objective plan referenced the exact saved workflow version and assigned profile/persona. | PASS (browser E2E with isolated APIs and worker; not the managed installation) |
| Selecting each Settings section highlights its rail item and scrolling does not clear it | `npm run test:e2e -- e2e/system.spec.ts e2e/integrations-preview.spec.ts --grep 'Settings\|settings'`, 4 passed on 2026-12-02 on current head. At desktop and mobile widths, the tests select Policies, Permissions, Budgets, Secrets, Controller Configuration, and Notification Rules, verify `aria-current="location"`, then scroll back to Profile and confirm the selected state persists. Canonical Chrome on 2026-12-02 opened `?mode=live#settings`, changed only `mode` to Mock, and clicked Policies in each mode; Organization Profile remained highlighted in both. The Live cards correctly show unsupported writes as disabled with explanations; Organization Profile reads `Unavailable` and Save Changes is disabled. A Mock profile edit enabled Save, which reported "Changes saved in this preview only"; reload restored the default fixture. No Live save was submitted. Darwin and Linux screenshot baselines cover the selected Policies state; the Linux image came from the failed CI run and was visually inspected before acceptance. | PASS in Mock and isolated Live test fixtures; canonical installed app still has the regression and no organization-settings persistence |
| Agents detail header keeps status and action labels visible with a long profile description | The new long-description assertion failed before the flex fix and passed afterward. `npm run test:e2e -- e2e/z_agents.spec.ts e2e/agents-desktop-preview.spec.ts --grep 'Agents populated desktop layout\|Agents layout fits tablet and phone\|Agents desktop preview can edit and save'`, 3 passed. Desktop and mobile renders were visually inspected in Chrome on Darwin and Linux; tests check status/action label widths and no mobile horizontal overflow, with platform-specific baselines. The affected Live fixture test was rerun on this branch head: 1 passed. | PASS in the isolated Live profile fixture and Mock design preview; canonical Live on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` showed all status/action labels visible; #576 closed |
| Every page route renders in both modes at desktop and mobile widths without horizontal overflow or browser errors | `npm run test:e2e -- e2e/dashboard-regression.spec.ts`, 4 passed on 2026-12-02: all ten supported routes rendered in Mock and Live at 1672×941 and 390×844, with matching URL mode, active navigation where present, visible heading, no page error region, no horizontal page scroll, no console errors, and no uncaught page errors. The suite uses isolated API/control-plane fixtures. A focused rerun on 2026-12-03 adds a Workflows data-source assertion: Mock must render the approved fixture, while Live's empty API response must not show it; 1 passed. Full CI run [46843557775](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46843557775) passed on code/test commit `a9aa1a4`. | PASS (route, viewport, and browser-error smoke; not full interaction audit or managed installation) |
| Route/mode navigation, Projects state regressions, and Settings section selection remain covered together | `npm run test:e2e -- e2e/dashboard-regression.spec.ts e2e/home.spec.ts e2e/integrations-preview.spec.ts`, 21 passed on 2026-12-01; isolated local control plane/worker fixture | PASS (browser regression suite; Live API behavior is simulated by the fixture, not canonical installation verification) |
| Sidebar navigation changes routes, Back/Forward restore routes, and Mock/Live mode persists | `dashboard-regression.spec.ts --grep 'sidebar navigation keeps the selected route and mode'`, 1 passed on 2026-12-01 in both modes | PASS (isolated browser/API fixture; does not certify canonical backend behavior) |
| Back/Forward restores the selected data mode while preserving the Settings route | `npm run test:e2e -- e2e/dashboard-regression.spec.ts --grep 'browser history restores mode'`, 1 passed on 2026-12-02. Switching Mock→Live→Back→Forward kept `#settings`, restored the radio and provider data, hid Mock secrets in Live, and sent no writes. | PASS for isolated browser/API fixture; canonical browser history was not rechecked |
| Mock/Live switching preserves every dashboard route, never writes, and keeps Mock secrets out of Live | `npm run test:e2e -- e2e/dashboard-regression.spec.ts --grep 'switching modes preserves every route'`, 1 passed. The browser toggled both directions on all ten supported routes, checked the hash and active navigation, confirmed Settings Mock secrets disappear in Live and its unavailable fields stay honest, and observed no non-GET requests. | PASS (isolated browser/API fixture; not managed backend integration) |
| A non-local host cannot be forced into Mock by `?mode=mock` | `npm run test:e2e -- e2e/mode-host-boundary.spec.ts`, 1 passed on 2026-12-02. The test uses the configured `zenchron.test` browser host with intercepted API responses; Live identity and unavailable Settings values render, the mode switch and Mock secret are absent, and no writes occur. | PASS for browser mode-boundary behavior with simulated APIs; not a deployed-host/backend integration check |
| Overview and all-route mode behavior remain regression-tested | `npm run test:e2e -- e2e/dashboard-regression.spec.ts e2e/overview.spec.ts e2e/overview-live.spec.ts`, 15 passed on 2026-12-01. Includes all ten routes in both modes, sidebar/back-forward navigation, mode switching with unchanged route and no writes, Overview desktop reference crops, mobile summary, All Activity and Analytics interactions, Live data/error states, and browser error/overflow checks. | PASS for isolated Mock/Live browser fixtures; canonical backend writes and a viewport-matched screenshot comparison remain unverified |
| Canonical Mock/Live switching preserves all ten supported route hashes | In the authenticated Chrome session at `127.0.0.1:8080`, each route was opened in Live, switched to Mock and back using the mode control, and the URL retained the same `#<route>` throughout. Returning Live showed the authenticated `bogdaniel` profile. The sweep verifies route/mode state only; it does not certify each page's data provider or inspect network requests. | PASS (canonical UI route preservation; no per-page data-source or network audit) |
| Objectives Mock create/edit stays local and Live reports unavailable fields without fixture leakage | `objectives-views.spec.ts`: Mock create/edit and Live layout/validation tests, 2 passed | PASS (focused browser tests; Live APIs stubbed) |
| Live Objective detail copy-link and related-PR menu actions | `npm run test:e2e -- e2e/objectives-views.spec.ts --grep 'Live Objective detail copies its deep link'`, 1 passed on 2026-12-01. Real Chromium clipboard permissions on localhost; Objective API responses are isolated fixtures; no write requests were sent. | PASS for these isolated Live UI actions; canonical browser was not used for clipboard access |
| Delivery-report Retry recovers after an API error without racing periodic refresh | `npm run test:e2e -- e2e/orchestration.spec.ts --grep 'delivery report retries a failed read'`, 1 passed on 2026-12-02. The test installs Playwright's clock before navigation, pauses after the Plan view renders and before opening the report, and flushes due UI timers after each observed response. The first request returned 503, Retry issued exactly one further request, and the recovered report rendered. This addresses PR review comment 4762147106. | PASS in isolated browser/API fixture; canonical report was not refreshed or exported |
| Hiding the delivery report stops periodic Live refreshes | `npm run test:e2e -- e2e/orchestration.spec.ts --grep 'hiding the delivery report stops'`, 1 passed on 2026-12-02. After Hide, Playwright advanced the controlled clock by 10 seconds and observed no additional report request. | PASS in isolated browser/API fixture; canonical report polling was not inspected |
| Live objective workflow and plan provenance persist through the control-plane APIs | `workflow-builder-plan.spec.ts`: persona/profile/workflow configuration, objective creation, plan proposal and persisted API record checks, 2 passed | PASS (isolated control plane; not managed installation) |
| Live Workflow Builder loads saved node positions and persists graph edits | Saved-position regression passed. The Live graph journey exercises select/pan, minimap toggle, custom block add/delete, palette category/search/add, Core group collapse/expand, fullscreen enter/exit, zoom/fit and auto layout; it asserts canvas/palette presentation controls send no workflow writes before explicit Save. Paired Mock canvas and Live graph journeys: `npm run test:e2e -- e2e/workflows.spec.ts e2e/workflows-live.spec.ts --grep 'Workflow Builder preview canvas tools operate on the local graph\|workflow graph can be edited and saved to the control plane'`, 2 passed. | PASS for these isolated Mock and control-plane browser journeys; not managed installation |
| Live Agents persists personas and profiles across supported mutations | `z_agents.spec.ts`: persona create/edit/duplicate/disable/profile binding and profile save/disable, 2 passed | PASS (isolated control plane; not managed installation) |
| Live Product Workspace persists a product and objective, then reloads linked records | `home.spec.ts`: product create, objective creation, reload, and product/checkout/workflow linkage, 1 passed | PASS (isolated control plane; not managed installation) |
| Reviews Mock stays isolated and review/queue actions send the expected requests | `reviews-preview.spec.ts` and `github-reviews.spec.ts`; mocked GitHub/API boundary, 2 passed | PASS (UI/API contract only; no real GitHub write) |
| Live Reviews mobile detail tab remains usable | `npm run test:e2e -- e2e/github-reviews.spec.ts --grep 'Reviews syncs provider queues and submits GitHub PR reviews'`, 1 passed on 2026-12-02. At 390×844, the detail section switches to Conversations, exposes the review form, and keeps page width within the viewport. All writes in the test go to intercepted APIs. | PASS for this isolated mobile tab journey; real GitHub and canonical mobile state remain unverified |
| Reports Mock stays fixture-only, scope/Insights/percentile controls work, and CSV exports neutralize formula text | `npm run test:e2e -- e2e/reports-preview.spec.ts`, 2 passed on 2026-12-01; `reports-csv-export.spec.ts` has existing CSV safety coverage | PASS for preview isolation, scope/Insights/percentile controls, and disabled preview downloads; CSV safety coverage is separate |
| Reports scope filters apply to the Live snapshot, Reset restores defaults, and summary tables remain keyboard-scrollable on mobile | `npm run test:e2e -- e2e/reports.spec.ts --grep 'report scope filters live snapshots by product and resets them'`, 1 passed on 2026-12-02 with stubbed provider histories; tested both Live summary regions at 390×844, focus indicators, horizontal keyboard scrolling, and no page overflow. Canonical Chrome separately verified Last 90 Days and Sandbox apply/reset journeys. | PASS for isolated filter/export/table interactions plus canonical read-only filter journey; not a complete audit of every filter combination |
| Canonical Live Executive Summary CSV export completes | Authenticated Chrome at `?mode=live#reports`; clicked Download Executive Summary CSV and observed Chrome report `zenchron-executive-summary-2026-12-01.csv`, 241 B, Done. No upload or API mutation was performed. | PASS (one real export; remaining export variants and file contents were not inspected) |
| Canonical Reports mode switch preserves route and separates identity/data sources | Authenticated Chrome switched from Live `?mode=live#reports` to Mock `?mode=mock#reports` and back. The `#reports` hash stayed selected; Mock rendered its illustrative profile/sample metrics and documented-disabled downloads, and Live restored the authenticated profile, managed-installation values and enabled CSV controls. No operation was submitted. The browser network log was not inspected during this switch. | PASS for observed route and presentation/data-source change; no backend request audit in this browser action |
| Reports Insights selector filters each category and restores the complete summary | `npm run test:e2e -- e2e/reports.spec.ts --grep 'Reports panel rows'`, 1 passed. With isolated API fixtures, Delivery showed one insight, Execution showed agent activity and worker availability, Objectives showed its insight, and Executive Summary restored all four. Canonical authenticated Chrome separately exercised Delivery Execution, Objectives, and Executive Summary. | PASS for all four isolated browser E2E states and the three canonical read-only selector values; API data in E2E was simulated |
| Reports derives delivery metrics only from complete history and suppresses metrics for truncated history | `reports.spec.ts`: complete-history and truncated-history tests, 2 passed | PASS (Live UI/API contract with stubbed provider responses) |
| Objective plan and WorkGraph validation, persistence projection, and decision/review/remediation/integration journey | `npm run test:e2e -- e2e/orchestration.spec.ts e2e/workflow-builder-plan.spec.ts`, 22 passed on 2026-12-02. The combined run exposed a brittle Action Required assertion that assumed a single global item; it now selects the plan and decision for the objective created by this journey. Isolated control plane/worker and fake CLI cover offline gating, invalid selections, loading/error/Mock boundaries, and the complete governed run. | PASS (isolated end-to-end harness; not canonical installation or real provider) |
| Overview reference hierarchy and canonical Live pending-plan navigation | Mock and Live Overview screenshots visually inspected at the canonical installation; Live Action Required link opened the referenced persisted plan revision and Plan tab without approval | PASS for scoped route and content checks only; image viewport dimensions were not matched to the reference |
| Canonical Live Overview activity, workflow menu, and analytics selection | Authenticated Chrome at `?mode=live#overview`: Analytics changed through Cycle Time and CI Duration, displayed explicit unavailable GitHub-history states, then restored Delivery Velocity. All Activity opened a list showing 0–100 of 273 records; Escape dismissed it and returned focus to its trigger. On 2026-12-02, Cycle Time selection updated the metric label and showed that GitHub history was unavailable. Workflow options exposed Open workflow editor and View agent runs. No operation was submitted. | PASS for these read-only controls on the canonical installation; missing provider histories remain unavailable and other Overview actions remain unaudited |
| Canonical Live Overview reconciles Action Required after session expiry | Authenticated Chrome at `?mode=live#overview` repeatedly showed `Human actions unavailable (401)` while cached identity remained visible. A direct, read-only GET of `/api/v1/auth/session` in the same profile also returned `401 authentication required`, confirming the session was invalid. Branch invalidates the existing auth-session query on Action Required 401; `npm run test:e2e -- e2e/action-required.spec.ts --grep 'Action Required 401 revalidates the session and returns to sign-in'` passed 1 isolated browser test, verifying route-preserving sign-in and no further protected shell or queue requests after the session check. On 2026-12-04 the canonical Live session was invalidated by signing out in a second tab; the Overview tab transitioned from cached identity/data to its sign-in screen and preserved `/?mode=live#overview` as the OAuth return URL. This verifies canonical cross-tab session recovery, but does not establish that Action Required's 401 caused the transition or that queue polling stopped. No domain write was submitted. Tracked in [#583](https://github.com/bogdaniel/zenchron-engineering-os/issues/583). | PASS in isolated browser regression; PARTIAL canonical session recovery; Action Required response causality and post-expiry polling remain unverified |
| Overview desktop crops, phone summary, actions, and mode boundaries | `overview.spec.ts` and `overview-live.spec.ts`, 12 passed on 2026-12-01; `npm run test:e2e -- e2e/overview-live.spec.ts --grep 'Live Overview fills the approved panels'`, 1 passed on 2026-12-02, including a long objective title and an assertion that the status text is not clipped at 1672×941. Browser tests use isolated local Playwright APIs. | PASS for fixture-based browser verification; not managed-installation integration evidence |
| Live Overview reflects connected control-plane and worker facts | `overview-live.spec.ts`: browser page reads from isolated control-plane process, 1 passed | PASS (isolated control plane; not managed installation) |
| Canonical Live Workflow Builder tabs expose persisted state and backend limits | Opened Builder, Runs, Versions, Schedules, Permissions, and Settings without saving. Runs showed no records; Versions showed one current draft only; schedule and per-workflow role writes were disabled; Settings exposed the saved workflow name, description, and status with an enabled Save Settings action, while limits and providers were unavailable. Direct Run and Publish were disabled. The Live section headings imply unavailable features are active; the source branch replaces them with their persisted limits and labels the Versions panel “Current saved revision.” The enabled save is a PUT that increments the workflow version, so I did not submit it against the existing canonical workflow. `npm run test:e2e -- e2e/workflows-live.spec.ts --grep 'workflow graph can be edited and saved to the control plane'`: 1 passed against the isolated control plane, including capability copy, save v2, request body, and updated heading. The backend validates the caller as creator/admin, validates the graph and fields, atomically persists the new snapshot, and rolls back in-memory state if persistence fails. | PASS for observed read-only canonical states and isolated persistence/copy regression; source copy fix awaits deployment; no production workflow mutation attempted |
| Canonical Mock Workflow Builder keeps simulated actions preview-only | Opened `?mode=mock#workflows`; the route remained `#workflows`. Turning Simulate Run off hid the timeline and said “Simulation paused”; turning it on restored the sample PR #4827 timeline. Run reported “Simulated run shown · workflow was not executed”; Save, Publish, Review Approval, Restore Draft, Save Schedule, Save Permissions, and Save Settings each reported preview-only feedback and that no workflow changes were saved. `workflows.spec.ts` verifies the Mock preview makes no workflow API requests. | PASS for these observed Mock actions and no-execution wording; this does not certify every Mock canvas interaction |
| Canonical Workflow Builder mode switch changes the data source while keeping the route | In authenticated Chrome, switched Live `?mode=live#workflows` to Mock `?mode=mock#workflows` and back. The URL hash remained `#workflows`; Live rendered its saved 5-component E2E graph with Run/Publish disabled and an unavailable execution preview. Mock rendered a 7-node concept graph with a labelled simulated timeline, estimated cost/duration, and sample Runs/Versions views. No Save, Run, Restore, or Publish action was submitted. | PASS for same-route mode switching and observed capability/data separation only; no backend operation or end-to-end workflow execution was verified |
| Canonical Live Agents search, empty-result behavior, and selected profile context | Authenticated Live search returned two matching profiles, a no-match query showed `No profiles match this search.`, and clearing restored all 18 profiles. The selected profile detail remained visible while filtered out. No profile action was submitted. | PASS for read-only canonical search/filter behavior |
| Canonical Live Agent profile creation form and persistence boundary | Opened Create Agent and observed name, description, provider/model, linked persona, system/goal prompts, and allowed-tool controls; Cancel closed the dialog without submitting. Source trace: client validates with the shared Zod schema, POSTs `/api/v1/agents`, validates the response, and invalidates the profile query; the authenticated control-plane handler validates fields, assigns creator/version, checks persona binding, persists to the versioned `agents.json` snapshot, and rolls back its in-memory insert if persistence fails. `z_agents.spec.ts` exercises create, search, queue, edit, save and disable against the isolated control plane/worker. No profile was created on the managed installation. | PASS for canonical form open/cancel; persistence and failure behavior PASS only in isolated end-to-end coverage |
| Canonical Live agent prompt editor opens and cancels without a write | Authenticated Chrome on `?mode=live#agents`: opened the selected profile's System Prompt editor, observed both prompt editors and Save profile, then Cancel returned to the profile without submitting. Opened Personas and returned to Settings. No profile or persona mutation was submitted; prompt save and error/persistence paths remain unverified against the managed installation. | PASS for opening/canceling the editor only; Live save path remains covered only by isolated E2E and overall Agents stays INCOMPLETE |
| Filtering an Agents profile preserves selection and unsaved edits | `agents-selection.spec.ts --grep 'Filtering preserves the selected profile and its unsaved edits'`, 1 passed on 2026-12-01; isolated browser with stubbed API responses | PASS for the selected-detail/filter contract in the isolated Playwright test; not managed-installation integration evidence |
| A failed Live profile save preserves the draft and reports the API error | `npm run test:e2e -- e2e/agents-selection.spec.ts --grep 'failed Live profile save keeps the draft open'`, 1 passed on 2026-12-02; an isolated browser returned HTTP 409, and the test observed the error, retained form value, open edit state, and one update request | PASS for the isolated error/preservation contract; canonical profile writes were not submitted |
| Live Agents phone summary opens profile history and run controls safely | `npm run test:e2e -- e2e/agents-mobile-preview.spec.ts --grep 'Live Agents phone summary'`, 1 passed on 2026-12-02 at 390×844; Evidence showed its unavailable explanation, Reviews/Agents tabs changed, New Review retained Live mode while opening Reviews, Manage profiles opened the profile list, All Runs opened Run History, and Run Agent opened the queue dialog without writes or horizontal overflow | PASS for this isolated Live mobile journey; no run was queued and canonical mobile interaction remains unverified |
| Agents performance range and Overview shortcuts | `npm run test:e2e -- e2e/agents-performance.spec.ts`: 3 passed on 2026-12-04. Mock Last 7 Days reduced illustrative points and Last 30 Days restored them without agent/run API reads; Live changed its empty-state copy and kept `?mode=live#agents`. In both modes, View Details, View All Runs, Manage, and the two Edit shortcuts opened their matching tabs with no writes. The populated Live fixture captures deterministic 1672×941 desktop and 390×844 mobile screenshots; Darwin baselines and retained Linux CI actuals were visually inspected. | PASS for these isolated Mock/Live interactions and both-platform screenshot comparisons; canonical Live range behavior remains unaudited |
| Canonical Live Product Workspace sections reflect available records | Selected the persisted product and visited Objectives, Repos, Files, Decisions, History, Knowledge, Configuration, and Templates. Repos and history exposed connected records; Files and Knowledge were unavailable/empty, Decisions reported no records, and section navigation highlighted Repos when selected. No product/configuration write was submitted. | PASS for observed read-only route, section navigation, and capability states |
| Product Workspace mode switch changes the data source while keeping the route | In authenticated Chrome, Mock `?mode=mock#workspace` showed the Nova sample product and illustrative roadmap/workflow cards. After selecting Repos and switching to Live, the URL remained `?mode=live#workspace` and Live showed the persisted Sandbox product, its linked online checkout, saved objectives and WorkGraph history; no Mock values carried over. The local subsection returned to the default overview on mode change. | PASS for route and mode/data boundary; INCOMPLETE for subsection continuity because no retention contract exists |
| Product Workspace short roadmap bars do not show clipped status labels | Canonical authenticated Live Roadmap showed the status text clipped to fragments on short bars; Timeline showed complete status. The defect failed first in `workspace.spec.ts --grep 'hides status text when a roadmap bar is too short'`; branch fix now keeps the date-scaled bar, exposes status/detail as an accessible name and tooltip, and hides text inside bars below 52px. Reran the short-bar regression on 2026-12-02; it passed. | PASS in isolated Live and Mock browser fixtures; canonical Live on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` showed accessible labels on short markers; #580 closed |
| Live Product Workspace delivery metric labels and details do not overlap | Authenticated canonical Live Workspace visibly showed “Spent this month” colliding with `$0.00`; branch fix selects chartless row layout from the shared data shape and wraps supporting text. Reran `workspace.spec.ts` desktop/mobile metric assertions and `workspace-preview.spec.ts` Mock overview together on 2026-12-02; 4 passed across short-bar, desktop/mobile metrics, and Mock rendering. Earlier desktop/mobile screenshots were inspected at 1672×941 and 390×844. | PASS in isolated Live and Mock browser fixtures; canonical Live on `b47258d52ec355ee37b6df903a4de1112721d0f1` showed five readable metric rows; issue #581 closed |
| Live Product Workspace supported writes and reload persistence | `home.spec.ts`: product creation, objective creation, reload, and product/checkout/workflow linkage, 1 passed | PASS (isolated control plane; not managed installation) |
| Canonical Live Reviews shows persisted local-run context and avoids claiming unavailable review evidence | Authenticated Chrome on `?mode=live#reviews`, selected repository `aegis-codex`: Pull Requests and Issues showed 0; Local branches showed 33 runs (31 succeeded, 2 failed). On 2026-12-04, selecting a succeeded run showed its linked objective/unit, evidence, and “no review comments” state; selecting a failed run showed the provider error and truthful failed execution state. Comment, Request changes, and Cancel run were disabled for the selected records. No Live write was submitted. | PASS for the observed read-only states only; eligible worker-backed actions remain unaudited |
| Canonical Reviews mode switch preserves the route and changes data providers | Authenticated Chrome switched `?mode=live#reviews` → `?mode=mock#reviews` → `?mode=live#reviews`. Mock showed its separate 428-item sample PR queue and illustrative detail; returning to Live restored 0 provider pull requests and 33 persisted local runs. The route and selected mode remained correct. Mock actions were not activated; no PR, issue, or run operation was submitted. Browser network requests were not inspected during this interaction. | PASS for observed route continuity and data-source separation; no write or request-audit evidence |
| Reviews Mock approval/merge stay fixture-local and visibly identify simulated completion | Authenticated Chrome on `?mode=mock#reviews`: approved and merged sample PR #4827; the UI said `approved in this preview only` and `merged in this preview only`. Reload restored the sample to In Review. `npm run test:e2e -- e2e/reviews-preview.spec.ts --grep 'local Reviews mock uses its fixture without provider reads or review writes'`: 1 passed; the isolated test asserts no provider API reads or writes while exercising preview actions. | PASS for preview approval/merge isolation and reset only; no real GitHub operation occurred |
| Reviews Mock fixture and Live request contracts | `npm run test:e2e -- e2e/reviews-preview.spec.ts e2e/github-reviews.spec.ts --grep 'local Reviews mock uses its fixture without provider reads or review writes\|Live Reviews merges the exact inspected pull request head through the control plane'`, 2 passed on 2026-12-04. The Live test verifies the exact inspected head is sent to the intercepted control-plane API. | PASS for Mock API isolation and the isolated Live request contract; this was not a real GitHub write |
| Canonical Live Integrations filters and capability states | Control plane, local worker, GitHub credential, and worker CLIs reported connected/ready; storage and unsupported providers reported unavailable/not connected with switches disabled. Infra filter selected and narrowed the grid. No provider mutation submitted. | PASS for observed read-only connectivity and category-filter behavior |
| Integrations Mock filters and local provider actions stay isolated | `integrations-preview.spec.ts`, 3 passed earlier on 2026-12-01 | PASS (Mock preview behavior; no Live provider writes) |
| Projects shows the Live worker inventory and opens repository details | `home.spec.ts`: worker inventory/navigation test, 1 passed | PASS (isolated control plane; #531 and #544 remain open) |
| Projects search keeps selected details aligned and reports no-match state | Reproduced again in authenticated Chrome on the installed Live build: searching `planet_empire_mmo_mvp` reduced the table to that one row while the detail pane still showed `aegis-codex`. Cleared the search afterward. The branch regression passes now: `npm run test:e2e -- e2e/home.spec.ts --grep 'Projects search keeps checkout details aligned'` — 1 passed on 2026-12-02. | PASS in canonical Live on `b47258d52ec355ee37b6df903a4de1112721d0f1`: filtering `ze-480-a` aligned grid/detail, no-match feedback was consistent, clearing restored 52 checkouts, and row selection updated detail; #574 closed |
| Projects Mock shows no sample inventory and makes no project/run API requests | The same focused command above passed the Mock no-inventory/no-request check on this branch head. | PASS (browser test with isolated fixture host; Mock records remain absent) |
| Projects reports pending and failed inventory requests honestly | The same focused command above passed controlled pending and API error states on this branch head. | PASS (isolated browser/API boundary; delayed/error states not exercised on managed installation) |
| Projects pagination exposes the active page size in Mock and Live | Authenticated Chrome on canonical Live `?mode=live#projects` showed 52 rows and a blank `Page Size` selector despite the grid displaying 8 rows per page. Focused E2E failed before the fix because the selector text was blank. After adding supported AG Grid page-size choices, `npm run test:e2e -- e2e/keyboard-selection.spec.ts e2e/home.spec.ts --grep 'Projects pagination keeps selection aligned across pages\|Projects Mock remains empty without Live inventory requests'` passed 2 tests: Live displays 8, changing to 20 shows all 10 fixture rows while retaining Repository 9 selection, and Mock displays 8 without inventory requests. | PASS in isolated browser/API fixtures for the selector and page-size interaction; the fix is deployed; canonical post-fix Page Size selection has not been rechecked, while #591 is closed based on its focused regression |
| Canonical Live Reports provider history reports backend availability honestly | Authenticated Chrome Network panel showed two real `workflow-run-history` requests for different repositories, one HTTP 502 and one HTTP 200. Reports displayed its unavailable explanation for the failing history. No write occurred; upstream cause is not established, so this is recorded as a variable provider response rather than a confirmed product defect. The isolated browser regression returns complete history for one repository and 502 for another; the UI suppresses partial delivery/cycle/CI totals and sparklines (`npm run test:e2e -- e2e/report-summary-metrics.spec.ts`, 2 passed). A Go handler test checks both PR and workflow history return generic 502 responses without provider details (`go test ./cmd/zenchron -run 'TestGitHubReportHistoryMapsProviderFailuresToBadGateway' -count=1`, passed). | PASS for explicit unavailable UI and safe handler error responses in isolated fixtures; underlying provider failure and broader error journeys remain unaudited |
| Mock Workflow Builder reference tabs, geometry, and local-only actions work without API traffic | `npm run test:e2e -- e2e/workflows.spec.ts e2e/workflows-live.spec.ts`, 5 passed on 2026-12-02: both Mock preview tests and three isolated Live persistence/error journeys. Mock tests confirmed no workflow API reads or writes while exercising local create/delete, palette filtering/search, canvas tools, and preview actions. | PASS for the exercised Mock preview controls and isolated Live workflows; Live tests use the fixture control plane, not the canonical installation |
| Product Workspace Mock overview matches its reference and makes no protected API requests | `workspace-preview.spec.ts`, one test passed | PASS (Mock preview only) |
| Agents Mock labels illustrative data, filters/sorts profiles, and keeps actions fixture-local | `z_agents.spec.ts`: 3 preview tests passed | PASS (Mock preview only) |
| Header search shortcut focuses its input before navigating | Added a visible-ready check before Ctrl+K so the browser test waits for the shell before sending the shortcut. `npm run test:e2e -- e2e/shell.spec.ts --grep 'header search and menus navigate within the local preview' --repeat-each=5`, 5 passed on 2026-12-01; PR #577 CI run 46667084807 passed Go, macOS, and dashboard jobs. | PASS; #555 closed with the focused and CI evidence |
| Live persistence and backend behavior for every feature | Not yet exercised route-by-route against the canonical installation | INCOMPLETE |
| Visual parity for every reference at 1672×941 and 390×844 | All 16 files under `mocks/` are mapped to dashboard routes or Workflow Builder subviews in this inventory and have been opened. `dashboard-regression.spec.ts` covers the default state of all ten routes in both modes at both review viewports with fixed locale/time and Darwin/Linux baselines (80 screenshots). Recorded direct comparisons cover both Overview references; Objectives; the Workflow Builder main view and Settings, Runs, Permissions, Schedules, and Versions subviews; Agents and Reviews; Product Workspace; Integrations/Settings; and Reports. The composite Agents phone and Settings mobile states were compared with current mobile baselines. These comparisons assess structure and content hierarchy; monitor/phone framing and crops are not pixel-calibrated. The mobile WorkGraph phone remains `BLOCKED` on product decision #618. Additional selected, loading, empty, error, expanded, and long-content states remain incompletely compared across routes. | INCOMPLETE |

## Backend and persistence map

| Capability | Live source of truth | Persistence / operation | Honest current boundary |
|---|---|---|---|
| Dashboard identity and mode | URL plus auth-session response | URL history; OAuth session cookie where configured | Non-local hosts are always Live. Local Mock fixtures never authorize operations. |
| Health, worker readiness and checkouts | `/healthz`, `/api/v1/workers`, `/api/v1/projects` | Worker heartbeat is ephemeral; checkout files stay on worker | UI shows known worker facts, not worker filesystem paths. |
| Objectives, workflows, agent profiles, products | Control-plane API and versioned JSON snapshots | Supported create/edit/archive/workflow/profile operations use current APIs | Fields absent from persisted contracts remain unavailable. |
| WorkGraphs and decisions | Objective orchestration API and durable plan/decision records | Governed actions bind to current graph/decision records | Mock mode keeps operations local or disabled; unknown state is not treated as success. |
| Reviews and publication | GitHub plus agent-run/control-plane APIs | Authorized GitHub review, sync, publication and merge actions | Exact subject and authorization are required; illustrative scorecards are not available. |
| Integrations and organization Settings | Shell facts plus `/api/v1/system/organization` | Configured-admin profile writes use the versioned atomic `organization-settings.json` snapshot with revision checks; existing `products.json` stays compatible | Profile is editable only by configured admins. Secret handling, policies, RBAC, budgets, notifications and audit storage are unavailable. |
| Reports | Complete GitHub history and recorded agent-run usage | Read-only aggregation; CSV download | Missing/truncated source history is reported as unavailable; no synthetic PDF/XLSX data. |
| Workflow schedules/versions/permissions | No endpoint/store found | None | Concept image controls are not Live capabilities and need product semantics before implementation. |

The current architecture already feeds shared page layouts from mode-specific source objects in several domains; see
`docs/architecture/dashboard-modes.md`. The evidence does not justify a dashboard rewrite or cross-page consolidation
pass. Keep evaluating page-local conditionals when making a concrete fix and consolidate only when the shared behavior
is demonstrated.

## GitHub tracking checked

Code/test head `cd75e4f26e90498dee5f50ff9ff967ed323ff7c0` passed CI run
[46820669459](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46820669459): Go formatting, vet, full tests/build
and file-size check; dashboard typecheck/build, full Playwright and first-workflow browser suites; and macOS companion tests.
In this resumed audit, `npm run test:e2e -- e2e/dashboard-regression.spec.ts` passed all 4 route/mode/history tests;
the focused Mock Settings section test and isolated Live Settings boundary test also passed (1 each).
The following matrix-only evidence update does not change code or tests.
The canonical Reports Mock capture at 1672×941 was inspected against its reference; this does not certify the remaining
visual states. At the time this note was written, PR #577 remained open and unmerged, so branch fixes still awaited
review and deployment.

Ready-for-review [PR #577](https://github.com/bogdaniel/zenchron-engineering-os/pull/577) contains the branch fixes. CI run [46700947692](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46700947692) passed all jobs, including Go, macOS, the full dashboard Playwright suite, and the first-workflow browser scenario, on prior code head `15a3831fe8ca18d8497eb20f25b01149bc3c2967`. CI run [46707609264](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46707609264) on code/test commit `1a6171218adda46a965658e6486be59a1c81e2b3` was canceled after later PR commits: macOS passed, Go format/vet/tests passed before Go build was canceled, and dashboard typecheck/build passed before Playwright installation was canceled and E2E skipped. The later full CI run [46708798635](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46708798635) passed Go, macOS, the full dashboard Playwright suite, and the first-workflow browser suite on code/test-equivalent commit `6968872c1ab538dee4c87ae8201d0ba156e92298`. Subsequent commits `536a243`, `095cd85`, and `679435f` update reconciliation evidence only. Full CI run [46711436243](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46711436243) on `095cd85` was canceled when a newer commit was pushed; full CI run [46711813259](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46711813259) passed Go, macOS, the full dashboard Playwright suite, and the first-workflow browser suite on code-test-equivalent commit `679435f`. CI run [46714988019](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46714988019) passed all Go, macOS, dashboard Playwright, and first-workflow jobs on reconciliation-only head `2cf884d`. Its first dashboard attempt had one 30-second timeout waiting for the Integrations `Other` menu item; all other 185 tests passed. The failed dashboard job was rerun and passed. The affected focused test also passed locally three times, with no behavior change made for the unrepeatable timeout. At the time this note was written, the latest observed PR state was open and unmerged, with no owner approval, a COMMENTED CodeRabbit review, and all six inline review threads resolved. Earlier full CI runs [46722249612](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46722249612) and [46726322698](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46726322698) passed Go, macOS, the full dashboard Playwright suite, and the first-workflow browser suite. The canonical installation remains at `9abf0aca88517721ae843095da806e62e33e9cba`; authenticated Chrome confirmed read-only Mock/Live route switching, reproduced the Settings rail selection gap in both modes, confirmed the roadmap and Live metrics defects in the installed revision, and inspected Workspace and Overview data with real Live values and explicit unavailable states. Keep issues #572, #574, #575, #576, #579, #580, #581, #582, and #583 open until review, deployment, and their canonical acceptance checks.

Code/test head `8e6d8b0726b7e557b54d88206ed87b2645fcb237` passed CI run [46741668619](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46741668619) on the docs-only descendant `db11fa1`: Go formatting, vet, full Go tests/build, and file-size checks; dashboard typecheck/build, full Playwright suite, and first-workflow browser suite; and macOS companion tests. The full dashboard suite includes the Mock Reports Insights and percentile regressions. Additional focused local verification: 6 Agents Mock/isolated Live tests plus 1 isolated worker journey; 2 Integrations Mock/isolated Live tests; 4 Projects Mock/isolated Live/navigation/error tests; 6 Reviews Mock/isolated Live/API-contract tests; 5 Workflow Builder Mock/isolated Live/persistence tests; 5 Objectives view/form tests; and 4 Planner/WorkGraph tests including a complete isolated governed run. Reports Mock passed 2 tests in the preceding focused run. Dashboard typecheck and file-size check pass. CI for the last pushed documentation head `8079f3e` was in progress as [46751912091](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46751912091) and [46751904042](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46751904042).

CI run [46765690900](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46765690900) passed all jobs on head `d3f778f`: Go formatting, vet, full tests/build and file-size check; dashboard typecheck/build, full Playwright suite and first-workflow browser suite; and macOS companion tests. On this resumed session, the focused Settings mode-history browser test passed (1 test), and the combined Mock Settings section and isolated Live Settings capability-boundary tests passed (2 tests).

CI run [46778792455](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46778792455) passed Go formatting, vet, full Go tests/build, and the file-size check; dashboard typecheck/build, the full Playwright suite, and the first-workflow browser suite; and macOS companion tests on current branch head `be3473a`.

CI run [46782910154](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46782910154) passed all jobs on code/test head `c6d6568`: Go formatting, vet, full tests/build and file-size check; dashboard typecheck/build, full Playwright and first-workflow browser suites; and macOS companion tests. The delivery-report retry regression was repeated locally three times after freezing the clock before opening the report.

The shared Shell notification menu had reported “No new notifications” in both modes without reading a notification source. The branch now identifies Mock notification data as absent from the preview and Live notifications as unavailable. Regression checks passed after reproducing the old copy failure in both modes. On the canonical installation (`9abf0aca8851`), authenticated Chrome opened `?mode=live#overview`, then changed only `mode` to Mock and opened the same menu; both showed the stale message. Issue [#584](https://github.com/bogdaniel/zenchron-engineering-os/issues/584) records the paired result and remains open until the branch is deployed and verified.

Relevant open dashboard issues verified on 2026-12-02:

- [#573](https://github.com/bogdaniel/zenchron-engineering-os/issues/573): owner-approved profile scope is implemented on this branch with configured-admin authorization, persistence, revision conflicts, validation, isolated UI/backend coverage, and a route-level test proving that no-policy and non-admin sessions are denied. Pending saves disable profile edits and block navigation until completion; dirty drafts require confirmation before navigation, Back/Forward history traversal, mode switching, or reload. A new Forward-cancel regression failed before the history-direction fix and passes afterward; the draft remains visible and the URL returns to Settings. Authenticated canonical Live verification remains required before closure.
- [#572](https://github.com/bogdaniel/zenchron-engineering-os/issues/572): reproduced Settings rail active-section defect;
  reproduced again in the canonical Mock and Live installation at revision `9abf0aca8851`; fixed and covered in this
  branch, awaiting review/merge and deployment before closure.
- [#574](https://github.com/bogdaniel/zenchron-engineering-os/issues/574): Live Projects search showed a filtered-out checkout in the detail panel; re-reproduced on canonical revision `9abf0aca8851` on 2026-12-02, fixed in this branch, and the focused regression passed (1 test); awaiting review, merge, and deployment.
- [#575](https://github.com/bogdaniel/zenchron-engineering-os/issues/575): Projects grid/detail copy implied no inventory during loading and suggested starting the worker after API failure; controlled browser reproduction, branch fix and regression test recorded; awaiting review/deployment.
- [#591](https://github.com/bogdaniel/zenchron-engineering-os/issues/591): canonical Projects Live showed a blank Page Size selector while paging at 8 rows. The branch now lists 8/20/50/100, with Mock/Live fixture regressions passing; awaiting review, deployment, and canonical recheck.
- [#576](https://github.com/bogdaniel/zenchron-engineering-os/issues/576): Agents long-description detail headers clipped the status and action labels; reproduced in canonical Live and a focused browser test, fixed in this branch with desktop/mobile label-width regression coverage; awaiting review/deployment.
- [#578](https://github.com/bogdaniel/zenchron-engineering-os/issues/578): owner-approved scope is implemented using existing create/edit/validate APIs; unsupported runs (unassociated), schedules, per-workflow permissions, publish, direct run and historical version actions remain unavailable. Backend authorization/persistence/failure and isolated browser coverage pass; exact-head CI run [46912518825](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46912518825) passed. Canonical Live Validate succeeded on installed revision `9abf0aca8851`; no save/create was submitted because of durable data/version changes. Keep open until the reviewed build is deployed and the canonical save/persistence journey is verified.
- [#579](https://github.com/bogdaniel/zenchron-engineering-os/issues/579): Empty Integrations category had no explanation in Mock or Live. Reproduced in authenticated canonical Live; the shared branch fix now presents an accessible empty state in both modes. Focused Mock/Live fixture regressions pass; canonical installation still needs the reviewed revision deployed before issue closure.
- [#580](https://github.com/bogdaniel/zenchron-engineering-os/issues/580): Product Workspace Live Roadmap clipped labels when short date-scaled bars were crossed by today's marker. Reproduced in authenticated Chrome; shared renderer fix and short/normal-bar browser regressions pass on the branch. Canonical verification after deployment remains pending.
- [#581](https://github.com/bogdaniel/zenchron-engineering-os/issues/581): Live Product Workspace Delivery Metrics label/value overlap reproduced on the authenticated canonical dashboard. Chartless shared layout fix and desktop/mobile isolated Playwright regressions pass on the branch; canonical post-deployment verification remains pending.
- [#582](https://github.com/bogdaniel/zenchron-engineering-os/issues/582): Settings informational dialog close controls lacked an accessible name in canonical Chrome. PR #577 names the shared informational dialog close button; focused Live browser coverage verifies close-button activation for Roles and Secrets, Escape for Budget usage, and focus restoration. The focused Settings rerun on 2026-12-02 passed. Canonical verification after deployment remains pending.
- [#583](https://github.com/bogdaniel/zenchron-engineering-os/issues/583): Live Overview kept a cached signed-in shell after Action Required returned 401. The branch revalidates the shared session, preserves the Live return route, and stops queue polling when authentication is invalid; isolated browser regressions pass. Canonical post-deployment verification remains pending.
- [#584](https://github.com/bogdaniel/zenchron-engineering-os/issues/584): the installed notification menu claims “No new notifications” without a feed. The same Overview route was checked by changing only `mode`; the stale message appeared in both modes. The branch now labels Mock data as preview-only and Live notifications as unavailable; canonical post-deployment verification remains pending.
- [#585](https://github.com/bogdaniel/zenchron-engineering-os/issues/585): successful Live sign-out must clear protected cached dashboard data. The focused isolated browser regression displays a unique organization record before logout, verifies it disappears with the sign-in screen, and confirms protected polling stops. Canonical Chrome verified the sign-in screen and preserved return URL after sign-out, then restored authentication; protected-cache clearing and polling remain unverified.
- [#592](https://github.com/bogdaniel/zenchron-engineering-os/issues/592): top-level navigation retained the previous route's scroll offset. The branch resets scroll on route changes while preserving Settings subsection scrolling; Mock and isolated Live regressions pass, with canonical post-deployment verification pending.
- [#593](https://github.com/bogdaniel/zenchron-engineering-os/issues/593) is closed after canonical Mock Reviews on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` confirmed that filtering out selected PR #4827 shows an explicit out-of-filter state without stale summary, pipeline, diff, or suggestions, and selecting visible PR #4819 displays its own details. The current focused regression `npm run test:e2e -- e2e/reviews-preview.spec.ts --grep 'local Reviews keeps its selected detail aligned with queue search results'` passed 1 test on 2026-12-04; it is fixture-backed evidence supplementary to the canonical check, not a new canonical capture.
- [#594](https://github.com/bogdaniel/zenchron-engineering-os/issues/594): all ten routes now have deterministic Mock/Live desktop/mobile screenshot assertions and platform-specific macOS/Linux baselines. The focused all-route test and full CI run 46849471300 pass. Per-page comparison against every approved reference remains incomplete; the route screenshots do not certify every visual detail or state.
- [#595](https://github.com/bogdaniel/zenchron-engineering-os/issues/595): canonical authenticated Live→Mock Projects switching exposed cached checkout and worker details under the Mock badge. Shared app-to-page props now withhold cached Live query results in Mock; the canary regression passed locally after reproducing the pre-fix failure. All ten Mock routes now also have a no-Live-endpoint browser assertion. Exact-head CI run [46920565066](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46920565066) passed. Canonical verification awaits review and deployment.
- [#596](https://github.com/bogdaniel/zenchron-engineering-os/issues/596): the shared shell polled `/healthz` every five seconds in local Mock despite the documented session-only boundary. `health` is now disabled in Mock; the controlled-clock mode-host browser test verifies no initial Live endpoint reads and that polling stops after Live→Mock. Exact-head CI run [46920565066](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46920565066) passed. Canonical network verification awaits review/deployment.
- [#597](https://github.com/bogdaniel/zenchron-engineering-os/issues/597): Mock provider category badges were hardcoded and disagreed with the rendered fixture. Counts now derive from the shared provider category list and each mode's own provider records; focused Mock/Live browser assertions pass. Refreshed desktop/mobile Darwin/Linux route baselines show the inspected 10-provider fixture; the focused route screenshot test passes, and exact-head CI [46933801260](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46933801260) passes on `042c8ac`. Keep open pending PR review and canonical post-deployment verification.
- [#598](https://github.com/bogdaniel/zenchron-engineering-os/issues/598): Mock Product Workspace Knowledge selected an empty section. The branch now mounts its explicit unavailable state without API traffic and removes the no-op View All action; the focused browser test and desktop/mobile screenshot checks passed in prior runs. The installed `9abf0aca8851` build still needs the branch deployed and canonical Mock recheck.
- [#599](https://github.com/bogdaniel/zenchron-engineering-os/issues/599): Objective section and detail tablists lacked keyboard focus management and arrow navigation in both modes. The active tab now has the only tab stop; Left/Right wrap and Home/End select the expected tab. Pre-fix regressions failed, the focused Mock/isolated-Live test passed, the 18-test Objectives views spec and 20-test Planner/WorkGraph spec passed. Canonical post-deployment verification remains pending.
- [#600](https://github.com/bogdaniel/zenchron-engineering-os/issues/600): Agents mobile tabs lacked keyboard focus management and arrow navigation. Shared tab handling now applies to Agents/Reviews/Evidence at 390×844. The pre-fix test failed; the focused regression and full four-test mobile spec pass in Mock and isolated Live. Mock made no protected reads; Live reads were limited to observed shell and Agents endpoints. Canonical post-deployment verification remains pending.
- [#601](https://github.com/bogdaniel/zenchron-engineering-os/issues/601): Workflow Builder Run Preview, Component settings, and Runs detail tablists lacked keyboard navigation; Run Preview also placed its heading inside the tablist. The shared helper now skips disabled tabs, all three tablists have roving focus, and the heading is outside the tablist. The focused Mock/isolated-Live regressions, all six Workflow Builder specs, and 22 Objectives/Agents consumer tests passed. The Mock regression asserts exactly one tab stop in each tablist. Exact-head full CI [47059198600](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47059198600) passed; authenticated post-deployment verification remains pending.
- [#303](https://github.com/bogdaniel/zenchron-engineering-os/issues/303): Agents rendered its page-specific title as `h2`; a generic “Good morning” `h1` was present in the shared shell. The route regression failed before the fix because the named Agents level-1 heading was absent. Agents now explicitly renders its title as `h1`, and the Mock/Live route test asserts it. Canonical verification awaits review, deployment, and post-deployment check.

- [#540](https://github.com/bogdaniel/zenchron-engineering-os/issues/540) and [#531](https://github.com/bogdaniel/zenchron-engineering-os/issues/531): Product Workspace/project creation and folder selection remain tracked capability gaps. For #531, the companion currently authenticates only `GET /api/v1/system/status` with a status-scoped grant; it has no command channel to open `NSOpenPanel` or request a worker restart. Reusing the status credential for folder selection or worker control would expand its current authority. The implementation therefore needs a separately defined, narrowly scoped authorization and request lifecycle before it can safely fulfill the issue's "paired companion" flow; no local paths should be sent to the control plane. Issue [#544](https://github.com/bogdaniel/zenchron-engineering-os/issues/544) is open with state `reopened`: merged PR #554 (`b64f3bc`) persists the first hostname-derived ID, and the installed-release upgrade was verified to retain the existing worker ID and repository links. The remaining hostname-change/restart check is explicitly reserved for the owner because it changes machine settings; do not change the live hostname for automation.
- [#277](https://github.com/bogdaniel/zenchron-engineering-os/issues/277) and [#269](https://github.com/bogdaniel/zenchron-engineering-os/issues/269): Product Workspace and broader product-orchestration scope.
- [#468](https://github.com/bogdaniel/zenchron-engineering-os/issues/468): partially addressed local sign-in and companion-pairing path. The current Settings page shows the managed Local workspace setup instructions and separates dashboard OAuth from updater credentials; the menu explains that local status does not need a Dashboard grant. Feature docs and `TestManagedOAuthSetupCompletesLocalOnboarding` cover the safe setup path; `go test ./cmd/zenchron -run 'TestManagedOAuthSetupCompletesLocalOnboarding' -count=1` passed, as did `auth.spec.ts`'s “local workspace explains that menu status does not need a Dashboard grant” (1 isolated browser test), on 2026-12-04. The canonical managed installation's unconfigured OAuth→setup→real pairing journey has not been exercised; keep the issue open.
- [#555](https://github.com/bogdaniel/zenchron-engineering-os/issues/555): closed after the five-repeat focused browser run and full PR CI passed.

Related closed issues checked include [#367](https://github.com/bogdaniel/zenchron-engineering-os/issues/367) (Projects Mock
does not fabricate checkouts), [#344](https://github.com/bogdaniel/zenchron-engineering-os/issues/344) (run evidence in the
dashboard), [#437](https://github.com/bogdaniel/zenchron-engineering-os/issues/437) (Settings integration wording),
[#366](https://github.com/bogdaniel/zenchron-engineering-os/issues/366) (first workflow creation), and
[#389](https://github.com/bogdaniel/zenchron-engineering-os/issues/389) (Live Reviews merge). The repository issue search
confirmed that the Settings rail active-section defect is tracked by [#572](https://github.com/bogdaniel/zenchron-engineering-os/issues/572);
the verified defect is fixed in source and its regression is covered, pending reviewed deployment.

## Focused regression entry points

- Whole-route/mode and viewport smoke: `cd dashboard && npm run test:e2e -- e2e/dashboard-regression.spec.ts` (all ten routes in both modes at 1672×941 and 390×844, including horizontal overflow checks).
- Mode-switch Back/Forward behavior: `cd dashboard && npm run test:e2e -- e2e/dashboard-regression.spec.ts --grep 'browser history restores mode'`.
- Overview visual and interaction regression: `cd dashboard && npm run test:e2e -- e2e/dashboard-regression.spec.ts e2e/overview.spec.ts e2e/overview-live.spec.ts`.
- Settings navigation and preview interactions: `cd dashboard && npm run test:e2e -- e2e/integrations-preview.spec.ts`.
- Mock/Live provider counts: `cd dashboard && npm run test:e2e -- e2e/integrations-preview.spec.ts e2e/system.spec.ts --grep "local Integrations mock filters|settings and integrations routes"`.
- Live Settings boundary: `cd dashboard && npm run test:e2e -- e2e/system.spec.ts --grep "settings and integrations"`.
- Objectives Mock/Live behavior: `cd dashboard && npm run test:e2e -- e2e/objectives-views.spec.ts --grep 'Objectives in Mock renders|Objectives in Live uses the approved layout'`.
- Live Objective detail actions: `cd dashboard && npm run test:e2e -- e2e/objectives-views.spec.ts --grep 'Live Objective detail copies its deep link'`.
- Product Workspace roadmap bars and Timeline: `cd dashboard && npm run test:e2e -- e2e/workspace.spec.ts --grep 'hides status text when a roadmap bar is too short|matches its desktop frame and filters products'`.
- Live objective/workflow integration: `cd dashboard && npm run test:e2e -- e2e/workflow-builder-plan.spec.ts --grep 'Live connected journey'`.
- Workflow graph persistence: `cd dashboard && npm run test:e2e -- e2e/workflows-live.spec.ts --grep 'Live workflow keeps saved node positions|workflow graph can be edited and saved to the control plane'`.
- Agents persistence: `cd dashboard && npm run test:e2e -- e2e/z_agents.spec.ts --grep 'Live personas persist through create, edit, duplicate, disable, and profile binding|agent profiles can be saved and disabled from the dashboard'`.
- Product Workspace persistence: `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Product Workspace groups live repositories into persisted products'`.
- Reviews Mock and request contract: `cd dashboard && npm run test:e2e -- e2e/reviews-preview.spec.ts e2e/github-reviews.spec.ts --grep 'local Reviews mock uses its fixture|Reviews syncs provider queues and submits GitHub PR reviews'`.
- Live Reviews mobile tab: `cd dashboard && npm run test:e2e -- e2e/github-reviews.spec.ts --grep 'Reviews syncs provider queues and submits GitHub PR reviews'`.
- Reports preview and CSV safety: `cd dashboard && npm run test:e2e -- e2e/reports-preview.spec.ts e2e/reports-csv-export.spec.ts`.
- Reports complete/truncated history: `cd dashboard && npm run test:e2e -- e2e/reports.spec.ts --grep 'Reports derives GitHub delivery metrics from complete pull-request history|Reports suppresses GitHub delivery metrics when PR history is truncated'`.
- Reports Live filters, CSV exports, and mobile keyboard-scrolling tables: `cd dashboard && npm run test:e2e -- e2e/reports.spec.ts --grep 'report scope filters live snapshots by product and resets them'`.
- Objective plan end-to-end harness: `cd dashboard && npm run test:e2e -- e2e/orchestration.spec.ts --grep 'plan approved in the dashboard runs through decision, review, remediation, and integration'`.
- Delivery-report failure and retry: `cd dashboard && npm run test:e2e -- e2e/orchestration.spec.ts --grep 'delivery report retries a failed read'`.
- Delivery-report Hide and polling: `cd dashboard && npm run test:e2e -- e2e/orchestration.spec.ts --grep 'hiding the delivery report stops'`.
- Live Overview connection state: `cd dashboard && npm run test:e2e -- e2e/overview-live.spec.ts --grep 'dashboard displays the connected control plane and local worker'`.
- Notifications Mock/Live provider boundaries: `cd dashboard && npm run test:e2e -- e2e/shell.spec.ts e2e/overview-live.spec.ts --grep 'header search and menus navigate within the local preview|Live notifications explain'`.
- Sign-out failure and protected-polling regressions: `cd dashboard && npm run test:e2e -- e2e/auth.spec.ts --grep 'failed sign-out|successful sign-out stops protected dashboard polling'`.
- Run queue, worker readiness, Reviews evidence, and issue/review operation contracts: `cd dashboard && npm run test:e2e -- e2e/z_run_evidence.spec.ts` (15 isolated browser tests, 2026-12-02; fake worker and intercepted APIs).
- Projects worker inventory: `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects page shows the live local worker inventory'`.
- Projects search/detail, Mock isolation, and loading/error copy: `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects search keeps checkout details aligned|Projects Mock remains empty|Projects loading and failure states'`.
- Live→Mock cached project isolation: `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects does not show cached Live inventory'` (reproduced before fix, 1 passed after fix; issue #595).
- Mock endpoint isolation across all ten routes and Live health-poll shutdown: `cd dashboard && npm run test:e2e -- e2e/mode-host-boundary.spec.ts` (3 passed; new all-route network-boundary test and controlled-clock test; issue #596).
- Workflow Builder Mock references: `cd dashboard && npm run test:e2e -- e2e/workflows.spec.ts --grep 'local Workflow Builder mock preview uses its fixture without API reads or writes'`.
- Product Workspace Mock overview: `cd dashboard && npm run test:e2e -- e2e/workspace-preview.spec.ts`.
- Agents Mock preview: `cd dashboard && npm run test:e2e -- e2e/z_agents.spec.ts --grep 'Agents local design preview labels illustrative metadata without API reads|Agents local preview filters and sorts profiles without API writes|Agents preview actions update only the local fixture'`.
- Header search regression: `cd dashboard && npm run test:e2e -- e2e/shell.spec.ts --grep 'header search and menus navigate within the local preview'`.
- Keep page-specific contract tests in their existing specs; this matrix is not evidence that every interaction has been exercised.

## Approved Settings and Workflow Builder verification

On 2026-12-02, the configured-admin organization settings backend tests passed:
`go test ./cmd/zenchron -run 'TestOrganizationSettings' -count=1`. This covers configured-admin enforcement,
validation without mutation, concurrent revision conflicts, persistence/reload, and rollback. The focused Settings
browser case passed (`system.spec.ts`, “Live organization profile saves confirmed revisions and preserves edits
after failure”), covering client validation, pending state, confirmed save, reload display, and failed-save draft
retention through controlled API responses. Three additional Settings navigation browser cases passed across Mock and
isolated Live: active rail state, route scroll reset, and truthful Live provider/settings capability states
(`system.spec.ts` and `integrations-preview.spec.ts`). Two Workflow Builder browser cases passed (`workflows-live.spec.ts`,
“workflow graph can be edited and saved to the control plane” and “Live workflows can create the first workflow and
report failed loads and saves”) using the isolated test control plane and worker. These browser runs are not tests
against the authenticated installation. Canonical verification of Live Settings persistence and Workflow Builder
create/save remains blocked because the managed installation at port 8080 did not start; do not close #573 or #578.
After the unsaved-draft guard was added, the focused Settings spec passed 4 tests for reload, sidebar/history
navigation, mode switching, confirmed save, and failed-save retention. The shared route regression passed 4 tests
across all ten routes and Mock/Live switching, and `mode-host-boundary.spec.ts` passed 3 isolation tests on commit
`4a226d2`. These use isolated test services and do not replace authenticated canonical verification.

## Additional page-level browser sweeps

On 2026-12-03, Workflow Builder mobile section navigation gained keyboard coverage in both modes. The Mock preview
test traverses Runs, Tasks, and Approvals with Tab/Enter, verifies the visible keyboard focus state and selected
section, and confirms the selected section scrolls into view; it makes no workflow API requests. The Live workflow
test repeats keyboard navigation through the isolated control-plane fixture and verifies the selected section and
visible Approvals target. Focused commands passed: `cd dashboard && npm run test:e2e -- e2e/workflow-mobile-preview.spec.ts
--grep 'Workflow Builder sections support keyboard navigation in Mock'` (1 passed) and
`cd dashboard && npm run test:e2e -- e2e/workflows-live.spec.ts --grep 'workflow graph can be edited and saved to the
control plane'` (1 passed). The whole `workflow-mobile-preview.spec.ts` file also passed (2 tests). The Live test uses
an isolated fixture; this is not canonical authenticated Live verification. Full exact-head CI run
[46981739828](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46981739828) passed on code/test head
`c4f25ca37c5d42711f9d61f5f30c5920e5992c47`, including Go, macOS, dashboard typecheck/build, the full Playwright suite,
and the first-workflow browser suite. Workflow Builder remains `INCOMPLETE` for the broader interaction and visual
audit.

On 2026-12-02, the Reports page suite passed all 15 tests across `reports.spec.ts`, `reports-preview.spec.ts`, and
`reports-csv-export.spec.ts`. This covered Mock isolation and Insights selection; Live range/product filtering,
complete/truncated provider history, retryable errors, cost-data provenance, and chart boundaries; CSV formula safety;
and the existing layout assertions. The Agents page suite passed all 18 tests across `z_agents.spec.ts`,
`agents-selection.spec.ts`, `agents-personas-errors.spec.ts`, and `agents-performance.spec.ts`, covering profile and
persona persistence against the isolated control plane, save/load failures, Mock-local actions, filtering/sorting,
queue gating, responsive layout, and worker/run/review journeys using the repository's fake CLI. These runs used
isolated test services and do not replace authenticated canonical Live verification; both page rows remain
`INCOMPLETE` pending their remaining control audits and Live installation checks.

Further route suites passed on 2026-12-02: Objectives/Planner/WorkGraph (39 tests across `objectives-views.spec.ts`,
`workflow-builder-plan.spec.ts`, and `orchestration.spec.ts`); Workflow Builder (6 tests across `workflows-live.spec.ts`,
`workflows.spec.ts`, and `workflow-mobile-preview.spec.ts`); Product Workspace (18 tests across `workspace.spec.ts`
and `workspace-preview.spec.ts`); Reviews (7 tests across `reviews-preview.spec.ts` and `github-reviews.spec.ts`);
Integrations/Settings (8 tests across `system.spec.ts` and `integrations-preview.spec.ts`); Projects (7 focused tests
across `home.spec.ts` and `keyboard-selection.spec.ts`); Overview/Action Required (22 tests across `overview.spec.ts`,
`overview-live.spec.ts`, and `action-required.spec.ts`); and auth/shell (13 tests across `auth.spec.ts` and
`shell.spec.ts`). The four-test `dashboard-regression.spec.ts` suite passed for all ten routes in both modes and its
desktop/mobile assertions; the three-test `mode-host-boundary.spec.ts` suite passed for non-local mode suppression and
Mock's session-only network boundary. All used isolated test services or intercepted API fixtures; none touched
canonical Live. Three Agents mobile tests, three System Update tests, and 15 run-evidence/queue browser tests also
passed. The run-evidence suite intercepts all GitHub/control-plane operations and uses the fake test worker; the
System Update suite does not start a managed update. No new defect was exposed by these runs. Their scoped success does
not turn the page rows into full-audit `PASS` statuses.

On 2026-12-03, the 390×844 Reports Mock route baseline was downscaled and visually inspected. The scope controls and
metric cards use a two-column layout, with fixed bottom navigation visible; no matching mobile reference exists. Exact
head CI run [46987373175](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46987373175) completed
successfully on PR head `9ccb59a4e2ea2e4fdf01dad02e3b7919be53d8a6`: Go, macOS, dashboard typecheck/build, full Playwright,
and the first-workflow browser suite all passed. This does not replace the required authenticated canonical acceptance
checks for the unmerged Settings and Workflow Builder changes.

## Remaining audit work

Full page-by-page control audits, canonical Live persistence journeys, visual comparisons for the remaining references,
and remaining desktop/mobile states across the dashboard (including Settings) are `INCOMPLETE`. Do not mark those
areas complete based only on source inspection, this matrix, or the route smoke suite. Continue adding item-level rows
and evidence here as each page is audited.

## Canonical availability and Settings keyboard check (2026-12-03)

- The Settings Configuration rail now has an isolated Playwright regression for keyboard-only Policies/Permissions
  traversal across all six sections in Mock and Live at 390×844. The focused Settings rail test passed (1 test); the
  Settings and Integrations specs passed 13 tests. `go vet ./...`, dashboard
  typecheck, gofmt, file-size, and `git diff --check` passed. These test and matrix updates are on PR #577.
- After a sandboxed launcher attempt timed out, the documented `./dev.sh` succeeded with loopback access. The existing
  canonical service returned HTTP 200 from `/healthz` and `/`, at the older installed revision
  `9abf0aca88517721ae843095da806e62e33e9cba`. No authenticated browser interaction or data write was performed in
  this check; PR #577 remains undeployed. Exact-head CI run [46998800719](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/46998800719)
  passed after this check. Later exact-head run [47000552116](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47000552116)
  passed all jobs on `9d5aa5e`. Commit `db71a07` added populated Live Workflow Builder screenshot assertions and
  Darwin baselines; the focused local spec passed all 3 tests. Exact-head CI run
  [47002701857](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47002701857) passed Go and macOS
  but failed the dashboard Playwright step because the two Linux baselines were missing. The retained Linux desktop
  and mobile actuals were inspected; those baselines have now been added from the CI render. The full relevant
  workflow spec, `go vet ./...`, dashboard typecheck, file-size check, and diff check pass locally. Exact-head CI
  run [47003959960](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47003959960) passed Go,
  macOS, dashboard typecheck/build, the full dashboard Playwright suite, and the first-workflow browser suite on
  `789344b`. The subsequent documentation-only head `e398675` also passed complete CI runs
  [47004994714](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47004994714) and
  [47005002361](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47005002361). Exact-head CI
  run [47006641597](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47006641597) passed all jobs
  on `66637aa`. At the start of the latest continuation, `/healthz` refused the connection; the documented
  `./dev.sh` launcher then restored the existing canonical installation. `/healthz` returned `status: ok` at
  revision `9abf0aca88517721ae843095da806e62e33e9cba`, and `/` returned the dashboard. No authenticated browser
interaction or data write was performed. At the time of that check PR #577 was unmerged and the installed revision
was older, so
  canonical verification of the branch is still pending.

## Reports latency source and canonical launcher recheck (2026-12-03)

- The Reports Live percentile controls are now recorded as `BACKEND_MISSING`: `reportsView.tsx` always passes an
  empty latency series, and the Reports client has no review-event history source. The control plane's signed
  `pull_request_review` webhook attaches review observations only to a matching agent run; the PR-history API only
  returns created/closed/merged timestamps and there is no review-event history endpoint. `engineering-reports.md`
  explicitly keeps the metric unavailable until its
  evidence source exists. No backend semantics or feature issue were invented; the existing open issue search found
  no Reports review-latency tracking issue.
- The initial matrix correction is commit `5cd5512`; commit `385f7b6` records the exact API contract and launcher
  attempt. `git diff --check`, the five-column row self-check, and
  `python3 scripts/check_file_sizes.py` passed; the file-size checker reports the existing WARN/REVIEW files listed
  in its output. GitHub returned no combined status checks for this documentation-only commit; the latest full CI
  before it passed on code parent `39defea` in [run 47007670569](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47007670569).
- The sandboxed documented `./dev.sh` start ended with `managed control plane did not report the active release;
  dashboard was not opened: context deadline exceeded`. A follow-up `/healthz` request was refused. A retry with
  authorized local-network access is recorded below.

## Canonical launch recheck with loopback permission (2026-12-03)

- The documented `./dev.sh` launcher succeeded with authorized local-network access. Read-only checks returned
  `/healthz` `{"revision":"9abf0aca88517721ae843095da806e62e33e9cba","status":"ok"}` and dashboard root HTTP 200.
  `zenchron-engineering status` reported installed/latest revision `9abf0aca88517721ae843095da806e62e33e9cba` and
  the last persisted update state as idle; its status API was unavailable to the CLI. This is the existing older
  installation, not PR #577.
- No browser session was used and no authenticated route, settings write, or workflow write was verified in this
  recheck. Canonical browser verification of the reviewed branch remains incomplete.
- After the loopback permission issue was identified, the Reports Playwright case for disabled Live latency controls
  passed (1 test), and `dashboard-regression.spec.ts` passed all 4 tests for all ten routes in both modes, desktop/mobile
  overflow, navigation, mode isolation, and Settings history. Both use isolated control-plane/API fixtures. The first
  sandboxed E2E attempt failed to bind `127.0.0.1:4173` with `EPERM`; the same tests passed when rerun with the local
  network access required by the repository's E2E setup.
- No code changed since code head `39defea`; these tests exercise that code with the current documentation-only
  descendants. Full exact-head CI [run 47011647698](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47011647698)
  passed on `8be34794a9e9081877394d1ea72fc4cd87f26cfa`: Go, macOS, dashboard typecheck/build, full Playwright, and
  first-workflow browser checks. The code parent had also passed full CI in [run 47007670569](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47007670569).

## Approved Live capability contract recheck (2026-12-03)

- Backend Settings and Workflow Builder checks passed on the current code tree:
  `go test ./cmd/zenchron -run 'TestOrganizationSettings|TestWorkflow(CreatorCanSaveButOtherUserCannotAndRevisionSurvivesReload|CreateRollsBackWhenPersistenceFails|RejectsBrokenGraphAndUnknownFields|CreateStartsWithValidGraph)' -count=1`
  returned `ok .../cmd/zenchron 0.463s`; the race-enabled concurrent Settings revision test also passed:
  `go test -race ./cmd/zenchron -run 'TestOrganizationSettingsConcurrentUpdatesUseRevisionConflict' -count=1`
  returned `ok .../cmd/zenchron 1.361s`.
- Isolated browser/API journeys passed:

  ```sh
  npm run test:e2e -- e2e/system.spec.ts --grep 'Live organization profile saves confirmed revisions and preserves edits after failure'
  npm run test:e2e -- e2e/workflows-live.spec.ts --grep 'workflow graph can be edited and saved to the control plane|Live workflows can create the first workflow and report failed loads and saves'
  npm run test:e2e -- e2e/reports.spec.ts --grep 'Reports panel rows match the desktop mockup proportions'
  npm run test:e2e -- e2e/dashboard-regression.spec.ts
  ```

  Results were 1, 2, 1, and 4 passed respectively. These verify UI/API contracts against controlled responses and an
  isolated control plane, not authenticated writes to canonical Live. No application source changed in these
rechecks; at the time of that check PR #577 remained unmerged and the installed build remained
`9abf0aca88517721ae843095da806e62e33e9cba`.

## Reports reference tooltip regression (2026-12-03)

- The Reports reference shows the Jan 30 delivery tooltip. Added a screenshot assertion for the delivery chart panel
  after hovering the final fixture point; it checks the visual state containing `42` merged PRs/week and `13.6` hours
  cycle time. Captured and inspected `dashboard/e2e/reports-preview.spec.ts-snapshots/reports-delivery-jan-30-tooltip-darwin.png`.
- The pixel assertion runs on both platforms. The Darwin baseline and the Linux baseline rendered by CI are captured
  and visually inspected. Linux image provenance: run [47016255476](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47016255476)
  failed only because the new expected Linux snapshot was absent; the retained actual was inspected before being
  copied into the snapshot directory. The existing all-route screenshot suite also covers the Reports route on both
  macOS and Linux at desktop and mobile sizes. This adds one reference state to #594; reference-by-reference visual
  comparison remains incomplete.
- `npm run test:e2e -- e2e/reports-preview.spec.ts` passed all 4 tests, including the new screenshot assertion.
  `npm run typecheck`, `go vet ./...`, `gofmt -l $(git ls-files '*.go')`,
  `python3 scripts/check_file_sizes.py`, and `git diff --check` passed. The file-size check reports the repository's
  existing WARN/REVIEW files only. The test and matrix update are on PR #577; the Linux baseline has been captured
  from run `47016255476`. Exact-head CI [47017419904](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47017419904)
  passed on `6dd9937811c88290621eba21367deb77910333e7`: Go formatting/vet/tests/build and file-size validation,
  macOS checks, dashboard typecheck/build/full Playwright, and first-workflow browser checks.

## Reports Mock interaction sweep (2026-12-03)

- Re-ran `npm run test:e2e -- e2e/reports-preview.spec.ts`: all 4 tests passed. Coverage exercises the Insights
  selector, chart hover tooltips, all five scope selectors with Apply/Reset, latency percentile selection, responsive
  summary-table scrolling, disabled preview downloads, and the Jan 30 delivery-tooltip screenshot assertion.
- The Mock suite intercepts `/api/v1/**` and confirms there are no protected reads beyond session verification and no
  writes. This is isolated browser verification, not canonical Live integration evidence.
- The first sandboxed attempt could not bind `127.0.0.1:4173` (`EPERM`); the same focused test passed with the local
  network access required by the repository's Playwright server. No application code changed.
- This corrects the Reports Mock row above: chart and scope interactions covered by the focused suite are no longer
  listed as unaudited. Full visual comparison to every reference state and the remaining Live combinations/errors
  remain incomplete. Current branch head before this matrix-only update was `8e16d51`; CI run
  [47019301305](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47019301305) was still in progress.

## Reports Live fixture regression sweep (2026-12-03)

- Ran `npm run test:e2e -- e2e/reports.spec.ts e2e/report-summary-metrics.spec.ts e2e/reports-csv-export.spec.ts`:
  all 15 tests passed. Coverage includes API-backed scoped summaries, complete/truncated/failed provider histories,
  clear unavailable states, reported run cost, UI error/retry, and all four CSV downloads. CSV assertions cover
  formula-text neutralization, escaping, Unicode and numeric fields.
- These are Playwright browser tests with controlled API fixtures; they verify client integration contracts but are
  not authenticated calls to the canonical control plane or GitHub. Existing canonical read-only Reports checks are
  recorded above. No application source changed.

## Settings and route-boundary regression recheck (2026-12-03)

- `npm run test:e2e -- e2e/system.spec.ts e2e/integrations-preview.spec.ts` passed all 13 tests. This rechecks Live
  settings draft/reload/forward/mode-switch guards, supported save and API-failure draft retention, active rail
  keyboard navigation in Mock and isolated Live, runtime/provider states, Mock-only integration fixture behavior,
  and scrolled-route navigation back to Settings.
- `npm run test:e2e -- e2e/dashboard-regression.spec.ts` passed all 4 tests: all ten routes in both modes at desktop
  and mobile sizes, overflow, sidebar navigation, mode isolation/no writes, and Settings history navigation.
- Both commands use the repository's isolated local browser/control-plane fixtures. They do not prove canonical Live
  organization-settings persistence or post-deployment Settings behavior; the installed revision remains older than
  PR #577. No application source or Live data changed.

## Cross-dashboard browser regression sweep (2026-12-03)

- Workflow Builder and governed planning: `npm run test:e2e -- e2e/workflows.spec.ts e2e/workflows-live.spec.ts
  e2e/workflow-builder-plan.spec.ts` passed 7 tests; focused workflow authorization/persistence Go cases also passed.
- Agents: `npm run test:e2e -- e2e/z_agents.spec.ts e2e/agents-selection.spec.ts e2e/agents-performance.spec.ts
  e2e/agents-mobile-preview.spec.ts` passed 20 tests across preview-local actions, API-backed profile/persona
  persistence, draft retention, worker queue/run/evidence journeys, mode separation, and mobile summaries.
- Reviews and run evidence: `npm run test:e2e -- e2e/reviews-preview.spec.ts e2e/github-reviews.spec.ts
  e2e/z_run_evidence.spec.ts` passed 22 tests across Mock isolation, provider errors, selected PR targeting, review
  requests, exact-head merge contract, queue authorization/readiness, run cancellation, and desktop/mobile evidence.
- Projects and Product Workspace: `npm run test:e2e -- e2e/home.spec.ts e2e/keyboard-selection.spec.ts
  e2e/workspace-preview.spec.ts e2e/workspace.spec.ts e2e/repository-requests.spec.ts` passed 41 tests across Live
  inventory, Mock cache isolation, search/detail alignment, keyboard/pagination, loading/error states, product saves,
  archive/restore, governed decisions, repository requests, and mobile/long-content layout.
- Objectives, Planner and WorkGraph: `npm run test:e2e -- e2e/objectives-views.spec.ts e2e/orchestration.spec.ts`
  passed 37 tests across views/forms, deep links, loading/failure states, authorization gates, decision handling,
  report refresh, and one complete isolated governed execution journey.
- All browser suites above use isolated API/control-plane/worker fixtures. They are not canonical authenticated Live
  writes or provider/GitHub end-to-end verification. No application code or canonical data changed in these reruns.
- Full CI run [47021138696](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47021138696) passed on
  the preceding docs head `ba4a47d`, including Go, macOS, dashboard typecheck/build/full Playwright and first-workflow
  browser checks. Exact-head full CI [47024285985](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47024285985)
  passed on `d5d8a16`, including Go format/vet/tests/build/file-size checks, macOS, dashboard typecheck/build/full
  Playwright, and first-workflow browser checks.

## Authentication and shared-shell regression recheck (2026-12-03)

- `npm run test:e2e -- e2e/auth.spec.ts e2e/shell.spec.ts` passed all 13 tests. This covers protected-route gating,
  sign-in destination retention, session retry, companion grant create/revoke in the local fixture, sign-out failure
  and cache cleanup, shell layout at desktop/mobile sizes, and header search/menu navigation.
- Authentication state and pairing actions use isolated browser/API fixtures. No credential or grant was changed in
  the canonical installation. Cross-route screenshot and mode switching are covered separately above.
- `npm run test:e2e -- e2e/system-update.spec.ts` passed all 3 tests for local update-status reconnect/reload,
  Mock update-endpoint isolation, and the Live update-check proxy contract. The check used the isolated control plane;
  no update check was triggered on the canonical installation.
- PR #577 currently has six resolved/outdated review threads and no unresolved inline threads. No owner approval is
  recorded, so the PR remains open under the repository review policy.

## Agents reference comparison (2026-12-03)

- Viewed `mocks/agents-image-gen-4(2).png` alongside the deterministic Mock screenshot
  `dashboard/e2e/dashboard-regression.spec.ts-snapshots/dashboard-agents-mock-1672-darwin.png`. The metric row,
  profile list and selected detail, tabs, profile/performance cards, prompts, tool/governance panels, run history, and
  performance chart retain the same overall hierarchy. The reference is composed inside a monitor frame, so its
  app-screen inset and the 1672×941 browser viewport are not a calibrated pixel comparison. This verifies the Mock
  desktop structure only; Live and mobile visual states remain as scoped in the route matrix.

## Latest continuation status (2026-12-03)

- Exact-head full CI [47025756011](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47025756011)
  passed on `0864fd4`, including Go format/vet/tests/build/file-size checks, macOS, dashboard typecheck/build/full
  Playwright, and first-workflow browser checks.
- The canonical LaunchAgent was kickstarted without opening a browser. A read-only `/healthz` request returned
  `status: ok` at installed revision `9abf0aca88517721ae843095da806e62e33e9cba`. The branch remains undeployed;
  this does not verify its Live UI or persisted Settings behavior, and no data operation was submitted.

## Settings and Integrations reference comparison (2026-12-03)

- Viewed `mocks/inttegrations-image-gen-8.png` beside the deterministic 1672×941 Mock Integrations and Settings
  screenshots and the Live Settings screenshot. The reference combines its provider grid with Settings cards in one
  monitor-framed page; the approved application exposes `#integrations` and `#settings` as separate hash views of the
  same shared page. The Mock Integrations baseline preserves the provider grid, category controls,
  setting-card groupings, and the 10-record fixture count; the reference's badge says 12, so its sample count is not
  treated as a data requirement.
- The Mock Settings baseline preserves the Configuration rail and Organization Profile selection, with Policies and
  Permissions beside it, Budgets/Secrets/Controller below, and Notifications/Audit at the bottom. The Live fixture
  screenshot keeps that hierarchy while showing honest unavailable/read-only states instead of enabling unsupported
  writes. Its additional System Update panel is a separate documented feature. This is a structure/state comparison,
  not a pixel-calibrated comparison to the monitor crop; there is no Settings-specific mobile reference.
- Screenshots are deterministic Playwright route baselines using isolated fixtures, not a fresh authenticated
  canonical browser capture. The canonical Live installation remains at revision `9abf0aca`.

## Workflow Builder subview reference pass (2026-12-03)

- Viewed `workflow_tabs_overview.png` and the individual `workflow_runs.png`, `workflow_versions.png`,
  `workflow_schedules.png`, `workflow_permissions.png`, and `workflow_settings.png` references beside the rendered
  1672×941 Mock and isolated Live subview screenshots. Mock preserves the reference hierarchy for metrics/history,
  version comparison, schedule/calendar, permissions/protections, and general/settings cards. Live keeps the same
  structure while showing unavailable history, schedules, permissions, and unsupported settings honestly; it shows
  the current persisted revision only. The reference data is concept-only and is not treated as a Live contract.
- Added screenshot assertions for all five subtabs in both modes. `npm run test:e2e -- e2e/workflows.spec.ts
  e2e/workflows-live.spec.ts --grep 'local Workflow Builder mock preview uses|workflow graph can be edited and saved'`
  passed 2 tests on 2026-12-03. Screenshots are deterministic except the Live current-revision timestamp, which is
  narrowly masked using the row's rendered background. Darwin baselines were visually inspected; matching Linux
  baselines and mobile subview visuals remain pending CI and review. Live uses the isolated control-plane fixture,
  not the authenticated canonical installation.
- Also compared the Workflow phone in `image-gen-2(3).png` with the 390×844 Mock route and populated Live screenshots.
  The Mock phone shows the fixture's running objective, 78% progress, tasks, and approvals; Live shows the saved graph's
  stages as `Not run` and explicitly has no workflow-associated run. The two images retain the same phone hierarchy,
  and that mode-specific difference follows the Objective → Plan Approval → WorkGraph execution boundary. Existing
  mobile E2E asserts the Mock sample and Live no-run state; the screenshots were visually inspected this turn.

## Reconciliation continuation (2026-12-03)

- Reopened the Overview full-screen reference `overview-image-gen-1(4).png` and Objectives reference
  `objectives-image-gen-2(4).png` beside their Mock 1672×941 route baselines. Both preserve the intended page hierarchy
  and card/table structure. Overview's reference says “View Runs” while the current dashboard links to Objectives;
  a workflow-local run destination is not supported under the approved #578 execution contract, so no Live action was
  added. The Objectives reference is monitor-framed; no exact screen-crop calibration is claimed.
- Exact-head full CI [47035869951](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47035869951)
  passed on `3d35409fb79603c1dde86d312e3efdfac8eefb87`: Go format, vet, tests, build and file-size checks; macOS;
  dashboard typecheck, build, full Playwright suite, and first-workflow browser suite.
- The canonical launcher `./dev.sh` was retried. It exited with `managed control plane did not report the active
  release: context deadline exceeded`; `http://127.0.0.1:8080/healthz` returned connection refused (HTTP 000).
  The installed dashboard remains unavailable for current-branch authenticated verification. No browser write was
attempted. At the time of that note, the PR was still unmerged, and the 20 defect issues plus #573/#578 remained open
pending canonical checks.

## Canonical availability recheck (2026-12-03)

- The first `./dev.sh` attempt could not reach loopback in the restricted shell. Retrying with local-network access
  restored the existing canonical installation; `/healthz` returned HTTP 200, `status: ok`, revision
  `9abf0aca88517721ae843095da806e62e33e9cba`. `zenchron-engineering doctor` confirmed that the canonical entrypoint
  is valid and resolves to that release. This is the installed release, not PR #577's source head.
- The authenticated browser was not opened while the credential-safety confirmation is pending. No dashboard state
  or credentials were read or changed. Current-branch Live acceptance still requires review, deployment, and
  authenticated verification against the canonical installation.
- A fresh read-only `curl --max-time 3 -fsS http://127.0.0.1:8080/healthz` on this continuation failed immediately with
  connection refused. No authenticated browser action or dashboard write was attempted; canonical verification is
  currently blocked by service availability as well as the pending browser confirmation.
- The documented `./dev.sh` launcher was then run with local-network access and returned successfully. A fresh health
  check returned HTTP 200 at installed revision `9abf0aca88517721ae843095da806e62e33e9cba`. This restores the existing
  installation only; it is not PR #577, and authenticated browser verification remains pending.

## Populated Live Reports visual regression (2026-12-03)

- Added controlled-clock desktop and mobile full-page screenshot assertions to
  `report-summary-metrics.spec.ts` for two repositories with source-backed pull-request and Actions history. The Live
  layout keeps the Reports hierarchy while unsupported review latency, provider cost, and autonomous-completion data
  remain clearly unavailable. The 390×844 render stays within the viewport.
- `npm run test:e2e -- e2e/report-summary-metrics.spec.ts` passed both tests locally; the Darwin desktop/mobile
  captures and Linux CI desktop/mobile captures were visually inspected against `reports-image-gen-7(1).png` and the
  existing Reports route baseline. The first CI attempt [47048823902](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47048823902)
  failed only because the two Linux baselines did not yet exist; those reviewed captures are now added. Exact-head full
  CI [47050193182](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47050193182) passed on `d96cef7`,
  including the full dashboard Playwright suite. This adds one populated Live visual state; reference and interaction
  audits remain incomplete, so #594 stays open.

## Objectives tab keyboard navigation regression (#599, 2026-12-03)

- The Objective sections and Objective details tablists exposed tab roles and selected state but lacked roving focus
  and arrow/Home/End navigation. The browser regression failed before the fixes because the active tabs had no
  explicit `tabindex=0`.
- A shared `navigateTabList` function now keeps only the selected tab in the Tab sequence; Left/Right arrows move and
  activate neighboring tabs with wraparound, while Home/End select the first and last tab. It is used by the two
  Objectives tablists.
- `npm run test:e2e -- e2e/objectives-views.spec.ts --grep 'Objectives tabs support keyboard navigation in Mock and Live'`
  passed (1 test) against Mock and isolated Live browser fixtures. Full `objectives-views.spec.ts` passed all 18 tests,
  and the adjacent `orchestration.spec.ts` passed all 20 Planner/WorkGraph tests. Typecheck/build, vet, file-size, and
  diff checks passed.
- These checks verify the branch behavior, not authenticated canonical Live. Issue #599 remains open pending PR review,
  deployment, and post-deployment verification; the wider Objectives interaction audit remains incomplete. The
  expanded change still needs exact-head CI.

## Agents mobile tab keyboard navigation regression (#600, 2026-12-03)

- The mobile Agents/Reviews/Evidence tablist had no roving tab stop or arrow/Home/End navigation. Its regression failed
  before the fix because the active Agents tab had no explicit `tabindex=0`.
- `AgentsMobileSummary.tsx` now uses the shared `navigateTabList` function for the three sections.
- `npm run test:e2e -- e2e/agents-mobile-preview.spec.ts --grep 'Agents mobile section tabs support keyboard navigation in Mock and Live'`
  passed (1 test); the full `agents-mobile-preview.spec.ts` passed all 4 tests at 390×844. Typecheck, build,
  file-size, and diff checks passed.
- Mock generated no protected API reads. The isolated Live fixture read the Agents API plus observed shared-shell
  sources for update status, personas, agent runs, workers, projects, and objectives; no writes occurred. Issue #600
  remains open pending PR review, exact-head CI, and canonical post-deployment verification.

## Workflow Builder tablist keyboard navigation regression (#601, 2026-12-03)

- Reproduced missing `tabindex=0` on the selected Run Preview tab in the Mock browser test before the fix. The component inspector and Runs detail tablists had the same pointer-only behavior; the Run Preview heading was incorrectly inside its tablist.
- The shared `navigateTabList` helper now skips disabled tabs. Component settings, Run Preview, and Runs detail tabs use one enabled tab stop with ArrowLeft/ArrowRight/Home/End navigation. The Run Preview heading is outside its tab controls. Live-only unavailable tabs remain disabled and have `tabindex=-1`.
- `npm run test:e2e -- e2e/workflow-tabs.spec.ts e2e/workflows-live.spec.ts --grep 'Mock Workflow Builder tablists support keyboard navigation|workflow graph can be edited and saved to the control plane'` passed (2 tests). The full Workflow Builder specs passed (6 tests); `objectives-views.spec.ts` plus `agents-mobile-preview.spec.ts` passed (22 tests) after extending the shared helper.
- Local typecheck, dashboard build, Go vet, gofmt, file-size check, and diff check passed. The file-size checker reports existing WARN/REVIEW files; `workflows.css` remains cohesive in its existing 719-line review band.
- Exact-head full CI [47059198600](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47059198600) passed on `d4087a2`. Browser tests used Mock or isolated Live fixtures and submitted no canonical Live operation. Keep #601 open pending PR review, deployment, and post-deployment verification.

## Reference inventory and current verification availability (2026-12-03)

- Recursively enumerated `mocks/` and compared its raster image filenames with the Reference catalog. All 16 images have
  a catalog row. This verifies image-to-page mapping, not completion of the visual comparisons; route rows remain
  `INCOMPLETE` where exact crops, states, or interactions have not been checked.
- The status correction and reference inventory are committed in `99c89563` and `26b04e3`; exact-head CI
  [47063133393](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47063133393) completed successfully.
  At the time of this reference-inventory note, PR #577 remained open and unmerged; the canonical installation was
  still on older revision `9abf0aca`.
- A fresh read-only `/healthz` request to `127.0.0.1:8080` returned connection refused, and the browser inventory
  reported `The browser access host is unavailable`. No fresh authenticated browser verification or operation was
  performed; canonical Live acceptance remains outstanding.

## Canonical route and Settings recheck (2026-12-04)

- The documented `./dev.sh` launcher returned successfully. `/healthz` returned HTTP 200 with revision
  `b47258d52ec355ee37b6df903a4de1112721d0f1`, matching current `main`. An authenticated Chrome session opened
  `?mode=live` and mounted all ten supported routes: Overview, Objectives, Workflow Builder, Agents, Product
  Workspace, Reviews, Projects, Integrations, Reports, and Settings. This was a route-mount/read-only sweep, not a
  control-by-control or settled-network audit. Reviews and Reports showed in-progress GitHub history states during
  capture.
- On canonical Live `#settings`, organization identity/default fields were disabled because no organization/access
  policy is configured. Policies and role enforcement, budget tracking, secret management, notifications, and audit
  history were accurately unavailable; runtime/controller facts were read-only. Policies, Permissions, and
  Notification Rules selections visibly moved the active rail state; selecting Notification Rules scrolled to its
  card while preserving the selection, and a later page scroll left Notification Rules highlighted. No Settings,
  pairing, update, or workflow write was submitted. This satisfies
  the deployed Settings-rail acceptance for [#572](https://github.com/bogdaniel/zenchron-engineering-os/issues/572),
  now closed after the focused E2E rerun below.
- On the current branch at `127.0.0.1:4173/?mode=live#settings`, backed by the canonical control plane, clicking
  Policies moved the highlight from Organization Profile. Scrolling the page down and back up kept Policies selected;
  the route stayed `#settings`, and no form or operation was submitted. This directly confirms the branch rail state
  with actual Live data, complementing the canonical-installed check above.
- On the current branch at `127.0.0.1:4173/?mode=live#reports`, actual provider spend loaded as `$1.59` for 17
  runs. Pull-request and Actions history moved from loading to explicit unavailable states; Overview showed the same
  history limitation, and its Code Review diff was still loading at capture. No writes or downloads were triggered.
  This confirms honest Live error-state presentation, but the canonical GitHub-provider failure and the outstanding
  Code Review request still need endpoint-level investigation before those paths can be marked verified.
- `cd dashboard && npm run test:e2e -- e2e/settings-navigation-guards.spec.ts e2e/dashboard-regression.spec.ts e2e/mode-host-boundary.spec.ts`
  passed 13 tests, including all ten routes in Mock and isolated Live at desktop/mobile sizes, Mock's protected-endpoint
  boundary, route/mode preservation, and Settings draft/save guards. The focused active-rail rerun
  `cd dashboard && npm run test:e2e -- e2e/integrations-preview.spec.ts e2e/system.spec.ts --grep 'marks its navigation active|Settings section rail supports keyboard navigation'`
  passed 2 tests for Mock and isolated Live, including keyboard navigation and selected-state semantics.
- GitHub state was rechecked: PR #577 is merged; #572 is closed as completed; #578 is closed after its 2026-12-03
  canonical save/reload check; #573 remains open pending operator configuration and authorized profile persistence;
  #594 remains open for the broader visual/reference audit. The Mock/Live test runs use isolated fixtures and do not
  represent canonical Live writes.
- Visual coverage remains partial. All 16 raster references in `mocks/` were opened and mapped to the existing
  catalog. The canonical Settings desktop screenshot was compared structurally with
  `mocks/inttegrations-image-gen-8.png`; the shared Settings hierarchy and active rail are present. Exact pixel
  calibration, all references at matching viewports, mobile Settings, and additional loading/error/overflow states
  remain `INCOMPLETE`. The authenticated route sweep did not capture or inspect screenshots for every route.

## Canonical Overview approval consistency (2026-12-04)

- On the authenticated canonical Live Overview at installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1`,
  Action Required showed one real pending plan approval for `Bootstrap & Create a shopping cart in php 8`, revision 1,
  while the Plan Approvals card said “Approval data unavailable” and “Approval gates are not connected yet.” No
  operation was submitted. Following the Action Required link opened the same objective's Plan tab at revision 1 and
  displayed the plan-approval action; the approval action was not activated. Browser Back returned to Live Overview
  and Forward restored the same objective, Plan tab, revision 1, and Live mode. The installed source at
  `b47258d52ec355ee37b6df903a4de1112721d0f1:dashboard/src/overviewView.tsx` hard-codes an empty approval list and
  the unavailable note.
- The reconciliation branch derives the Plan Approvals card from the same Action Required query. Its
  `overview-live.spec.ts` regression provides a plan approval and a separate decision, checks that only the approval
  appears with its exact revision link, and checks one API read. This test passed in full exact-head CI
  [47311881575](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47311881575) on `adff214`.
- Authenticated branch Live at `127.0.0.1:4173/?mode=live#overview` then loaded the same canonical pending approval:
  Action Required and Plan Approvals showed `Bootstrap & Create a shopping cart in php 8`, revision 1, Pending, and
  both links targeted the same Objective Plan revision. The desktop screenshot was visually inspected; no approval
  or other domain operation was submitted. This verifies the branch projection with actual Live data, not the
  installed dashboard's deployed code.
- The installed/canonical inconsistency remains until the branch fix is deployed; keep #594 open and do not claim
  installed-dashboard parity for this card.


## Projects regressions after PR #577 merge (2026-12-04)

- GitHub confirms PR #577 is merged. The canonical launcher status reports running/latest revision `b47258d52ec355ee37b6df903a4de1112721d0f1`, matching `main`. However, `curl http://127.0.0.1:8080/healthz` returned connection refused after the documented launcher completed, so the authenticated Live Projects acceptance could not be rechecked in this session.
- `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects search keeps checkout details aligned and explains no matches|Projects Mock remains empty without Live inventory requests|Projects loading and failure states explain why details are empty'` passed all 3 tests. These use controlled Playwright API fixtures, not the canonical Live backend.
- Issues [#574](https://github.com/bogdaniel/zenchron-engineering-os/issues/574) and [#575](https://github.com/bogdaniel/zenchron-engineering-os/issues/575) remain open pending authenticated canonical verification; no Live mutation was attempted.


## Agents long-description regression after PR #577 merge (2026-12-04)

- GitHub confirms PR #577 is merged. The canonical launcher reports revision `b47258d52ec355ee37b6df903a4de1112721d0f1`, matching `main`, but `/healthz` returned connection refused, preventing authenticated Live verification.
- `cd dashboard && npm run test:e2e -- e2e/z_agents.spec.ts --grep 'Agents populated desktop layout matches the reference panel geometry'` passed (1 test). Its long-description profile assertions check status/action clipping at 1672×941 and 390×844, page overflow, and desktop/mobile screenshot baselines. This run uses isolated API fixtures.
- Issue [#576](https://github.com/bogdaniel/zenchron-engineering-os/issues/576) remains open pending canonical authenticated verification. No profile mutation was submitted.


## Projects Live-to-Mock cache boundary rerun (2026-12-04)

- `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects does not show cached Live inventory after switching to Mock'` passed (1 test). The canary checkout and worker disappear after switching to Mock, and neither Projects nor Agent Runs receives another request. This uses isolated API fixtures, not the canonical authenticated browser.
- Issue [#595](https://github.com/bogdaniel/zenchron-engineering-os/issues/595) remains open pending canonical post-merge verification; no Live mutation was attempted.


## Mock health-polling boundary rerun (2026-12-04)

- `cd dashboard && npm run test:e2e -- e2e/mode-host-boundary.spec.ts --grep 'local Mock mode requests no Live endpoints beyond session verification'` passed (1 test) on current `main`. With a controlled clock, Mock issued no Live endpoint requests beyond session verification, Live health appeared after switching to Live, and advancing five seconds after returning to Mock produced no additional health poll.
- The test uses isolated browser/API fixtures. Canonical network verification remains unavailable because the local authenticated service refuses connections; issue [#596](https://github.com/bogdaniel/zenchron-engineering-os/issues/596) remains open.


## Mock Integrations category-count regression rerun (2026-12-04)

- `cd dashboard && npm run test:e2e -- e2e/integrations-preview.spec.ts --grep 'local Integrations mock filters and updates its fixture without provider writes'` passed (1 test) on current `main`. It checks fixture-derived category counts, the count update after adding a local preview provider, and absence of provider write calls.
- The test uses Mock fixtures, not the canonical Live backend. Issue [#597](https://github.com/bogdaniel/zenchron-engineering-os/issues/597) remains open pending canonical verification; no provider operation was submitted.


## Mock Product Workspace Knowledge regression rerun (2026-12-04)

- `cd dashboard && npm run test:e2e -- e2e/workspace-preview.spec.ts --grep 'local Product Workspace mock matches the supplied overview without protected API traffic'` passed (1 test) on current `main`. It verifies the Knowledge tab selection, explicit unavailable-fixture note, absence of the no-op View All action, no protected API traffic, and desktop/mobile screenshot states.
- This uses Mock fixtures, not the canonical Live service. Issue [#598](https://github.com/bogdaniel/zenchron-engineering-os/issues/598) remains open pending canonical post-merge verification; no Live write was submitted.

## Shared tab keyboard regression rerun (2026-12-04)

- Focused current-main Playwright command: `cd dashboard && npm run test:e2e -- e2e/objectives-views.spec.ts e2e/agents-mobile-preview.spec.ts e2e/workflow-tabs.spec.ts e2e/workflows-live.spec.ts --grep 'Objectives tabs support keyboard navigation in Mock and Live|Agents mobile section tabs support keyboard navigation in Mock and Live|Mock Workflow Builder tablists support keyboard navigation|workflow graph can be edited and saved to the control plane'` passed all 4 tests.
- Coverage exercised Objective tablists in Mock and isolated Live, Agents mobile tabs in Mock and isolated Live, all three Mock Workflow Builder tablists, and the isolated Live workflow editor's unavailable tabs and save path. These are fixture-backed browser tests, not canonical Live verification; no canonical write occurred.
- Issues [#599](https://github.com/bogdaniel/zenchron-engineering-os/issues/599), [#600](https://github.com/bogdaniel/zenchron-engineering-os/issues/600), and [#601](https://github.com/bogdaniel/zenchron-engineering-os/issues/601) remain open pending canonical post-merge verification.


## Canonical reconciliation follow-up (2026-12-04)

- The authenticated canonical installation is serving `b47258d52ec355ee37b6df903a4de1112721d0f1`, matching `main`. The local launcher/doctor and `/healthz` returned healthy during this follow-up; this supersedes the earlier connection-refused notes above.
- Canonical Live Integrations → More integration categories → Other showed the accessible status “No integrations are available in this category.” Canonical Mock preview add/discard updated its local count 10 → 11 → 10. Switching to Live showed actual service records and no preview-only provider. No Live write was submitted. Issue [#579](https://github.com/bogdaniel/zenchron-engineering-os/issues/579) was closed after this acceptance evidence was verified and posted to the issue.
- Canonical Projects search, no-match, clear, row selection, and Live → Mock empty-state behavior were observed. Issues [#574](https://github.com/bogdaniel/zenchron-engineering-os/issues/574), [#575](https://github.com/bogdaniel/zenchron-engineering-os/issues/575), and [#595](https://github.com/bogdaniel/zenchron-engineering-os/issues/595) are closed with verification evidence.
- Canonical Live Product Workspace showed unclipped short roadmap markers with accessible status/date/progress labels and readable five-row Delivery Metrics. Focused Playwright passed the short-bar regression and desktop/mobile metrics checks (3 tests); issues [#580](https://github.com/bogdaniel/zenchron-engineering-os/issues/580) and [#581](https://github.com/bogdaniel/zenchron-engineering-os/issues/581) are closed.
- Canonical top-level navigation from scrolled Live Integrations returned Settings to its top; issue [#592](https://github.com/bogdaniel/zenchron-engineering-os/issues/592) is closed.
- Canonical Live Notifications shows “Notifications are not available in this workspace.” Focused Mock/Live menu checks passed (2 tests); issue [#584](https://github.com/bogdaniel/zenchron-engineering-os/issues/584) is closed.
- Canonical Agents long-description layout was inspected; status and action labels remained visible. The page-specific Agents heading was also exposed as level 1 in the authenticated Live accessibility tree. Issues [#303](https://github.com/bogdaniel/zenchron-engineering-os/issues/303) and [#576](https://github.com/bogdaniel/zenchron-engineering-os/issues/576) are closed with canonical evidence.
- Canonical Mock Workspace Knowledge and Integrations preview states were inspected. Issues [#597](https://github.com/bogdaniel/zenchron-engineering-os/issues/597) and [#598](https://github.com/bogdaniel/zenchron-engineering-os/issues/598) are closed with evidence. Shared-tab keyboard regression issues [#599](https://github.com/bogdaniel/zenchron-engineering-os/issues/599), [#600](https://github.com/bogdaniel/zenchron-engineering-os/issues/600), and [#601](https://github.com/bogdaniel/zenchron-engineering-os/issues/601) are closed after focused fixture-backed E2E checks; canonical keyboard coverage was not claimed.
- Canonical Live Roles, Budget Usage, and Secrets dialogs exposed the named “Close dialog” control; Escape or Close dismissed them and restored focus to the opener. Focused `system.spec.ts` passed the same accessibility/no-write contract against isolated fixtures. Issue [#582](https://github.com/bogdaniel/zenchron-engineering-os/issues/582) was closed with this evidence.
- Canonical Live sign-out was exercised from Reports. The sign-in screen appeared with `/?mode=live#reports` as its OAuth return destination, and Continue with GitHub restored the authenticated Reports route. DevTools then recorded `/api/v1/system/update` returning 401 immediately and twice more over about 90 seconds while signed out on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1`. The branch now gates this query on a successful authenticated session and clears it on logout or session-check failure; all 15 auth Playwright tests pass with intercepted APIs. The installed build has not received the fix; #585 remains open for post-deployment verification.
- To verify the deployed #583 shell recovery, a second authenticated Live tab opened Overview while Settings stayed open. Signing out from Settings invalidated the shared session; Overview transitioned to the sign-in screen with `/?mode=live#overview` preserved, and GitHub sign-in restored Overview. This is canonical cross-tab session recovery evidence, but it does not isolate whether the queue 401 or focus revalidation triggered the transition and does not verify polling cessation; #583 remains open.
- The full `dashboard/e2e/auth.spec.ts` passed 15 tests against intercepted APIs after the updater gate change, covering pending and failed session checks and sign-out. This is simulated API verification; the installed Live build still exhibits the post-logout updater request described above.
- The Projects empty-state E2E now asserts that the empty result explains how to start a local worker with `ZENCHRON_PROJECTS_ROOT`.
- This follow-up updates only the scoped checks above; the full reference inventory, Settings admin-persistence decision (#573), and remaining route/action audit are still incomplete.

## Open dashboard issue search (2026-12-04)

A GitHub search for open issues matching `dashboard` confirmed the first four items still need continued reconciliation; they were not closed based on older PR or fixture evidence. A direct review of the related open local-auth and companion issue #468 found partial implementation but a remaining canonical onboarding check:

- [#573](https://github.com/bogdaniel/zenchron-engineering-os/issues/573): authorized canonical organization Settings save/reload is blocked until the documented operator-managed organization/access configuration exists.
- [#594](https://github.com/bogdaniel/zenchron-engineering-os/issues/594): reference-by-reference screenshots and additional stable states remain unaudited.
- [#585](https://github.com/bogdaniel/zenchron-engineering-os/issues/585): canonical sign-out returned to the sign-in screen with the Live Reports destination preserved, and GitHub sign-in restored the route. The new isolated regression holds an Action Required response across sign-out, confirms its protected content does not reappear, and uses a controlled ten-second interval to confirm polling stays stopped; it passed with the existing Action Required 401 regression (2 passed). Canonical protected-cache clearing and polling remain unverified; the issue stays open.
- [#583](https://github.com/bogdaniel/zenchron-engineering-os/issues/583): the canonical cross-tab session invalidation check now showed Overview leave the signed-in shell and preserve its Live return route. It did not isolate Action Required's 401 as the trigger or observe polling cessation; the issue remains open.
- [#468](https://github.com/bogdaniel/zenchron-engineering-os/issues/468): local onboarding and pairing have explicit source/documentation paths and an isolated UI check, but the canonical unconfigured OAuth-to-pairing journey remains unverified.

Canonical checks completed after the initial search snapshot and closed #303, #580, #581, #582, #584, and #592. Their acceptance evidence is recorded above and posted to each issue. This supersedes their earlier open statuses in the search snapshot.

This issue search is a tracking snapshot, not verification of the listed fixes. The full dashboard initiative remains incomplete.

## Canonical browser availability recheck (2026-12-04)

- `zenchron-engineering doctor` confirmed the canonical entrypoint resolves to active revision `b47258d52ec355ee37b6df903a4de1112721d0f1`. The documented `./dev.sh` start returned successfully, and an authorized local `/healthz` request returned HTTP 200 at that revision.
- At this point in the recheck the computer-use browser inventory reported `The browser access host is unavailable`, and selecting the running Chrome app failed with `cgWindowNotFound`. A later native Chrome app connection succeeded; the authenticated Live route sweep below supersedes this temporary browser-bridge blocker.
- No settings, sign-out, companion-pairing, or update operation was submitted. Issues #573, #583, #585, and #594 remain open; the remaining visual/reference and interaction audit is incomplete.

## Workflow Settings lower-scroll screenshots (2026-12-04)

- Added desktop screenshot assertions after scrolling the lower `Execution & Recovery` card into view in both Mock and isolated Live. This covers the portion of `workflow_settings.png` that the Live identity/description fields move below the initial viewport.
- Inspected the new Darwin baselines beside the reference. Mock keeps the limits/recovery fields beside Connected Services and Notifications & Lifecycle. Live keeps the same card arrangement and presents unsupported limits/services as unavailable without fabricated values.
- `cd dashboard && npm run test:e2e -- e2e/workflows.spec.ts e2e/workflows-live.spec.ts --grep 'local Workflow Builder mock preview uses its fixture without API reads or writes|workflow graph can be edited and saved to the control plane'` passed 2 tests against a local Mock fixture and isolated control plane. Darwin snapshots were visually inspected; Linux captures from failed CI run [47230087513](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47230087513) were inspected and added as platform baselines. These screenshots do not certify canonical authenticated Live layout.

## Workflow Schedules and Versions reference comparison (2026-12-04)

- Compared `mocks/workflow_schedules.png` with `workflow-schedules-mock-desktop-darwin.png` at 1672×941. The four-trigger list, selected trigger, seven-day execution calendar, schedule fields, and Save action occupy the same hierarchy. The Mock E2E checks the trigger toggle and verifies that New Schedule, This week, and Save explicitly report preview-only with no workflow changes saved; the focused rerun passed 1 test with no workflow API requests.
- Compared `mocks/workflow_versions.png` with `workflow-versions-mock-desktop-darwin.png` at 1672×941. Both show version history at left, baseline/current-draft graphs at right, a three-item change summary, and restore/publish actions. The Mock preview labels the definition illustrative; E2E asserts that Publish Draft, Restore Draft, and Publish v2.4.0 each state that no workflow changes were saved. The focused Mock test passed 1 test.
- These references and deterministic Mock captures share the review viewport and were visually inspected side by side. This is a structural and state comparison; no pixel-diff acceptance threshold was added. Live schedules and historical workflow versions remain explicitly unavailable/disabled where no persisted backend records or operations exist. Exact-head full CI [47247461570](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47247461570) passed all 238 dashboard Playwright tests on `a272927`.

## Reports reference comparison and exact-head CI recheck (2026-12-04)

- Viewed `mocks/reports-image-gen-7(1).png` beside the deterministic 1672×941 Mock route baseline and populated Live desktop baseline. The seven KPI cards, delivery and outcomes charts, secondary charts, scoped summary tables, downloads, and narrative panel retain the reference hierarchy. The reference is monitor-framed; this is a structural comparison, not calibrated pixel matching. Live retains source-backed delivery and outcome values while unavailable provider metrics are labeled unavailable. Mock remains illustrative and fixture-only.
- Focused browser checks passed: `npm run test:e2e -- e2e/reports.spec.ts --grep 'Reports panel rows match the desktop mockup proportions|Reports explains complete provider histories with no chart events'` (2 passed) and `npm run test:e2e -- e2e/reports-preview.spec.ts --grep 'local Reports mock Insights selector filters and restores its fixture summaries'` (1 passed). These use the local Playwright server with test fixtures; they are not canonical Live integration checks.
- Exact-head PR #617 CI run [47234685233](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47234685233) passed Go, macOS, dashboard typecheck/build, all 235 Playwright tests, and the first-workflow browser test. This applies to `878b95f`, not the later documentation-only head.
- Compared the Agents phone in `image-gen-2(3).png` with the 390×844 Mock and isolated Live route baselines. Mock matches the reference's profile/review/evidence summary, run list, review card, evidence card, quick actions and bottom navigation. Live preserves the hierarchy with zero recorded runs/reviews and explicit unavailable evidence; this is the expected provider-data difference. Phone framing is illustrative and not viewport-calibrated. Screenshots are fixture-backed, not canonical Live captures.
- The documentation-only follow-up commits `9d85214` and `b737b7b` were pushed to PR #617. Exact-head PR CI run [47238523429](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47238523429) completed successfully for `b737b7b`, with the Go, macOS, and dashboard jobs all green. This supersedes the earlier pending status for the documentation follow-up.
- Overall route/reference/control audit remains `INCOMPLETE`; no page status is upgraded by this scoped Reports comparison.

## Canonical authenticated Live route sweep (2026-12-04)

- Using the existing authenticated Chrome profile against `http://127.0.0.1:8080/?mode=live`, directly opened Overview, Objectives, Workflows, Agents, Projects, Product Workspace, Reviews, Integrations, Reports, and Settings. Each displayed the Live mode selection and its route content; the page was restored to Settings afterward. The `#login` route displayed the intended sign-in page and was not treated as an authenticated dashboard route.
- Repeated the same ten-route navigation with `?mode=mock`: each route displayed the Mock mode selection and sample content (including the Alex sample identity, Nova Platform workspace, mock PR queue, and sample agent profiles). Switching back to `?mode=live#settings` restored the authenticated `bogdaniel` profile and persisted/runtime values. This confirms visible route/mode separation only; no Mock form action or Live operation was submitted.
- Observed real persisted/runtime data on the installation, including 13 objectives, 18 agent profiles, 52 worker checkouts, one online worker with both coding CLIs ready, four product records, and completed WorkGraph history. These are rendered Live values, not fixture-backed screenshots. The route sweep confirms reachability and visible state only; it does not certify every control or operation on each route.
- Some provider-backed pages displayed honest loading or unavailable states during this visit. In particular, Reviews showed `Syncing… Loading GitHub items…`, while Reports and Overview showed GitHub history loading states. Settings displayed the current control-plane capability boundary, with unsupported settings controls disabled and explanatory text. No write, sign-out, pairing, revocation, or update operation was submitted.
- In Settings, the Policies rail selection was visibly active after selection and remained selected after scrolling away and back. Manage Roles, View Usage, and Manage Secrets opened explanatory dialogs describing capabilities that are not implemented; closing each returned focus to its action. This read-only interaction evidence does not verify administrator settings persistence: organization settings are unavailable because no administrator access policy is configured, so #573 remains open.
- Rechecked the canonical Live Settings rail in authenticated Chrome: selecting Controller Configuration scrolled the cards into view and highlighted that rail item; manually scrolling farther down left the selection highlighted. The URL stayed at `#settings`; no settings action was submitted.
- Re-ran the focused Settings route/save guard suite on 2026-12-04: `npm run test:e2e -- e2e/settings-navigation-guards.spec.ts e2e/system.spec.ts --grep 'Settings draft|pending profile save|failed profile save|browser history cannot leave Settings|Settings mode|Settings selected|settings and integrations routes|organization profile'` passed 10 tests against isolated APIs. This verifies draft retention, navigation and browser-history guards, duplicate-save protection while pending, failed-save retry state, and mode separation; it is not canonical persistence evidence. Canonical organization save/reload remains blocked by the missing administrator access policy (#573).
- The Live installation reported revision `b47258d52ec355ee37b6df903a4de1112721d0f1`, matching `/healthz`. It also displayed a prior update-verification failure caused by DNS resolution failure for `api.github.com`; no update retry was submitted.
- Full authenticated interaction coverage, canonical settings persistence, and remaining reference-specific comparisons are still `INCOMPLETE`. This sweep does not upgrade route rows to `PASS`.

- Exact-head CI for source head `b1f2073dfbfc6553769bda4f70651396b2121365` passed all three jobs in [run 47257056848](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47257056848): Go (format, vet, tests, build, file-size check), macOS, and dashboard (typecheck, build, full Playwright suite, and first-workflow browser test). This CI predates this documentation-only follow-up.

## Live Overview pending plan approvals reconciliation (2026-12-04)

- Authenticated canonical Live showed one real pending plan approval in Action Required while the adjacent Plan Approvals
  card said approval data was unavailable. The control-plane `GET /api/v1/action-required` contract already returns
  typed `plan_approval` records with objective ID/title and revision, so the inconsistency was in the Overview projection.
- Live Overview now shares the Action Required query, lists only current plan approval items, and links each item to its
  exact Objective plan revision. Loading, no-pending-approval, and API-error states are explicit. The card does not infer
  approved history. Mock remains fixture-only because the shared Live query is disabled in preview mode. The shared
  query retains the existing five-second refresh and 401 session invalidation.
- `npm run test:e2e -- e2e/overview-live.spec.ts` passed 10 tests, including pending-item projection, exact deep link,
  a deterministic delayed response, loading/error/empty states, desktop/mobile layout, and no-write assertions. The Mock
  isolation check also passed with `npm run test:e2e -- e2e/overview.spec.ts --grep 'design preview renders'`;
  the focused Action Required 401 regression passed. Darwin screenshots
  for the pending row and empty state were inspected and updated. Exact-head CI run [47243763238](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47243763238)
  passed Go and macOS but its dashboard job reported 235 passed and three screenshot failures. The retained Linux
  renders were inspected: the pending-row state needed a new baseline, and the empty-state copy changed in both the
  populated Overview screenshot and the all-route Overview screenshot. Linux baselines were updated from those CI
  renders; the Darwin all-route Overview baseline was updated from its inspected local render. The focused pending-row
  and all-route browser cases then passed locally (2 passed). Exact-head CI run
  [47245380638](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47245380638) passed on `4f5d89b`,
  including all 238 dashboard Playwright tests and the first-workflow browser check.
- Canonical evidence is pre-fix only; the installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` has not received
  this branch change. No approval or other Live operation was submitted; post-deployment verification remains pending.

## Canonical Live Settings capability recheck (2026-12-04)

- Reopened the authenticated canonical dashboard in Live mode on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1`.
  Settings loaded organization fields as unavailable and disabled, with an explicit explanation that organization identity
  and defaults are not configured. Policy mutation, secrets, notification rules, audit history, and controller limits were
  also disabled or described as unavailable; no mock values appeared in these sections.
- The Policies settings navigation control and System Update state were present. The update service reported the installed
  and latest trusted revisions as `b47258d52ec3`, with a prior trusted-main lookup failure because `api.github.com` could
  not resolve. No save, policy change, pairing, revocation, or update operation was submitted.
- This read-only check supports the existing capability-boundary notes and does not verify settings write persistence or
  certify every Settings interaction. Issue [#573](https://github.com/bogdaniel/zenchron-engineering-os/issues/573) remains
  open; the Settings and full dashboard inventory rows remain `INCOMPLETE` where persistence or interaction evidence is absent.
- Exact-head PR #617 CI run [47262299499](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47262299499)
  passed on `eace3ae21e8aebb8af8a7a4bcc5310e5b6cb7124`: Go, macOS, dashboard typecheck/build, the complete Playwright
  suite, and the first-workflow browser check. This validates the current implementation but does not replace canonical
  post-deployment checks or complete the inventory's remaining `INCOMPLETE` rows.

## Mobile WorkGraph reference comparison (2026-12-04)

- Opened `mocks/image-gen-2(3).png` beside the current 390×844 Objective Plan WorkGraph capture. The reference's center
  phone shows an Objective detail with Overview/Runs/Tasks/Approvals tabs and Workflows selected in the bottom bar. The
  current app opens the graph under Objectives → Plan and shows persisted graph status, decisions, units and messages;
  its bottom bar marks Home. The separate `#workflows` route is the Workflow Builder and is not the matching screen.
- The mobile WorkGraph state is captured at 390×844 in Darwin and Linux baselines:
  `objective-workgraph-live-mobile-{darwin,linux}.png` and `objective-workgraph-mock-mobile-{darwin,linux}.png` under
  `dashboard/e2e/orchestration.spec.ts-snapshots/`. The focused `orchestration.spec.ts` run passed both relevant tests
  (2 passed). These use isolated APIs, not canonical Live evidence, and lock the current Objective Plan rendering in each
  mode.
- Exact-head PR #617 run [47266512779](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47266512779)
  passed Go, macOS, dashboard typecheck and build, but Playwright failed because Linux baselines were absent for these
  two screenshots. I inspected both retained Linux captures: Mock and Live align at the WorkGraph scroll position, and
  Mock still shows its fixture state with operations disabled. The Linux baselines were added, and exact-head CI
  [47269338676](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47269338676) passed full Playwright
  and the first-workflow browser test on the current documentation head.
- `docs/features/objective-orchestration.md` specifies WorkGraph inside the Objective Plan view but does not define the
  reference's mobile tabs or selected bottom-navigation item. Issue [#618](https://github.com/bogdaniel/zenchron-engineering-os/issues/618)
  records the two product options and the required accessibility, routing, mode-isolation and visual regression checks.
  Keep the mobile WorkGraph visual reconciliation `BLOCKED` until that decision is recorded; do not infer new Live
  operations from the concept image.

## Canonical Live workflow validation (2026-12-04)

- In authenticated Chrome on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1`, opened the persisted
  `E2E executable flow` at v4 in Live `#workflows` and clicked Validate. The page reported “Executable workflow
  configuration validated · saved identity v4.” Run and Publish were disabled with their control-plane explanations.
  No save, run, publish, or other data mutation was submitted.
- Switched Live → Mock → Live on the same route. The URL preserved `#workflows`, Mock showed its separate PR Review &
  Release Orchestration fixture and labelled simulated run preview, and returning to Live restored the persisted v4
  workflow with Run/Publish disabled. I did not activate any Mock operation; the no-write API assertion remains covered
  by the isolated route regression suite.
- This verifies the actual installed browser journey and its returned validation state, but not every Workflow Builder
  control or the approved branch implementation. Canonical mutation journeys and the full interaction inventory remain
  incomplete.

## Canonical Live Reports filter recheck (2026-12-04)

- The documented `./dev.sh` launcher restored the canonical installation; `/healthz` returned healthy at installed
  revision `b47258d52ec355ee37b6df903a4de1112721d0f1`. Authenticated Chrome on Live `#reports` showed actual provider
  history unavailable states and reported agent spend of `$1.59` across 17 runs.
- Selecting Sandbox and applying the filter changed the actual Live summary to 21 runs, 6 objectives, and `$0.97`
  spend across 10 runs. GitHub history-dependent metrics remained in explicit waiting/unavailable states. Reset restored
  All Products, 37 runs, 13 objectives, and `$1.59` across 17 runs. No write operation was submitted.
- Last 90 Days changed the work-outcome period label and provider-spend chart buckets; Reset returned to Last 30 Days.
  Selecting the signed-in Bogdan Olteanu team and applying it changed objectives from 13 to 4; Reset restored 13.
  Selecting repository `aegis-codex` produced explicit empty states for PRs, Actions runs, and provider costs, with
  zero recorded runs and a “No pull-request activity” takeaway; Reset restored All Repositories and the default totals.
- After Reset, the Live Insights selector switched among Executive Summary, Delivery, Execution, and Objectives. The
  visible content matched each selected view: all four summaries, delivery sources/takeaway only, agent/worker activity,
  and objective completion respectively. Returning to Executive Summary restored its combined view.
- The authenticated Live screenshot at the native Chrome viewport retained the reference's content order and hierarchy:
  scope, KPI row, delivery/CI/outcome charts, operational charts and narrative, then summaries and downloads. It also
  showed explicit provider-history unavailable states. This was not a viewport-matched or pixel-calibrated comparison.
- This confirms canonical filter and Reset paths for the All Products/Sandbox scope, Last 90 Days, the signed-in team,
  and `aegis-codex`; other combinations, provider history recovery, and error/retry states remain incomplete. Exact-head
  full CI on `d626759826ef16ec63e673d2f65ac40442750c72`
  passed in [run 47271843837](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47271843837): Go,
  macOS, and dashboard jobs, including the full Playwright suite and first-workflow browser test.


## Live updater authentication gate regression (2026-12-04)

- During the authenticated canonical Live sign-out recheck, `/api/v1/system/update` returned 401 after the sign-in screen appeared and repeated while the browser remained signed out. The installed revision was `b47258d52ec355ee37b6df903a4de1112721d0f1`; this is evidence against the installed build, not the current branch.
- The current branch previously enabled the updater query on local host and Live mode alone and excluded it from protected query cleanup. It now waits for a successful authenticated session, cancels and removes its query on sign-out, and passes the query abort signal to `fetch`.
- The auth Playwright spec reproduces the pre-fix request while session verification is held pending. On the fixed branch, all 15 tests in `auth.spec.ts` passed with intercepted API responses. This is browser automation against simulated APIs, not verification of the deployed fix against the authenticated local backend.
- The app-code change is not present in the installed revision. Canonical verification after deployment, including protected cache clearing and polling cessation, remains required for #585; keep that issue open.

## Branch-backed Live smoke check (2026-12-04)

- Built the current branch and served its dashboard at `127.0.0.1:4173` through the repository's existing API proxy to
  the canonical local control plane at `127.0.0.1:8080`. The canonical `/healthz` response was HTTP 200 at installed
  revision `b47258d52ec355ee37b6df903a4de1112721d0f1`.
- Authenticated Chrome loaded branch Live Reports and Overview. Reports showed actual provider-unavailable states and
  the persisted 37-run, 13-objective scope with `$1.59` agent spend; Overview showed the persisted objective and run
  data. This verifies branch-to-canonical API rendering in a real browser, not the updater's behavior after sign-out.
  No domain write was submitted.
- DevTools interaction became unresponsive before the post-sign-out network observation. The branch auth E2E and its
  pre-fix reproduction remain the evidence for that behavior; canonical after-sign-out polling and cache clearing are
  still unverified and #585 remains open.
- Exact-head PR #617 CI run [47278319694](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47278319694)
  passed on `a11f3e56579b14bb60bab79dc580f99697b85b6d`, including Go, macOS, dashboard typecheck/build, full Playwright,
  and first-workflow browser checks.

## Objective deep-link mode boundary (2026-12-04)

- Authenticated canonical Chrome on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` opened Live Objective `dff7e4c4c5215fde6ffed3bfae742a96`, Plan tab, revision 1. Switching to Mock preserved the Live-only ID in the URL but showed the unrelated first Mock fixture (`Launch AI code review v2`, `OBJ-1487`) in the detail panel. Switching back to Live restored the correct objective and Plan revision; no action was submitted.
- After the fix was pushed, authenticated Chrome opened the branch dashboard at `127.0.0.1:4173` with its existing proxy to the canonical control plane at `127.0.0.1:8080`. Live loaded the persisted objective and revision 1; Mock retained the same route/query and showed the explicit unavailable state instead of the fixture; returning to Live restored the same objective and Plan tab. The Mock screenshot was visually inspected: the message uses the existing centered detail-card treatment while the objective table and capacity chart remain intact. The separate Milestone Progress card retains its existing unavailable state. No domain write was submitted. This verifies branch UI against actual Live data, not the installed dashboard's deployed code.
- Root cause: Objectives fell back to the first data-source record when an explicit `objective` query ID was absent. It now renders an unavailable/loading/error state for that requested ID and uses the first record only when there is no explicit selection.
- Regression: `switching modes does not show a different objective for an unavailable deep link` reproduced the prior wrong-record rendering before the fix and passed afterward. It verifies the Mock unavailable state, preserved query, and return to the same Live objective/Plan tab. The full `objectives-views.spec.ts` then passed all 19 tests using the isolated control plane and intercepted objective API; this is not canonical backend verification.
- The branch fix is not installed at the canonical port; repeat the read-only check directly on the installed dashboard after PR #617 is reviewed and deployed. Issue #594 remains open for its broader reference and route-state acceptance criteria.

## Workflow Builder node card sizing (2026-12-04)

- Compared the desktop Mock Builder canvas at 1672×941 with `mocks/workflows-image-gen-3(2).png`. The six primary
  nodes had content-driven heights of 94–102 px and oversized labels, while the reference shows uniform compact
  cards. The palette and branch cards already use separate compact dimensions.
- Fixed the shared desktop editor's six primary nodes at 89×94 px, reduced their title and description sizing to fit,
  and preserved the branch, condition, and loop card dimensions. The local browser screenshot was visually inspected
  after the change. Because this layout is shared, the Live canvas uses the same dimensions.
- `cd dashboard && ZENCHRON_E2E_DASHBOARD_PORT=4175 npm run test:e2e -- e2e/workflows.spec.ts e2e/workflows-live.spec.ts e2e/workflow-mobile-preview.spec.ts`
  passed (7 tests), covering Mock card dimensions and fit, Live graph editing/save and failure states, and mobile
  Mock run-detail keyboard interactions. The new assertion failed before the CSS fix with four 102 px cards; after
  the fix it checks the exact dimensions and primary-title fit. The Live populated desktop screenshot was visually
  reviewed and its Darwin baseline updated.
- The Mock fixture is API-isolated; the Live browser checks use the repository's isolated control-plane/worker fixture,
  not the authenticated canonical installation. Mobile run-detail coverage is also included. This does not replace the
  broader Workflow Builder visual/interaction audit or canonical Live verification.

## Workflow Builder palette card sizing (2026-12-04)

- The palette's add action and drag grip were two adjacent bordered buttons, so the visible component card stopped
  before the grip and was narrower than the single full-width cards in `workflows-image-gen-3(2).png`.
- The shared Mock/Live palette now renders one full-width card with its borderless drag grip over the right edge.
  The new width/containment assertion failed before the CSS change in Mock, then passed in Mock and the isolated Live
  graph/save journey. The Live populated screenshot and Mock route screenshot were inspected against the reference;
  their local Darwin baselines were updated. The first exact-head CI run failed only these two Linux screenshot
  baselines; I inspected the retained Linux actuals against the mock and replaced those baselines. Exact-head full CI
  then passed all jobs on `6662e08d121a04277e656365426249dc53f1860c` in push run
  [47423493695](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47423493695) and pull-request run
  [47423500429](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47423500429).
- The canvas node sizing in the preceding section is unchanged. This corrects the palette card discrepancy that the
  earlier note did not cover. Issue [#594](https://github.com/bogdaniel/zenchron-engineering-os/issues/594) remains
  open for the broader route and reference-state visual audit.
- Current-branch rerun on 2026-12-04, `ZENCHRON_E2E_DASHBOARD_PORT=4175 npm run test:e2e -- e2e/workflows.spec.ts e2e/workflows-live.spec.ts`,
  passed all 5 tests. It rechecked the Mock 89×94 assertion/title fit and Live save/error behavior against isolated
  APIs. I also inspected the current Mock canvas against the reference; this native browser screenshot was not
  viewport-calibrated, so it is visual review rather than pixel-parity evidence.
- Authenticated canonical Chrome on installed revision `b47258d52ec355ee37b6df903a4de1112721d0f1` opened the
  persisted v4 workflow read-only. The installed canvas initialized at 166%; after using Reset canvas zoom, its
  primary cards rendered at the reference's compact 89×94 scale. The branch dashboard at `127.0.0.1:4173` then
  loaded the same Live workflow from the canonical control plane at 100% on first render, and its screenshot was
  visually inspected against the 1672×941 mock. No workflow edit or save was submitted. This verifies the corrected
  branch UI with real Live data, but the canonical installed UI remains on the pre-fix fit behavior until deployment.
- Exact-head CI run [47322053248](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47322053248) passed
  Go and macOS. Dashboard typecheck/build passed and 239 browser tests passed; the only two failures were missing Linux
  baselines for the changed Mock route and populated Live canvas screenshots. I inspected both retained Linux renders
  against the earlier baselines and updated the two snapshots. Exact-head full CI on the follow-up commit
  `a9b8054c953ef2d9a050d6ba0c8730d50bcfd07c` passed in [run 47323676162](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47323676162): Go, macOS, dashboard typecheck/build, all Playwright tests, and the first-workflow browser check.

## Overview screenshot recheck (2026-12-04)

- On PR #617 head `95af2a98346d46e5060072e476e3c5e0019f802a`, the first full CI attempt failed the populated Live Overview
  desktop screenshot by 264 pixels, localized to the All Activity control. The focused test passed on two local reruns
  without source changes. The single-job CI retry passed the dashboard Playwright suite and first-workflow browser check
  on the same head; no snapshot was regenerated. The root cause of this one-off pixel mismatch is not established, so
  treat it as a transient screenshot result rather than a dashboard fix.

## Canonical service retry (2026-12-04)

- `zenchron-engineering doctor` confirmed the canonical entrypoint still resolves to installed revision
  `b47258d52ec355ee37b6df903a4de1112721d0f1`, with no shadowing executable. The unauthenticated loopback `/healthz`
  check returned HTTP 200 and that revision after the documented `./dev.sh` launcher timed out waiting for its
  active-release handshake. No configuration or application data was changed.
- A read-only GET of the installed `/main.css` confirmed the canonical card rule has `width: 89px` and
  `min-height: 94px` but no fixed height, so content still makes Live cards taller. The PR branch fixes the shared
  desktop rule at 89×94 px; the focused Mock/Live workflow specs passed all 5 tests on 2026-12-04. Exact-head full CI
  on `4875962` passed in [run 47371510882](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47371510882).
- Authenticated browser follow-up remains unverified: the Chrome automation host returned “The browser access host is
  unavailable” before opening the canonical dashboard. No Live route or interaction was inspected in this retry.

## Protected-data cache regression recheck (2026-12-04)

- On current branch head `a9eb0c0c1315a2a4a00cb697a9dc3ab7ded49571`, the focused command
  `cd dashboard && ZENCHRON_E2E_DASHBOARD_PORT=4176 npm run test:e2e -- e2e/auth.spec.ts e2e/action-required.spec.ts --grep 'Action Required 401|late Action Required response|successful sign-out stops protected dashboard polling|managed updater polling pauses|session refresh that finishes after sign-out|unauthenticated session response clears protected data'`
  passed all 6 tests.
- Coverage confirmed that an Action Required 401 ends the session, a delayed protected response cannot restore content
  after sign-out, updater polling stops after sign-out or failed session verification, late session refresh cannot
  restore authentication, and an unauthenticated session clears protected data and polling. These are browser tests
  against intercepted APIs and an isolated control plane, not canonical Live backend verification. No Live data changed.

## Workflow Builder title overflow regression (2026-12-04)

- The all-route Mock/Live screenshot regression on the current branch first failed for the 1672×941 Mock Workflow
  Builder render. Inspection showed that the compact 89×94 px card rule forced titles onto one line, letting longer
  labels escape the card and overlap nearby nodes. The approved workflow mock wraps titles inside these cards.
- Removed the forced no-wrap rule. Strengthened both Mock and Live browser assertions to check title bounds against the
  card's padded content area; the previous check measured only each title's own box and missed spillover.
- Inspected the new Mock and Live renders against the existing snapshots and reference. Updated only the affected
  Darwin route and populated-Live baselines. The normal focused rerun passed the Mock builder test, Live save/load
  test, and all-route Mock/Live regression (40 route/mode/viewport states). Dashboard typecheck, build,
  `python3 scripts/check_file_sizes.py`, and `git diff --check` passed.
- Exact-head CI on `3c26255dd8c6eb4db03cfb194e6488e3207c1739` passed Go and macOS. Dashboard Playwright had 239
  passes and two expected Linux screenshot failures (Mock route and populated Live canvas). I inspected both retained
  actual/expected pairs and confirmed the Linux renders show the same corrected wrapped titles; the Linux baselines are
  now updated. Exact-head full CI on `2c93ebb215e99b26e3cf1c5b3ea4c406cd58eff7` passed in
  [run 47388828753](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47388828753): Go, macOS,
  dashboard typecheck/build, all 241 Playwright tests, and first-workflow verification.
- The local CUA browser host was unavailable during this follow-up, so this CSS change has not been rechecked in the
  authenticated canonical Live browser. Issue #594 stays open for the broader reference/state audit.

## Agents populated Live screenshots and Settings recheck (2026-12-04)

- `agents-performance.spec.ts` now captures the populated Live profile state at 1672×941 and the existing Agents & Reviews mobile summary at 390×844. The Darwin captures were inspected before commit `48f7bf4`.
- Initial exact-head CI on `48f7bf45e585149a9d3f6f8e3077c16842f0e315` passed Go, macOS, dashboard typecheck and build, but its Linux Playwright job failed because the two new `agents-live-populated-*-linux.png` snapshots did not yet exist. I inspected both retained Linux actuals against their Darwin counterparts; the layout and content match. The reviewed Linux baselines are in `c092cb509bee0c65944022852be3f4ec9293cdaa`; exact-head full CI passed in push [47430175445](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47430175445) and pull request [47430185308](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47430185308), including Go, macOS, dashboard typecheck/build, full Playwright, first-workflow and file-size checks.
- Focused local browser checks passed: `npm run test:e2e -- e2e/agents-performance.spec.ts` (3 tests); and `ZENCHRON_E2E_DASHBOARD_PORT=4177 npm run test:e2e -- e2e/integrations-preview.spec.ts e2e/system.spec.ts --grep 'marks its navigation active|Settings section rail supports keyboard navigation|Mock route navigation clears the previous page scroll before opening Settings|Live organization profile saves confirmed revisions'` (4 tests). The latter covers Mock/Live active Settings sections, route scroll reset, persisted organization-profile saves, and API error draft retention against isolated fixtures. Dashboard typecheck, `python3 scripts/check_file_sizes.py`, and `git diff --check` passed.
- In the existing authenticated Chrome tab at `127.0.0.1:8080/?mode=live#settings`, read-only navigation to Policies and Controller Configuration showed a clear active rail item; scrolling farther down kept Controller Configuration selected and kept the route at `#settings`. Switching to Mock retained the Settings route while replacing Live unavailable/runtime values with the labelled illustrative profile, policy, budget and secret fixtures; switching back restored Live values. No form or domain operation was submitted. The displayed installation revision was `b47258d52ec355ee37b6df903a4de1112721d0f1`.
- A direct shell request to `http://127.0.0.1:8080/healthz` failed to connect during this pass. Chrome had an already-loaded authenticated dashboard tab showing API ONLINE and the installed revision; because the route was not reloaded, this records current-tab interaction only, not a fresh service-health or API-persistence check.

## Workflow Builder Live compact-card regression coverage (2026-12-05)

- Extended the Live graph browser regression to assert CSS and rendered dimensions for reviewer, test-generator, and coverage-analyzer cards (128×53, 128×53, and 128×68 px) plus title fit. This catches React Flow scaling that could otherwise hide an incorrect CSS card size. The Mock regression checks all five compact types, including condition and loop cards, which are design-only in the Live fixture.
- `ZENCHRON_E2E_DASHBOARD_PORT=4175 npm run test:e2e -- e2e/workflows-live.spec.ts --grep 'workflow graph can be edited and saved to the control plane'` passed (1 test) against an isolated browser/control-plane fixture. `go vet ./...`, dashboard typecheck, file-size check, and `git diff --check` passed locally.
- Exact-head push CI [47455031291](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47455031291) and PR CI [47455035869](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47455035869) passed Go, macOS, dashboard typecheck/build/full Playwright, first-workflow checks, and file-size validation on `4f45bd9b0f6a4430af34bfa9057d08ed30eb9716`.
- The installed dashboard remains at `b47258d`; the shared sizing fix remains pending deployment. The local service refused the current health check, so authenticated canonical verification could not be repeated in this pass.

## Reports applied-filter visual regression (2026-12-05)

- `reports.spec.ts` now pins the fixture clock and captures the Live Reports page after applying the Nova Platform filter. The state shows the selected scope, unavailable metrics caused by missing Git remotes/provider usage, and the matching explanation cards.
- The Darwin screenshot was visually inspected at 1672×941; the layout remains aligned with the Reports reference hierarchy and has no page overflow. The focused run `ZENCHRON_E2E_DASHBOARD_PORT=4175 npm run test:e2e -- e2e/reports.spec.ts --grep 'report scope filters live snapshots by product and resets them'` passed (1 test) against intercepted APIs.
- The first exact-head CI on `73c3a709a762efc9718b16617d0039247ab94df7` passed Go and macOS but failed only because the Linux screenshot baseline was missing; all other 240 Playwright tests passed. I inspected the retained 1672×941 Linux capture beside the Darwin baseline: the filtered state and hierarchy match, with platform font rendering differences. Added the inspected capture as the Linux baseline. Exact-head full CI on `efbd6ce9cc6f2406830e5c1c5f4b8597cb081859` then passed in push run [47438550448](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47438550448) and pull-request run [47438557175](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47438557175), including all 241 Playwright tests and the first-workflow browser check.
- This is screenshot regression evidence for an isolated Live fixture, not canonical Live integration verification.

## Reports twelve-month mobile chart state (2026-12-05)

- Added an isolated Live E2E state with 12 monthly pull-request and spend points at 390×844. It asserts non-overlapping date labels, no horizontal page overflow, and tooltip content and placement inside the chart panel.
- The complete `report-summary-metrics.spec.ts` passed locally (3 tests); typecheck, file-size check, and `git diff --check` passed. The new 362×204 Darwin chart-panel screenshot was visually inspected at a 390×844 viewport: the 12-month trend and preserved start/end ticks fit the mobile panel.
- The first exact-head CI runs [47444580425](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47444580425) and [47444585234](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47444585234) passed Go and macOS but failed because the Linux screenshot baseline was absent; all other CI checks completed before that expected snapshot failure. I inspected the retained Linux actual beside the Darwin baseline and added the matching Linux baseline.
- This verifies the isolated fixture's long-range responsive state only. Exact-head CI is pending; canonical provider history and remaining chart states remain unaudited.

## Overview activity-dialog screenshot state (2026-12-05)

- The exact-head push run [47446213952](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47446213952) failed on a 264-pixel populated Overview screenshot difference; the PR run [47446223355](https://github.com/bogdaniel/zenchron-engineering-os/actions/runs/47446223355) passed all jobs. Comparing the retained actual with both platform baselines showed inconsistent focus state: Darwin captured the “All Activity” trigger focused, Linux captured it unfocused.
- The Live Overview test now waits for Escape to close the dialog and asserts the trigger is unfocused before screenshots. Updated Darwin desktop/mobile captures were inspected; the same unfocused UI state matches the existing Linux desktop baseline.
- `ZENCHRON_E2E_DASHBOARD_PORT=4175 npm run test:e2e -- e2e/overview-live.spec.ts` passed all 10 tests locally against isolated API/control-plane fixtures. This is not authenticated canonical Live verification; exact-head CI for the correction is pending.

## PR review follow-up (2026-12-05)

- The Overview now keys plan approval rows by the unique Action Required ID; a duplicate-title browser case verifies both deep links remain separate and React reports no duplicate key. Its single-read assertion freezes Playwright time so the five-second polling interval cannot make the test timing-dependent.
- Reviews now passes original nonblank run output/error text to Markdown rendering and gives a missing requested run an unavailable message instead of the no-selection prompt. The regression covers selected, unavailable, and empty selection plus indented code output.
- `ZENCHRON_E2E_DASHBOARD_PORT=4175 npm run test:e2e -- e2e/overview-live.spec.ts e2e/z_run_evidence.spec.ts e2e/record-navigation.spec.ts --grep 'Live Overview lists pending plan approvals|Live Overview keeps duplicate approval titles|Reviews explains selected, unavailable, and unselected run summaries|record links select the referenced workflow, profile, and run'` passed 5 tests against isolated APIs.
- Local checks passed: `go vet ./...`, `npm run typecheck`, `npm run build`, `python3 scripts/check_file_sizes.py`, and `git diff --check`. File-size output contains existing warnings/review-zone files; no failure.
- Corrected the cited run URL and escaped literal grep alternation pipes in the two affected inventory rows. The Reviews and Objective orchestration feature diagrams now show the run-summary states and worker base-guard bypass conditions.
- Authenticated Chrome displayed Live data from the installed `b47258d` revision, including a pending approval in Action Required while Plan Approvals remained unavailable. The follow-up `./dev.sh` attempt ended with `managed control plane did not report the active release; dashboard was not opened`; shell health requests were refused. No Live write was submitted, and the branch fix has not been verified against a freshly started canonical service.
