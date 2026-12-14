# GitHub identities

The control plane can hold three purpose-specific GitHub App identities: **engineering** publishes pull requests and
synchronizes issues, **review** will publish reviews, and **integration** will merge exact, governed candidates. Each
role is its own GitHub App, with its own installation, key and token cache. The control plane refuses to start when a
role is partially configured or two roles share an App, installation or key. The Integrations page reports each
identity's actor, permissions, reachable repositories and unreachable projects. Review publication is bound to the
review identity, refuses producer/reviewer conflicts and is audited in `github-actions.audit.jsonl`; Zenchron's own
App identities are never admitted as feedback or human approval. This document covers slices S2, S3 and S4. Merges
(S6) still use the engineering identity, and automated verdict publication (S5) is outstanding.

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
  Reviews[Reviews page: reviewsView.ts] -->|POST /api/v1/projects/ID/pull-requests/N/reviews with head_sha, signed-in operator| Publish[github_review_publication.go]
  Publish -->|review role configured| ReviewApp[githubReview: actor from cached GET /app]
  Publish -->|review role unconfigured: COMMENT or REQUEST_CHANGES only| Legacy[github: engineering legacy binding]
  Publish -->|no session, APPROVE without review App, unavailable identity, moved head, conflict| Refused[403, 409 or 503, nothing sent]
  ReviewApp -->|POST /repos/O/R/pulls/N/reviews commit_id = head_sha| GitHub[(GitHub)]
  Legacy -->|POST /repos/O/R/pulls/N/reviews commit_id = head_sha| GitHub
  Publish -->|unknown before the POST, then the outcome, refusals too| Audit[(github-actions.audit.jsonl)]
  Webhook[POST /api/v1/github/webhook, sync-reviews, merge, PR status] -->|runtimeActors: every configured App actor| Actors[github_runtime_actors.go]
  Actors -->|own identity: never feedback or human approval| Admission[admitPullRequestReview, applyReviewCommentEvent, syncReviews, humanReviewStage, hasCurrentApproval]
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
    installation ID or a private key (compared by public-key fingerprint, so a copied key is caught). The message names
    the roles, never a value.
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
  - `APPROVE` is published only through a configured review identity. The legacy binding refuses it with 409.
  - A signed-in operator is required, as for merges. A process on the loopback port without a session, such as an agent,
    gets 403.
  - Conflicts, with a review identity configured, answer 409: its actor authored the pull request, or it is the same
    account as the engineering identity (an unconfirmable engineering identity answers 503). Under either binding, an
    operator who started the run or authorized publishing the candidate head cannot approve it.
  - The review is bound to the exact head (`commit_id`). Only the legacy binding records a self-authored change
    request as a comment, as GitHub requires.
  - The response's `published_by` names the role and actor login; the Reviews status line repeats it.
- Audit: `github-actions.audit.jsonl` in the control plane's data directory is append-only (0600), written through the
  access audit's writer. Each record has `time`, `actor` (the signed-in operator), `role`, `app_id`,
  `actor_login`, `installation_id`, `operation`, `repository`, `number`, `candidate_sha`, `authorization`,
  `outcome` (`succeeded`, `refused`, `failed` or `unknown`), `object_id` (GitHub's review ID) and `reason`. It never
  holds a token, JWT, key path, review body or GitHub response body. An `unknown` record is written before the POST; if
  it cannot be written, nothing is published. An `unknown` record with no later record is an interrupted publication to
  check on GitHub. A memory-only control plane has no audit file and publishes no review.
- Self-feedback: reviews and inline comments by any configured App identity's actor are refused as feedback in
  `admitPullRequestReview` (webhook and sync), `applyReviewCommentEvent`, `syncReviews`, all three
  `humanReviewStage` checks and `hasCurrentApproval`, on top of `author_association`. A bot approval never counts as
  a human approval or clears a pending human re-review (#198); a bot change request still blocks the merge through
  `outstandingChangeRequest`. If a configured App's login cannot be read, every `[bot]` account is refused. A
  personal token's owner is a person and is not treated as a runtime actor.
- Not yet built:
  - Merges are not yet bound to the integration identity, and merges are not yet audited (S6).
  - Automated verdict publication with an outbox and reconciliation (#1017, S5).
  - Live Reviews does not offer `APPROVE`; only the API accepts it.
  - Branch pushes still use the worker's own Git credentials.

## Assumptions

These owner decisions are applied as stated:

1. When the review role is not configured, operator reviews (`COMMENT` and `REQUEST_CHANGES`) keep using the
   engineering identity as a visible, audited `engineering (legacy)` binding, so existing installations keep working.
   Once the role is configured there is no fallback: a failure answers 503 and nothing is sent through another identity.
   The same rule will apply to governed merges and the integration role in S6.
2. `APPROVE` is only ever published through a configured review identity, never through the engineering or legacy
   binding, and never on a pull request the review actor authored.
3. Automated verdict publication with an outbox and reconciliation (#1017 S5) is out of scope.

Interpretation made here: "a run whose producer is the requesting reviewer" is read as the signed-in operator who
started the run or authorized publishing its candidate head. That operator may still comment or request changes, which
is the normal remediation loop, but may not approve.

## Setup

Create one GitHub App per role. Give each App only its role's permissions and nothing else: no Administration,
Secrets or Workflows.

| Permission | Engineering | Review | Integration |
|---|---|---|---|
| Contents | Read and write | Read | Read and write |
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

## Verification

- `go test ./cmd/zenchron -run 'TestGitHubAppRoles|TestGitHubAppTokenIsForgottenAfter401|TestReviewAndIntegrationNeverUsePersonalToken|TestConfigureGitHubAppDefaultRoleIsEngineering|TestManagedGitHubAppRoles|TestLaunchEnvironmentPreservesGitHubAppRoleSettings|TestManagedGitHubAppStatusReportsEachRole|TestManagedWorkerReceivesOnlyExecutionCredentials|TestGitHubCapabilitiesReportEachIdentity|TestGitHubIdentityFailsClosed' -count=1`
  covers:
  - separate token caches per role;
  - re-minting after a 401;
  - personal-token isolation;
  - refusal of partial and shared configuration without values;
  - the `--role` default;
  - per-role key copying, preservation and status;
  - the prefix strip from the worker environment;
  - the per-identity report: actor, unreachable project, fail-closed states, a key belonging to another App, and no
    secrets in the JSON.
- `go test ./cmd/zenchron -run 'TestReviewPublication|TestLegacyEngineeringReviewBindingNeverApproves|TestRuntimeActorReviewsAreNeverAdmittedAsFeedback|TestAppApprovalDoesNotSatisfyHumanApproval|TestReviewAppApproveTextCreatesNoRemediation|TestActorLoginReusesTheIdentityCacheWithoutHoldingTheTokenLock|TestGitHubAppConfigurationRefusesBeforeCopyingKeys|TestReviewGitHubPullRequest' -count=1`
  covers:
  - review publication through the review identity, the 503 with no engineering write, and the legacy binding that
    never approves;
  - the signed-in operator requirement and every conflict refusal;
  - the audit fields, the unknown-then-outcome records, and the absence of tokens, keys and response bodies;
  - refusal of runtime actors as feedback and approval, with a forged `COLLABORATOR` association (#68, #198, #232);
  - one cached `GET /app` per App with no lock held across it;
  - leading-zero IDs and the merged check before any key copy.
- `go test ./cmd/zenchron-worker -run 'TestConfidentialRootsCoverHomeAndEveryCheckout|TestProviderEnvironmentInheritsOnlyNamedVariables' -count=1`
  covers the new key paths denied to the sandbox and reserved from repository environments.
- `cd dashboard && npm run test:e2e -- e2e/github-capabilities.spec.ts` covers three identities, a missing review
  identity shown as not configured rather than lacking access, an unreachable repository and a long repository list, at
  1672×941 and 390×844 without horizontal scroll. `e2e/github-reviews.spec.ts` covers the publishing identity in the
  Reviews status line.
- The existing `TestGitHubApp*`, `TestManagedGitHubApp*` and `TestGitHubCapabilities*` tests are unchanged and pass.
- Not covered by tests; needs the owner's live installations: GitHub attributing actions to the separate Apps, a
  review App's real review, whether App approvals satisfy branch protection, and uninstalling an App to revoke it.
