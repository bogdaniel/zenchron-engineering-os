# Pull request observation and review subjects

The control plane observes the open pull requests of every GitHub repository an active product links, Zenchron's own
and ones opened outside Zenchron (#1015 B01, B04 by polling). For each pull request it keeps the **review subject** of
the exact revision it last saw (#1013 A02/A03): target branch, head, target tip, merge base and tree, all read from
GitHub by explicit SHA, plus whether a Zenchron run published it. When a subject stops describing the pull request, the
replaced subject is kept with the change that replaced it. Nothing is reviewed, queued or written to GitHub: this is
read-only observation, and Chronwarden (#1038) remains the only judge of whether a subject is current.

## Feature diagram

```mermaid
sequenceDiagram
  participant BG as controlPlane.runBackground (every minute)
  participant Obs as pullRequestObservationStore.reconcile
  participant Products as productStore (products.json)
  participant Registry as workerRegistry.repositoryOf
  participant Runs as agentRunStore.publishedRunForPullRequest
  participant GH as GitHub REST (read only)
  participant File as pull-request-observations.json
  BG->>Obs: reconcile(ctx), 30 s deadline, 30-call budget
  Obs->>Products: projects linked by active products
  Obs->>Registry: remote of a project with no recorded repository
  Obs->>GH: GET /repos/{o}/{r} (pin GitHub ID, first time only)
  Obs->>File: write scope (repositories, project IDs)
  Obs->>GH: GET /repos/{o}/{r}/pulls?state=open (pagePullRequests, at most 5 pages)
  Obs->>GH: GET /repos/{o}/{r}/branches/{target} (once per target per tick)
  Obs->>Runs: run that published (repository, number)?
  Obs->>GH: GET /repos/{o}/{r}/git/commits/{head}, GET /repos/{o}/{r}/compare/{base}...{head}?per_page=1
  Obs->>GH: GET /repos/{o}/{r}/pulls/{n} for stored open PRs missing from a complete list
  Obs->>File: write records, history and errors of the repository
```

## Behavior

- **Scope.** A repository is observed while an active (not archived) product links one of its projects. The project's
  repository comes from the link record (`access_repositories`) or, failing that, from any registered worker,
  online or not. Once in scope the repository stays in scope until no active product links its projects, so a worker
  going offline or a control-plane restart does not stop observation. Records of a repository that leaves scope are
  deleted. A project whose link now resolves to another remote leaves its old repository and is resolved again, so a
  relink moves observation without an unlink; a project that resolves to no remote (its worker is gone) stays where it
  is. Repositories are keyed by lowercase `github.com/owner/name`; two spellings, or two remotes with one GitHub ID,
  are observed once, and records are kept while their GitHub ID stays in scope under any remote. A project linked by
  an old name of the repository that covers it is resolved again each tick, for one call of the budget.
- **Repository identity.** The GitHub repository ID is pinned with `repositoryID()` when the repository enters scope.
  Every listed pull request, and every pull request read to infer a closure, must target that ID; otherwise the
  repository records an error and no record of it is closed or merged, even when its open list is empty.
  This is trust on first use: it detects a repository later replaced behind the same name, but it does not prove the
  first remote was the repository the product meant.
- **Subject.** `pullRequestSubject` refuses a missing number or repository ID, an invalid target, and any head, target
  tip, tree or merge base that is not a full lowercase 40-hex SHA. The tree must be the tree of the exact head read.
  The compare read uses `per_page=1`; GitHub still returns up to 300 changed files on that page, so a very large
  comparison can exceed the 1 MiB response limit, which fails that pull request only.
- **Mode.** A subject is `delivery` only when a run in live state *published* that pull request
  (`publication: published`); it then records `run_id` and `run_head` (the run's commit) beside the pull request's
  `head`. The host does not compare the two; a difference is Chronwarden's producer-mismatch. Any other pull request
  is `standalone`; a branch name never makes a pull request a delivery. Runs match by remote spelling
  (`sameRepository`), not by the pinned GitHub ID, and archived runs (#744) are not consulted.
- **Changes.** A subject is resolved again only when it is new (`observed`), the target changed (`retargeted`), the
  head changed (`head_changed`), the target tip moved (`base_changed`) or the publishing run changed
  (`producer_changed`). Draft changes (`ready_for_review`, `converted_to_draft`), `closed`, `merged` and
  `reopened` are recorded without resolving. Each record keeps its newest 10 changes; a change that replaced a subject
  keeps that subject.
- **Base moves.** The target tip is read once per target per tick and every pull request on that target whose stored
  base differs is resolved again, within the same budget. `base_changed` records a fact only; it does not mean the
  pull request needs a new review (owner decision C3 is pending).
- **Closure.** A stored open pull request missing from the open list is read once with `GET /pulls/{n}` and recorded
  closed or merged, only when the list was complete and within the budget. An incomplete list (more than 5 pages, or the
  budget spent while listing) never closes anything.
- **Budget and deadline.** Every REST request of a tick spends from one budget of 30 calls (at most 1,800 an hour of
  the shared quota); a tick also stops after 30 s. With GitHub App authentication, minting an installation token is not
  counted: the token is cached until a minute before it expires, so this adds at most one request about once an hour. A change the budget cannot pay for stays pending until a later tick.
  Each tick starts at the next repository, and pull requests whose last resolution failed go last, so neither one
  repository nor one failing pull request starves the others. There are no conditional requests and no `Retry-After`
  handling.
- **Errors.** A failure of one pull request (an oversized or 404 compare, a missing target branch) is recorded on that
  pull request and the others continue. A failure to list, a 401 (revoked token or uninstalled App), or a changed
  repository ID records an error on the repository and stops it for the tick: existing records are kept as they were,
  nothing is marked closed, and the next tick retries. Without GitHub authentication the observation makes no calls.
- **Persistence.** One file, `pull-request-observations.json` (version 1, unknown fields, wrong version, invalid keys
  or states, and states over the limits refuse startup). At most 20 repositories, 500 pull requests, 10 history entries
  and 255-byte errors; a full state is far below the 16 MiB state limit (checked by a test). A new pull request beyond
  500 evicts the closed or merged record observed longest ago, and is otherwise refused with an error on its repository.
  Each repository's outcome is one atomic write; memory changes only after the write succeeds.
- **Concurrency.** The store lock is never held during GitHub I/O or while calling the product or run store; those take
  their own locks with the store lock released.
- **Restart.** The file is the cursor: each tick lists the open pull requests in full, so a restart resumes by comparing
  them with the stored subjects and resolves nothing that did not change.
- **Public API.** `GET /api/v1/projects/{id}/pull-requests` now also returns `base.repo.id` (additive). No new endpoint.

## Decisions and assumptions

- Polling is the authority (#1003 §3: no public webhook endpoint). No `pull_request` webhook handling and no wake
  channel are added; latency is up to one tick.
- No eligibility, fork, author or source fields are persisted: nothing reads them yet. Eligibility (owner decisions
  C4-C6) is left to the first consumer (#1044/#1028).
- The existing on-demand readers stay read-only projections of GitHub, not second observers: `pullRequestStatus` and
  `syncReviews` (run admission), `pullRequestHistory` (reports, sharing the pager `pagePullRequests`) and
  `listGitHubPullRequests` (review workspace).

## Not done

- **Dashboard surface** (owner decision C7): no page shows observations yet, so per AGENTS.md §7.1 this capability is
  not done. No API exposes the records either.
- **Deferred subject fields of #1013**: the integration subject, workflow and policy versions, and rejecting a subject
  with missing required intent. Retrospective subjects (Slice 5, D11) and the mapping to `internal/chronwarden.Subject`
  (Slice 4, after #1053) are not implemented.
- **#173** (re-polling parked run PRs for checks) is **not** covered: an unchanged head is not re-read, so checks that
  complete later are not observed. #173 must extend this poller rather than add another.
- **#1015 items not addressed**: webhook acceleration and delivery-ID persistence, Dependabot or bot-author handling,
  rate-limit backoff beyond the fixed budget, and CI check observation (#1042).

## Verification

- `go test ./cmd/zenchron -run 'TestStandaloneSubject|TestDeliverySubject|TestSubject' -count=1`: subject modes, exact
  head reads, and refusal of each incomplete fact.
- `go test ./cmd/zenchron -run TestObservation -count=1`: first observation, coalescing, head and base changes,
  every transition, delivery only for published runs, per-PR error isolation (oversized and 404 compare), 401/403/500
  keeping records, no closure from an incomplete list, changed repository ID (on a listed pull request and on a closure
  read with an empty list), the per-tick call budget, scope independent of worker liveness, scope following a relink
  and keeping records under an alias of the same repository, no calls without auth, restart, corrupt state, the item cap and the state size bound.
