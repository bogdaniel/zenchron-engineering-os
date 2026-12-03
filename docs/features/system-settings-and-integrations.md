# Settings and integrations

The dashboard exposes Integrations and Settings routes over one page with one layout, the approved design. The layout
is fed by one of two sources with the same shape (`SystemSource` in `dashboard/src/systemView.tsx`): **Mock** shows the
approved fixtures and changes them only in the browser tab; **Live** shows what the control plane knows and states
everything else as not connected or unavailable. See `docs/architecture/dashboard-modes.md` for how a mode is chosen.
The dashboard development server forwards `/api/` requests, including mutation methods, to the configured control plane
before static-file handling.

## Feature diagram

```mermaid
flowchart LR
    Navigation[Sidebar · direct hash · browser history · mode switch] -->|navigation| Shell
    Shell["App shell · dashboard/src/main.tsx"] -->|"Live only · GET /healthz"| CP[(Go control plane)]
    Shell -->|"GET /api/v1/auth/session<br>GitHub credential configured"| CP
    Shell -->|"GET /api/v1/workers"| CP
    Shell -->|"GET /api/v1/projects"| CP
    Worker[Local worker] -->|"PUT /api/v1/workers/{id}/heartbeat<br/>endpoint flag, CLI readiness"| CP
    Shell -->|"facts as props · designPreview = mode is mock"| Page["SystemPage · dashboard/src/system.tsx<br/>shared state across #integrations and #settings"]
    Page -->|Mock| Mock["useMockSystem · system-preview-data.tsx<br/>fixtures in useState, actions change this tab only"]
    Page -->|Live| Live["liveSystemSource + organization settings query<br/>one layout, real provider facts"]
    Mock --> Source{"SystemSource"}
    Live --> Source
    Source --> Cards["Provider cards · category filters · rail"]
    Cards -->|selected category has no providers| Empty["Accessible empty-category status"]
    Source --> Profile["Organization Profile · editable only to configured admins"]
    Profile -->|"GET /api/v1/system/organization"| SettingsAPI[Go control plane]
    Profile -->|"PUT with expected revision"| SettingsAPI
    Profile -->|"unsaved draft"| DraftGuard[Confirm before discarding]
    Profile -->|"save pending"| SaveGuard[Wait before navigating]
    Shell -->|"popstate and hashchange"| DraftGuard
    Shell -->|"popstate and hashchange"| SaveGuard
    DraftGuard --> Navigation
    SaveGuard --> Navigation
    SettingsAPI --> Access["Existing access file · first admin seeded by operator"]
    SettingsAPI --> Store[(Versioned atomic organization-settings.json snapshot)]
    Source --> Settings["Policies · Permissions · Budgets<br/>Secrets · Controller · Notifications · Audit"]
    Source -->|"unsupported contracts absent"| Disabled["Unavailable or read-only with a reason"]
```

## Behavior

- **One layout.** Both modes render the same markup, class names, and responsive rules: the page heading and tabs, the
  configuration rail, the provider card grid with category filters, eight settings cards, and the Discard / Test
  Connections / Save row. An empty provider filter shows an accessible status message; Live keeps provider setup
  disabled, while Mock can add a local preview provider. `#settings` hides the provider grid and marks Organization
  Profile in the rail. The rail
  filters provider groups or scrolls to a settings card in both modes. The selected Settings item remains highlighted
  while the user scrolls and is exposed as the current location to assistive technology.
- **Provider category counts.** All and standard category badge counts derive from each mode's current provider list.
  Mock additions update All immediately; Live counts use only actual Live provider facts.
- **Top-level route navigation.** Sidebar, search, and header navigation reset the document viewport to the top when
  changing routes, so Settings does not inherit the scroll position from Integrations or another long page. Settings
  rail actions keep their intentional in-page scrolling behavior.
- **Live provider cards.** Eleven cards. Five report real state: Control plane API (`/healthz`, online or offline),
  Local workers (heartbeat counts and which coding CLIs are ready on online workers), GitHub (github.com checkouts
  detected, plus whether a control-plane write credential is configured), OpenAI and Anthropic (the Codex and Claude
  Code CLIs signed in on online workers). There is no model endpoint card: runs execute only through those CLIs.
  Storage / Evidence is always "Not configured".
  GitLab, Slack, Linear / Jira, Docker / Registry, and Google (Vertex AI) say "Not connected" and "Not integrated
  with the control plane." Category counts are computed from these cards. A card's switch reflects its status and is
  disabled.
- **Card status in full.** A card's link line is one line and truncates. Its options menu has "View status", which
  opens the full sentence in a dialog; the line also carries it as a tooltip. Settings informational dialogs expose
  a named close control, close on Escape, and restore focus to the invoking action or overflow-menu trigger.
- **Audit Log dialog.** Its close control is named, Escape closes the dialog, and focus returns to the Audit log action.
- **Live organization profile.** Name, slug, IANA timezone, and the default accessible product load from
  `GET /api/v1/system/organization`; only a configured administrator can save them with `PUT` and the current
  revision. The control plane uses its existing versioned state loader and atomic writer for one sibling
  `organization-settings.json` snapshot, rejects stale revisions, and rolls back an in-memory change if persistence
  fails. Writes require a nonempty timezone accepted by Go's timezone loader (UTC is valid; Local is not).
  Reload applies the same validation after interpreting legacy empty values as UTC, without rewriting the snapshot.
  The next authorized save persists the explicit timezone. The separate file keeps `products.json` readable by the currently installed version during rollback. A slug
  is a singleton value in this one-organization control plane; product,
  objective, workflow, and run references use stable IDs and never use this slug. A configured administrator can
  create the profile when none is saved. A signed-in user without `ZENCHRON_ACCESS_FILE` remains read-only. Operators
  seed the first administrator in that access file as documented in
  [worker enrollment and project access](worker-enrollment-and-project-access.md).
- **Other Live settings cards.** Policies, Secrets, Notification Rules, and audit remain unavailable or empty because
  their persistence or delivery contracts are not implemented; Budgets reads "Unavailable" with "Not tracked" rows;
  Permissions shows the real local/access-policy boundary read-only. Controller Configuration shows API status and
  real facts as read-only rows: dashboard auth, state storage, online workers, local checkouts, and coding CLIs ready
  on online workers; version, run limits, and switches remain unavailable.
- **Live writes.** Only the organization profile Save / Discard controls can write, and only for a configured admin.
  Add Integration, Add Policy, Add Secret, Add Rule, Audit log, Import / Export, Activity & audit, View Full Audit
  Log, and Test Connections remain disabled with explanations. A success notice follows a confirmed API response;
  failure retains the draft and reports the control-plane error. A Live profile draft and pending save stay mounted
  while switching between Settings and Integrations. Leaving either route through top-level navigation, direct hash
  changes, browser history, or mode switching asks before discarding a dirty draft; canceling Back or Forward restores
  the prior URL and keeps the draft. While a save is in progress, route and mode changes outside Settings and
  Integrations are blocked with a clear wait message because the request cannot be canceled safely. A confirmed
  discard clears the guard and mode-specific profile state, while Mock remains
  tab-local and does not install a reload guard. While other shell queries load or fail, they show unavailable values
  and never fixtures.
- **Mock.** Category filters, connection switches, secret reveal labels, provider menus, Add Integration, profile
  edits, policy and secret list changes, notification rules, Test Connections, Save, and Discard change fixture state
  in the tab only and say "preview" in their labels. Audit log opens the fixture events and Import / Export downloads
  them as JSON. The audit range is a fixed sample label, not a filter. Discard restores the last local save; a reload
  resets the fixtures. No request other than the session check is sent.
- **Authority.** A sanitized `github.com/owner/repository` locator enables issue and PR sync in Reviews. PR review
  submission requires control-plane GitHub authentication with Pull requests write permission; GitHub records the app
  or token actor. The dashboard session identifies an allowlisted OAuth user, but organization roles are not enforced.
  Settings reads whether a control-plane GitHub credential is configured from the authenticated session response; it
  does not verify that credential's scopes or access to each repository. GitHub remains the authority for those checks.
  The worker reports only which coding CLIs are installed and ready; their sign-ins stay on that worker.
  GitHub App credentials or the `ZENCHRON_GITHUB_TOKEN` fallback are configured in the control-plane environment,
  never in the worker or dashboard.
- **Layout details.** At tablet widths the page title and status/actions stack so the system-health badge and
  provider status controls stay readable. Provider descriptions stay fully readable on the desktop mock. A
  switched-off connection is grey, not green.

## Verification

`dashboard/e2e/system.spec.ts` covers Live: navigation to both routes and direct hash changes, the approved rail, grid,
and card geometry, real worker, checkout, model-endpoint, and session state, empty and populated category filters,
"Not connected" for services that are not integrated, every disabled control, the rail filter and "View status"
dialog, Settings Roles and Budget usage dialogs (named close control, Escape dismissal, and focus restoration),
including returning focus from the provider overflow menu, the phone layout, and the no-write assertion. Settings
visual assertions capture desktop (1672×941) and mobile (390×844) in both Mock and isolated Live. Playwright uses the
inspected platform-specific Darwin and Linux baselines. Run the focused Live route spec with:

```sh
cd dashboard && npm run test:e2e -- e2e/system.spec.ts --grep "settings and integrations"
```

The focused `Live organization profile saves confirmed revisions and preserves edits after failure` browser spec
uses a controlled API response to cover administrator affordances, confirmation, reload rendering, and draft retention;
the Go `TestOrganizationSettings` cases cover real validation, configured-admin enforcement, conflicts, atomic
persistence/reload, and rollback. This route fixture is not a canonical authenticated-installation verification.
The focused `Live organization profile warns before (reloading|leaving) an unsaved draft`, `switching dashboard modes
confirms and clears an unsaved Live Settings draft`, and `Live organization profile saves confirmed revisions and
preserves edits after failure` browser cases verify draft confirmation, failed-save retention, and blocked navigation
while a write is in flight. `Live organization profile keeps its draft when Forward navigation is canceled` also
verifies that canceling Forward restores the Settings route and retains the unsaved value. These use isolated API
fixtures, not the canonical installation.

`dashboard/e2e/z_run_evidence.spec.ts` ("Settings reports which coding CLIs are ready on online workers") checks the
coding-CLI sentence on the Local workers card.

`cd dashboard && npm run test:e2e -- e2e/integrations-preview.spec.ts` verifies Mock uses frontend data without
protected reads or writes, checks category filtering, local connection updates and the switched-off colour, the status
and role-detail dialogs with focus restoration, preview key labels, adding a placeholder integration, editing settings,
local policy/secret/rule actions,
Save/Discard, connection testing, and viewing/exporting audit fixture data, then checks provider descriptions and links
at desktop, provider link and badge visibility at 682 px, title-case Connected badge text and label styling, selected
Settings rail state after clicks and scroll, and mobile selected-state/overflow behavior, and
status-dot alignment without badge/toggle overlap. The desktop check also keeps the lower settings row within 152 px
and aligns Notification Rules with the supplied mock.
The focused Live `system.spec.ts` also checks that provider category badges match the Live provider source.
Set `ZENCHRON_E2E_DASHBOARD_PORT` to a free port to force Playwright to start a fresh dashboard instead of reusing
a running preview.
