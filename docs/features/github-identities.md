# GitHub identities

The control plane can hold three purpose-specific GitHub App identities: **engineering** publishes pull requests and
synchronizes issues, **review** will publish reviews, and **integration** will merge exact, governed candidates. Each
role is its own GitHub App, with its own installation, key and token cache. The control plane refuses to start when a
role is partially configured or two roles share an App, installation or key. The Integrations page reports each
identity's actor, permissions, reachable repositories and unreachable projects. This document covers slices S2 and S3:
configuration, separation and reporting. Review publication (S4) and merges (S6) still use the engineering identity.
Binding them to the review and integration identities, and the GitHub action audit, are outstanding.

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
- Not yet built:
  - Review publication and merges are not yet bound to the review and integration identities (S4 and S6).
  - No GitHub action is audited yet. `github-actions.audit.jsonl` lands with the first action that publishes
    through a new identity (S4); this slice performs only reads.
  - Branch pushes still use the worker's own Git credentials.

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
- `go test ./cmd/zenchron-worker -run 'TestConfidentialRootsCoverHomeAndEveryCheckout|TestProviderEnvironmentInheritsOnlyNamedVariables' -count=1`
  covers the new key paths denied to the sandbox and reserved from repository environments.
- `cd dashboard && npm run test:e2e -- e2e/github-capabilities.spec.ts` covers three identities, a missing review
  identity, an unreachable repository and a long repository list, at 1672×941 and 390×844 without horizontal scroll.
- The existing `TestGitHubApp*`, `TestManagedGitHubApp*` and `TestGitHubCapabilities*` tests are unchanged and pass.
- Not covered by tests; needs the owner's live installations: GitHub attributing actions to the separate Apps, and
  uninstalling an App to revoke it.
