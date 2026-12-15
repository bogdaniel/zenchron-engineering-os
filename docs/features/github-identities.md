# GitHub identities

The control plane can hold three purpose-specific GitHub App identities: **engineering** publishes pull requests and
synchronizes issues, **review** publishes reviews, and **integration** merges exact, governed candidates. Each
role is its own GitHub App, with its own installation, key and token cache. The control plane refuses to start when a
role is partially configured or two roles share an App, installation or key. The Integrations page reports each
identity's actor, permissions, reachable repositories and unreachable projects. Review publication is bound to the
review identity, refuses producer/reviewer conflicts and is audited in `github-actions.audit.jsonl`; Zenchron's own
App identities are never admitted as feedback or human approval. Governed and delegated merges are bound to the
integration identity in the same way, and every merge attempt is audited. This document covers slices S2, S3, S4 and
S6; automated verdict publication (S5) is outstanding.

## Feature diagram

```mermaid
flowchart LR
  Operator[Operator] -->|auth github-app configure --role engineering, review or integration| CLI[managed_github_app_roles.go]
  CLI -->|copy key as github-app-FINGERPRINT.pem, 0600| Home[(managed home)]
  CLI -->|ZENCHRON_GITHUB_*, _REVIEW_*, _INTEGRATION_*| Plist[(LaunchAgent plist)]
  Plist --> Startup[runControlPlane: validateGitHubAppRoles]
  Startup -->|partial role or shared App, installation, key| Refuse[startup refused, value-free message]
  Startup --> Registry[workerRegistry: github, githubReview, githubIntegration]
  Registry -->|one gitHubAppAuth per role| Tokens[POST /app/installations/ID/access_tokens; 401 forgets the token]
  Page[Integrations page: GitHubCapabilitiesPanel.tsx] -->|GET /api/v1/system/github-capabilities| Report[github_capabilities.go]
  Report -->|JWT| App[GET /app: slug, App ID check]
  Report -->|JWT| Installation[GET /app/installations/ID: permissions, repository_selection]
  Report -->|installation token, at most 10 pages| Repositories[GET /installation/repositories]
  Report -->|registered project remotes| Unreachable[unreachable projects]
  Supervisor[managed_process.go managedWorkerEnvironment] -->|strips every ZENCHRON_GITHUB_ variable| Worker[zenchron-worker]
  Worker -->|key paths denied to the sandbox| Sandbox[provider sandbox]
  Reviews[Reviews page: reviewsView.ts] -->|POST /api/v1/projects/ID/pull-requests/N/reviews with head_sha, signed-in operator for APPROVE| Publish[github_review_publication.go]
  Publish -->|review role configured| ReviewApp[githubReview: actor from cached GET /app]
  Publish -->|review role unconfigured; APPROVE sent as COMMENT with approval_requirement| Legacy[github: engineering legacy binding]
  Publish -->|APPROVE without session, unreadable actor, moved head, conflict, unconfirmed earlier intent, unreadable audit| Refused[403, 409, 502 or 503, nothing sent]
  ReviewApp -->|POST /repos/O/R/pulls/N/reviews commit_id = head_sha| GitHub[(GitHub)]
  Legacy -->|POST /repos/O/R/pulls/N/reviews commit_id = head_sha| GitHub
  Publish -->|under one bounded lock: loadReviewIntents, then intent unknown + operation_id before the POST, receipt after| Audit[(github-actions.audit.jsonl)]
  Publish -->|unresolved intent: GET /repos/O/R/pulls/N/reviews once, match actor + head + marker| GitHub
  Sync[POST /api/v1/agent-runs/ID/sync-reviews] -->|settlePublishedReviews with the reviews it read and GET /repos/O/R/pulls/N live head| Audit
  Publish -->|settled or published review: recordReview once by review id, skipped when its echo was imported; earlier head: ids remembered only| Runs[(agent-runs.json)]
  Webhook[POST /api/v1/github/webhook, sync-reviews, merge, PR status] -->|runtimeActors: every configured App actor| Actors[github_runtime_actors.go]
  Actors -->|own identity: never feedback or human approval| Admission[admitPullRequestReview, applyReviewCommentEvent, syncReviews, humanReviewStage, currentHumanApproval]
  MergeUI[Reviews page: Merge to protected branch] -->|POST /api/v1/projects/ID/pull-requests/N/merge with head_sha, as_delegate optional, signed-in operator| Merge[github_merge.go, github_merge_identity.go]
  Merge -->|integration role configured| IntegrationApp[githubIntegration: actor from cached GET /app]
  Merge -->|integration role unconfigured| LegacyMerge[github: engineering legacy binding]
  Merge -->|no session, unavailable identity, author or review or engineering account, stale head, missing approval or grant| MergeRefused[403, 409 or 503, nothing sent]
  IntegrationApp -->|GET pull, check-runs, status, reviews, collaborator permission, repository; PUT /repos/O/R/pulls/N/merge sha = head_sha| GitHub
  LegacyMerge -->|same reads and PUT merge| GitHub
  Merge -->|unknown before the PUT, then the outcome, refusals too, any pull request| Audit
  Merge -->|recordGovernedMerge: merge_audit with role, actor_login, installation_id, authorization, outcome| Runs[(agent-runs.json)]
  Runs -->|reconcileDeliveries: delivery.merged_as| Objectives[(objectives.json: Structure and delivery evidence)]
  PlanApproval[POST /api/v1/objectives/ID/plans/REV/approve] -->|registry.dispatchPreflight: merge needs on the merge-bound identity| Preflight[github_capabilities.go]
```

## Behavior

- Configuration:
  - Engineering keeps `ZENCHRON_GITHUB_APP_ID`, `ZENCHRON_GITHUB_INSTALLATION_ID` and
    `ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH`, and `ZENCHRON_GITHUB_TOKEN` still takes precedence for it. Existing
    installations do not change.
  - Review uses `ZENCHRON_GITHUB_REVIEW_APP_ID`, `ZENCHRON_GITHUB_REVIEW_INSTALLATION_ID` and
    `ZENCHRON_GITHUB_REVIEW_APP_PRIVATE_KEY_PATH`. Integration uses the same names with `INTEGRATION_`.
  - Review and integration are App-only. They never read `ZENCHRON_GITHUB_TOKEN`; unconfigured, they authenticate
    nothing.
  - Startup and `configure` refuse a role with only some of its three settings, and two roles sharing an App ID, an
    installation ID or a private key (compared by public-key fingerprint, so a copied key is caught). App and
    installation IDs are compared as numbers, so `0123` and `123` are the same App. `configure` checks the merged
    roles before it copies any key, so a refused configuration leaves no key in the managed home. The message names
    the roles, never a value.
  - A missing or unreadable review or integration role does not weaken engineering: an unreadable key is compared by
    path at startup, the role reports `unavailable` or `unconfigured`, and engineering stays available.
- Tokens: each role has its own `gitHubAppAuth`, so minting, caching and expiry never cross roles. When GitHub
  answers 401 to a role's cached installation token, that token and the role's cached installation report are dropped
  and the next request mints a new token. Tokens are never persisted; a restart re-mints each role from its own
  settings.
- Every direct `newGitHubClient()` caller (the registry's client, managed install and runtime, the updater's trusted
  fetch, system update status, the OAuth write check) is the engineering identity.
- Workers: the managed supervisor strips every `ZENCHRON_GITHUB_` variable from the worker environment. The worker
  denies the review and integration key paths to the provider sandbox, as it does the engineering key. The provider
  environment is an allowlist, and operators cannot set any `ZENCHRON_` variable for a repository.
- Managed CLI:
  - `zenchron-engineering auth github-app configure [--role engineering|review|integration] --app-id ID
    --installation-id ID --private-key FILE` defaults to engineering, so the existing command line is unchanged.
  - A review or integration change restarts the managed service and prints that role's saved state.
  - `auth github-app status` prints one block per role. Engineering keeps its runtime and updater checks. Review and
    integration report configuration and key; their runtime permissions are on the Integrations page.
  - Reinstalling preserves every role's saved settings over shell values.
- Report: `GET /api/v1/system/github-capabilities` keeps the engineering fields at the top level and adds
  `identities[]`, one per role, with these fields:
  - `role`;
  - `state`: `available`, `unavailable`, `unknown` or `unconfigured`;
  - `actor_login`: `<slug>[bot]`, after GET /app confirms the configured App ID;
  - `installation_id`, `repository_selection` and `settings_url`;
  - `repositories`;
  - `unreachable_projects`: registered project remotes the installation cannot reach;
  - `capabilities`: actual against required permissions;
  - `failures`;
  - `fix` and `configure_command`.

  Identity reads are cached like the installation: 5 minutes, or 30 seconds after a failure. The report carries no
  token, JWT, key path or GitHub response body.
- Fail closed: for review and integration, a permission GitHub cannot confirm is `unavailable`, and a failed
  identity read makes the identity `unavailable`. Engineering keeps `unknown` for a personal token or an
  unreachable GitHub, as before. A key that belongs to another App is reported as such.
- The Integrations page shows one section per identity. Each shows the role, actor, availability, each permission with
  its state, the accessible repositories (collapsible), the registered projects it cannot reach, any failure, and a
  fix with the role's configure command.
- Actor logins: every App's actor login comes from one owner, the cached identity read (`GET /app`, 5 minutes or 30
  seconds after a failure). No lock is held while GitHub answers. A personal token's owner is read with `GET /user`.
- IDs: App and installation IDs are compared without leading zeros, so `0101` and `101` are the same App.
  `configure` checks the merged roles, saved and new, before it copies a key, so a refused configuration leaves no key
  in the managed home.
- Review publication (`POST /api/v1/projects/{id}/pull-requests/{number}/reviews`):
  - The binding is decided from configuration, never on failure. With any review setting present it is the review
    identity; otherwise it is the engineering identity, shown as `engineering (legacy)`.
  - A review identity that cannot be confirmed answers 503, and nothing is sent through another identity.
  - `APPROVE` is published as an approval only through a configured review identity. The legacy binding publishes it
    as a `COMMENT` and answers `published_as: "COMMENT"` with `approval_requirement` "approval by the configured
    review GitHub App is still required"; the receipt's `reason` names it too (#1017).
  - The publishing account must be readable under every binding, legacy included: a review whose author is unknown
    could not be matched on GitHub after an unknown outcome, so an unreadable actor answers 503 and nothing is sent.
  - A signed-in operator is required only for `APPROVE`, because the producer/reviewer conflict check needs to know who
    approves; a sessionless approval gets 403 and the refusal is audited. `COMMENT` and `REQUEST_CHANGES` without a
    session behave as before identities were bound (a missing token still answers 503) and are audited with an empty
    `actor` and `authorization` "no operator session; exact reviewed head".
  - Conflicts, with a review identity configured, answer 409: its actor authored the pull request, or it is the same
    account as the engineering identity (an unconfirmable engineering identity answers 503). Under either binding, an
    operator who started the run or authorized publishing the candidate head cannot approve it.
  - The review is bound to the exact head (`commit_id`). Only the legacy binding records a self-authored change
    request as a comment, as GitHub requires.
  - The response's `published_by` names the role and actor login; the Reviews status line repeats it.
- Governed merge (`POST /api/v1/projects/{id}/pull-requests/{number}/merge`, #389, and its delegated form, #632):
  - The binding is decided from configuration, never on failure: the integration identity whenever any integration
    setting exists, otherwise the engineering identity as `engineering (legacy)`.
  - The whole decision goes through the bound identity: the pull request, its check runs and commit status, its
    reviews, the merger's collaborator permission, the repository's merge methods, and the `PUT` merge with
    `sha = head_sha`. Nothing is read or sent through another identity for the decision.
  - An integration identity that cannot be confirmed (`GET /app` fails or names another App) answers 503 and no merge
    is sent through any identity.
  - With the integration identity bound, 409 refuses a pull request its actor authored, and an integration actor that
    is the review or engineering account. A configured review or engineering identity that cannot be read answers 503,
    because the accounts cannot be confirmed distinct.
  - A signed-in operator is required. A process on the loopback port without a session, such as an agent, gets 403
    and the refusal is audited.
  - An approval authorizes only the exact head it was submitted on (`commit_id`), and only a trusted human's
    approval counts; an approval by Zenchron's own review App never does (`currentHumanApproval`). A delegated merge
    still requires the run's verified candidate to be the exact head.
  - The response's `merged_by` names the role and actor login; the Reviews status line repeats it.
  - Every attempt is audited in `github-actions.audit.jsonl` as operation `pull_request_merge`, including pull
    requests Zenchron did not publish. `authorization` names the human approval review and its author, or the
    delivery delegation and who granted it, plus the merger's permission. `object_id` is the merge commit. An
    `unknown` record is written before the `PUT`; if it cannot be written, nothing is merged. A GitHub read that
    fails is `failed`; a `PUT` GitHub answered with an error is `failed`; a `PUT` without a readable answer stays
    `unknown`, to check on GitHub before retrying.
  - For a pull request Zenchron published, the run's `merge_audit` gains `role`, `actor_login`,
    `installation_id`, `authorization` and `outcome`, and the delivered item's `delivery` gains `merged_as`
    (role and actor login). The Objective Structure card and delivery evidence show it as "by alex as
    zenchron-integration[bot] (integration identity)".
- Plan approval preflight: with an integration identity configured, delivery needs every integration permission to be
  verified on its installation (an unknown permission refuses, since merges never fall back), and engineering's
  Contents: Read and write is no longer required. Without one, the engineering preflight is unchanged.
- Audit: `github-actions.audit.jsonl` in the control plane's data directory is append-only (0600), written through the
  access audit's writer. Appends are serialized; a record a crash left without its newline was never acted on and is cut
  before the next append. Each record has `time`, `actor` (the signed-in operator, empty for a sessionless review),
  `role`, `app_id`, `actor_login`, `installation_id`, `operation`, `repository`, `number`, `candidate_sha`,
  `authorization`, `outcome` (`succeeded`, `refused`, `failed` or `unknown`), `object_id` (GitHub's review ID),
  `reason` and, for a review publication's intent and receipts, `operation_id`. It never holds a token, JWT, key
  path, review body or GitHub response body. A memory-only control plane has no audit file and publishes no review.
- Review outbox (#1017 B03, `github_review_intents.go`):
  - The `unknown` record written before the POST is the publication's intent. Its `operation_id` is derived from the
    repository, pull request, exact head, actor login, operator, requested event and text (identifiers case-folded, the
    text never). The receipt is the next record with that `operation_id`; refusals carry none.
  - The posted body ends with a hidden `<!-- zenchron-operation: ID -->` marker. A GitHub review matches an intent
    only when GitHub names the intent's actor login and exact head and the body carries the marker; the marker alone
    never matches. Imported review text has the marker removed.
  - Publication is serialized by one lock, waited on for at most 30 seconds. Under it the pull request's head is read,
    the audit's intents for that pull request are loaded, and any unresolved intent is reconciled with one listing of
    its reviews (30-second budget) before anything is sent:
    - a match settles it as `succeeded` (several matches name every id in the reason), records it on the run once and
      remembers every id, then writes the receipt;
    - no match settles it as `failed` only when the intent is at least one minute older than the listing (the client
      timeout is 10 seconds); until then the request answers 409 "not confirmed on GitHub yet" and nothing is sent.
  - The same decision already `succeeded` answers 200 `status: "already_published"` with nothing sent or recorded.
    Since the text is part of the decision, an operator cannot post the identical event and text on the same head
    twice through Zenchron (for example a second `COMMENT` "LGTM"); changing the text or the head is a new decision.
  - An answered 4xx is `failed`. A 5xx, timeout or lost connection is `unknown` and answers 502 "Submit it again in
    a minute: GitHub is checked first". A 2xx without a readable id recovers it from one listing.
  - Feedback is recorded before the receipt, and recording is idempotent by review id, so a crash in between records
    nothing twice. An intent settled after the head moved is never recorded or queued on the new head; its ids are only
    remembered, so its echo is not imported as feedback there. A review whose echo was already imported as feedback
    (personal token, echo before settlement) is not recorded again and queues no second pass.
  - `sync-reviews` settles the pull request's intents with the reviews it already read and the pull request's live head
    (one more read, only when an intent is unresolved), so a review published before a
    crash reaches its run without another submission.
  - An unreadable or malformed audit answers 503 and nothing is published. Repair: stop the control plane, check the
    pull request's reviews on GitHub, move the malformed line out of `github-actions.audit.jsonl` into a separate
    file, and restart. An intent whose line was removed is no longer reconciled.
- Self-feedback: reviews and inline comments by any configured App identity's actor are refused as feedback in
  `admitPullRequestReview` (webhook and sync), `applyReviewCommentEvent`, `syncReviews`, all three
  `humanReviewStage` checks and `hasCurrentApproval`, on top of `author_association`. A bot approval never counts as
  a human approval or clears a pending human re-review (#198); a bot change request still blocks the merge through
  `outstandingChangeRequest`. If a configured App's login cannot be read, every `[bot]` account is refused. A
  personal token's owner is a person and is not treated as a runtime actor.
- Own publications (#68 D1): a change request Zenchron publishes from the dashboard, under any binding including a
  personal token, is recorded on the run when it is published. The review id GitHub returns is stored on that run as
  `published_review_ids` (newest 20) in the same update that records the feedback, and that id is never admitted
  again: the webhook and both sync paths skip it by id, never by author or body, and it never moves
  `imported_review_id`, so an earlier human review is still admitted. The review stage treats it as handled feedback. Limits:
  - An echo handled before the id is stored (between GitHub's answer and the run update) is admitted once, as before
    (attributed to the token's owner); the later recording or settlement then skips it, so it is one entry and one pass.
    Correlating that echo with the unresolved intent to refuse it is not built. A publication without a readable id
    gets it from the outbox's reconciliation; only when that listing
    fails too does its echo stay unrecognized.
  - If recording fails (publication in progress, security hold, full history), the response carries
    `feedback_sync_error` and the id is not stored either; once the run accepts feedback again, the echo or a later
    sync imports the review once, attributed to the publishing account. One pass, never two.
  - The import rechecks the id under the run lock, so a sync or webhook snapshot taken before the id was stored does
    not admit the echo once the id is stored.
  - Since #1017 the ids of comment and approval reviews are remembered too, so recording is idempotent by id.
- Not yet built:
  - Automated verdict publication, internal finding and decision IDs, inline locations and a durable internal review
    disposition separate from the GitHub event (#1017; needs #1022/#1041 admitted findings).
  - Settling intents from the webhook or a startup sweep; only the next publication or sync-reviews settles them.
  - Refusing a personal-token echo by correlating it with an unresolved intent (actor, head, marker).
  - Residual duplicate window: an intent with no matching review one minute after it was written is settled `failed`
    on one listing, and the next submission posts again; a review GitHub creates or lists later than that is then on
    the pull request twice.
  - Reconciling an `unknown` governed merge the same way.
  - Live Reviews does not offer `APPROVE`; only the API accepts it.
  - Branch pushes still use the worker's own Git credentials.

## Assumptions

These owner decisions are applied as stated:

1. When the review role is not configured, operator reviews (`COMMENT` and `REQUEST_CHANGES`) keep using the
   engineering identity as a visible, audited `engineering (legacy)` binding, so existing installations keep working.
   Once the role is configured there is no fallback: a failure answers 503 and nothing is sent through another identity.
   Governed and delegated merges apply the same rule to the integration role.
2. `APPROVE` is only ever published through a configured review identity, never through the engineering or legacy
   binding, never on a pull request the review actor authored, and never without a signed-in operator. Comments and
   change requests need no session, so existing callers keep working. Since #1017's second-audit refinement, a legacy
   `APPROVE` is published as a truthful `COMMENT` with the approval requirement visible, instead of being refused.
3. Automated verdict publication (#1017 S5) is out of scope. The operator publication outbox is in scope (#1017 B03).

Interpretation made here: "a run whose producer is the requesting reviewer" is read as the signed-in operator who
started the run or authorized publishing its candidate head. That operator may still comment or request changes, which
is the normal remediation loop, but may not approve.

## Setup

Create one GitHub App per role. Give each App only its role's permissions and nothing else: no Administration,
Secrets or Workflows.

| Permission | Engineering | Review | Integration |
|---|---|---|---|
| Contents | Read and write (Read once an integration App is configured) | Read | Read and write |
| Pull requests | Read and write | Read and write | Read and write |
| Issues | Read | Read | — |
| Checks | Read | Read and write | Read |
| Commit statuses | Read | Read | Read |

Engineering issue synchronization (creating issues and comments) also needs Issues: Read and write. The engineering
report shows it as an optional capability. Workflows: Read and write is needed only for a change that edits
`.github/workflows`.

1. Install each App on **selected repositories only**: the repositories Zenchron delivers to.
2. Never add the review or integration App as a bypass actor on a ruleset or branch protection. Zenchron cannot check
   this with App credentials (#166). Verify it in each repository's settings.
3. Download each private key to a private location outside every repository, and `chmod 600` it.
4. Run `zenchron-engineering auth github-app configure --role <role> --app-id ID --installation-id ID --private-key
   FILE`. This copies the key into the managed home as `github-app-<fingerprint>.pem` (0600).
5. Delete the downloaded original.
6. Check `zenchron-engineering auth github-app status` and the Integrations page. Every configured identity should be
   Available, with no unreachable project.
7. To revoke a role, uninstall its App from the account or organization. The identity becomes unavailable on the next
   check.

Never paste keys or tokens into prompts, issues or logs; the CLI, startup errors and the report print no values.

The managed supervisor strips every `ZENCHRON_GITHUB_` variable from the worker. A worker started outside the managed
installation, including by `./dev.sh`, inherits the shell's environment instead, so do not export App settings in a
shell that starts workers. Keys outside the managed home are then protected only by the sandbox's deny of every home
directory (`confidentialRoots`).

## Compatibility and rollback

- New fields are additive. A `merge_audit` or `delivery` written before this change loads unchanged and has no
  identity fields; the dashboard shows no identity for it. The merge API's request is unchanged and its response only
  gains `merged_by`.
- `agent-runs.json` and `objectives.json` are read with `DisallowUnknownFields`. After the first merge under this
  version, an older binary refuses to load them (fail closed). Rolling back requires restoring pre-upgrade copies of both
  files; keep a backup of the data directory before upgrading. `github-actions.audit.jsonl` is not read by the control
  plane and needs nothing.
- The merge endpoint now needs the GitHub action audit file: a memory-only control plane merges nothing.
- #1017 outbox: `operation_id` is additive; records written before it have none and are never reconciled (check them
  on GitHub as before). The control plane now reads the audit back before each review publication and each
  sync-reviews. An older binary never reads the audit and ignores the field, so a rollback only loses deduplication.
  Published review bodies gain the hidden marker. A legacy binding whose `GET /user` fails now refuses (503) instead of
  publishing without a known author, and a legacy `APPROVE` is published as `COMMENT` instead of answering 409.
- `published_review_ids` on a run is additive. After the first dashboard change request under this version, an older
  binary refuses `agent-runs.json` (`DisallowUnknownFields`); rolling back means restoring the pre-upgrade backup, as
  above.

## Verification

- `go test ./cmd/zenchron -run 'TestGitHubAppRoles|TestGitHubAppTokenIsForgottenAfter401|TestReviewAndIntegrationNeverUsePersonalToken|TestConfigureGitHubAppDefaultRoleIsEngineering|TestManagedGitHubAppRoles|TestLaunchEnvironmentPreservesGitHubAppRoleSettings|TestManagedGitHubAppStatusReportsEachRole|TestManagedWorkerReceivesOnlyExecutionCredentials|TestGitHubCapabilitiesReportEachIdentity|TestGitHubIdentityFailsClosed|TestGitHubAppConfigurationRefusesBeforeCopyingKeys|TestManagedGitHubAppRefusesInvalidLaterRoleBeforeCopyingKeys|TestGitHubIdentityAcceptsAnAppIDWithALeadingZero|TestBrokenOrMissingRoleKeepsEngineeringWorking' -count=1`
  covers:
  - separate token caches per role;
  - re-minting after a 401;
  - personal-token isolation;
  - refusal of partial and shared configuration without values, including leading-zero App and installation IDs;
  - refusal before any key is copied, including a later role's invalid ID or source key;
  - engineering staying available beside an unreadable review key and an unconfigured integration role;
  - the `--role` default;
  - per-role key copying, preservation and status;
  - the prefix strip from the worker environment;
  - the per-identity report: actor, unreachable project, fail-closed states, a key belonging to another App, and no
    secrets in the JSON.
- `go test ./cmd/zenchron -run 'TestReviewPublication|TestLegacyEngineeringReviewBindingNeverApproves|TestRuntimeActorReviewsAreNeverAdmittedAsFeedback|TestAppApprovalDoesNotSatisfyHumanApproval|TestReviewAppApproveTextCreatesNoRemediation|TestActorLoginReusesTheIdentityCacheWithoutHoldingTheTokenLock|TestGitHubAppConfigurationRefusesBeforeCopyingKeys|TestReviewGitHubPullRequest' -count=1`
  covers:
  - review publication through the review identity, the 503 with no engineering write, and the legacy binding that
    never approves;
  - the signed-in operator requirement for `APPROVE` only, and every conflict refusal;
  - the audit fields, the unknown-then-outcome records, and the absence of tokens, keys and response bodies;
  - refusal of runtime actors as feedback and approval, with a forged `COLLABORATOR` association (#68, #198, #232);
  - one cached `GET /app` per App with no lock held across it;
  - leading-zero IDs and the merged check before any key copy.
- `go test ./cmd/zenchron -run 'TestOwnPublishedChangeRequestEchoIsNotSecondFeedback|TestSyncReviewsSkipsOwnPublishedReview|TestFailedRecordingOfOwnChangeRequestLeavesSyncAsFeedbackRoute|TestHumanReviewStageCountsOwnPublishedChangeRequest|TestValidPublishedReviewIDs' -count=1`
  covers the personal-token echo of an own change request delivered twice by webhook and listed by sync-reviews (no
  second feedback, no second pass, no credential-owner attribution), an earlier maintainer review still admitted, the
  review stage during and after remediation, and the load-time bounds of `published_review_ids` (#68 D1).
  `TestFailedRecordingOfOwnChangeRequestLeavesSyncAsFeedbackRoute` covers a publication whose recording fails: no id is
  stored and a later sync imports the review.
- `go test ./cmd/zenchron -run 'TestReviewIntent|TestGitHubPullRequestReview422ExplainsProviderRejection' -count=1`
  covers the outbox against a deterministic fake GitHub: a timeout after GitHub created the review (reconciled, not
  republished), a timeout without one (409 inside the window, then published once), a 5xx after creation (unknown, not
  republished), an unreadable 2xx (id recovered), duplicate ticks sequential and concurrent, the same text as another
  event or case being another decision, a head change (earlier intent settled, never posted or recorded on the new head,
  its echo not imported), crash before and after the write with a restart, a crash remnant, a corrupt audit, the marker
  alone or on another head never correlating, several matches, a legacy actor that cannot be read, and the intent's
  identity fields. The legacy `APPROVE` as `COMMENT` is covered by `TestLegacyEngineeringReviewBindingNeverApproves`.
- `go test ./cmd/zenchron -run 'TestMerge|TestStaleApprovalCannotAuthorizeChangedCandidate|TestDispatchPreflightUsesMergeBoundIdentity|TestGitHubPullRequestMergeRequiresCurrentGovernedState|TestDelegatedMerge|TestOperatorMergeDeliversTheObjective' -count=1`
  covers:
  - merges through the integration identity only, with no engineering repository request, and the 503 with no merge
    through any identity when it is unavailable;
  - the legacy engineering binding when integration is unconfigured;
  - refusal of an integration actor that authored the pull request or is the review or engineering account;
  - a stale human approval and a current review App approval never authorizing the changed head;
  - the audit of every attempt, published by Zenchron or not, its fields and the absence of tokens and response bodies,
    and the identity on `merge_audit` and `delivery.merged_as`;
  - the plan approval preflight against the merge-bound identity, fail closed;
  - the unchanged governed and delegated merge gates.
- `go test ./cmd/zenchron-worker -run 'TestConfidentialRootsCoverHomeAndEveryCheckout|TestProviderEnvironmentInheritsOnlyNamedVariables' -count=1`
  covers the new key paths denied to the sandbox and reserved from repository environments.
- `cd dashboard && npm run test:e2e -- e2e/github-capabilities.spec.ts` covers three identities, a missing review
  identity shown as not configured rather than lacking access, an unreachable repository and a long repository list, at
  1672×941 and 390×844 without horizontal scroll. `e2e/github-reviews.spec.ts` covers the publishing identity in the
  Reviews status line, and the merging identity after a merge. `e2e/objective-v2-live-states.spec.ts` (`Live delivery
  names the merging GitHub identity`) covers it on the Structure card at both sizes without horizontal scroll.
- The existing `TestGitHubApp*`, `TestManagedGitHubApp*` and `TestGitHubCapabilities*` tests are unchanged and pass.
- Not covered by tests; needs the owner's live installations: GitHub attributing actions to the separate Apps, a
  review App's real review, whether App approvals satisfy branch protection, the integration App merging one eligible
  candidate and refusing a changed head, and uninstalling an App to revoke it.
