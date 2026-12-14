# GitHub capabilities

Zenchron reports, per capability, whether its GitHub credential lets it act on GitHub. It refuses to start a delivery
that GitHub verifiably cannot publish, merge or verify (#720), instead of discovering a missing permission at merge
time after planning, execution, review and publication have run.

## Feature diagram

```mermaid
flowchart LR
  Page[Integrations page: GitHubCapabilitiesPanel.tsx] -->|GET /api/v1/system/github-capabilities| Handler[github_capabilities.go]
  Approve[Plan approval: POST /api/v1/objectives/{id}/plans/{revision}/approve] --> Preflight[registry.dispatchPreflight]
  Preflight -->|integration App configured: merge needs, unknown refuses| IntegrationReport[integration capabilityReport]
  Handler --> Report[capabilities]
  Preflight --> Report
  Report -->|GitHub App: JWT, cached 5 minutes| GitHub[GET /app/installations/{id}: permissions, repository_selection, html_url]
  Report -->|personal token or no credential| Unknown[every capability unknown, with why]
  Handler -->|per role: GET /app, GET /installation/repositories| Identities[identities: see github-identities.md]
  Preflight -->|a needed capability unavailable| Refuse[409 naming each missing permission and the installation settings]
```

## Behavior

- `GET /api/v1/system/github-capabilities` (local or signed-in operator) returns:
  - the authentication method;
  - for a GitHub App, the installation's repository selection and settings URL;
  - one entry per capability.

  The capabilities and the permission each needs:

  | Capability | Needs |
  |---|---|
  | Repository access | Contents: Read |
  | Repository publication and merge | Contents: Read & write |
  | Issue synchronization | Issues: Read & write |
  | Pull request management | Pull requests: Read & write |
  | CI verification | Checks: Read |
  | Commit status verification | Commit statuses: Read |
  | Workflow file modification | Workflows: Read & write, only when a change edits `.github/workflows` |
- Each capability is in one of three states:
  - `verified`: GitHub reports the permission at the needed level or higher.
  - `unavailable`: GitHub reports it missing or lower. The detail names what to grant and that the installation must
    accept it.
  - `unknown`: no credential, a personal access token (whose permissions cannot be read), or GitHub did not answer.
    The detail says which.
- Only the App's JWT is used to read the installation. No token, key or JWT appears in the report. Nothing is requested
  beyond what the App already has.
- Plan approval checks the capabilities governed delivery needs: repository access, publication and merge, pull
  requests, CI verification and commit statuses. When any is `unavailable`, approval answers 409 before anything is
  dispatched, naming each missing permission and the installation's settings URL. `unknown` does not refuse; GitHub's
  own answer is reported when the action runs. When an integration App is configured, merges are bound to it, so the
  merge capability is checked there instead: every integration permission must be verified (an unknown one refuses),
  and engineering's Contents: Read & write is not required ([GitHub identities](github-identities.md)).
- The Integrations page shows each capability with its state, the explanation for any capability that is not
  verified, and a link to the installation's GitHub settings.
- The report also lists every control-plane identity (engineering, review, integration) with its actor, permissions
  and reach. See [GitHub identities](github-identities.md). The top-level fields remain the engineering identity's.

## Verification

- `go test ./cmd/zenchron -run 'TestGitHubCapabilities|TestPlanApprovalRefusesWhenTheApp|TestPlanApprovalProceeds' -count=1`
  covers:
  - no credential and a personal token reported unknown;
  - App permissions reported as verified and unavailable, with the settings URL;
  - no credential in the report;
  - the five-minute cache;
  - plan approval refused, with no run queued, when Checks is missing;
  - approval going ahead, with every capability unknown, when GitHub cannot report the permissions, and that failure
    remembered for 30 seconds.
- `cd dashboard && npm run test:e2e -- e2e/github-capabilities.spec.ts` covers:
  - the panel with no credential at 1672×941 and 390×844, without horizontal scroll;
  - a missing Checks permission with its explanation and the settings link.
