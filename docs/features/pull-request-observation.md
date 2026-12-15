# Pull request observation and review subjects

The control plane observes the open pull requests of every GitHub repository an active product links, Zenchron's own
and ones opened outside Zenchron (#1015 B01, B04 by polling). For each pull request it keeps the **review subject** of
the exact revision it last saw (#1013 A02/A03): target branch, head, target tip, merge base and tree, all read from
GitHub by explicit SHA, plus whether a Zenchron run published it. When a subject stops describing the pull request, the
replaced subject is kept with the change that replaced it. Nothing is reviewed, queued or written to GitHub: this is
read-only observation, and Chronwarden (#1038) remains the only judge of whether a subject is current. Its writes
outside its own file are admitting the completed check runs of parked delivery heads to their run (#173), as the
`check_run` webhook does, and handing the required checks that failed on such a head, once, to the remediation a
GitHub change request takes (#1042).

## Feature diagram

```mermaid
sequenceDiagram
  participant BG as controlPlane.runBackground (every minute)
  participant Obs as pullRequestObservationStore.reconcile
  participant Products as productStore (products.json)
  participant Registry as workerRegistry.repositoryOf
  participant Runs as agentRunStore (publishedRunForPullRequest, newestRunForPullRequest, admitCheckRun, routeCheckFailures)
  participant Graph as workGraphStore (externalCheckFinding)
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
  Note over Obs: after every repository: parked delivery heads, with the budget left
  Obs->>Runs: newestRunForPullRequest (published, at the exact head?)
  Obs->>GH: GET /repos/{o}/{r}/commits/{run commit}/check-runs?per_page=100&page=1
  Obs->>Runs: admitCheckRun(run, check) per completed check, as the check_run webhook does
  Obs->>File: write a check-read failure on the pull request (only when it changes)
  Note over Obs: settled heads holding an undecided code failure (#1042)
  Obs->>Runs: hasUndecidedCheckFailure(run, head)
  Obs->>GH: GET /repos/{o}/{r}/branches/{target}, /rules/branches/{target}, /branches/{target}/protection
  Obs->>Runs: routeCheckFailures(creator's current access, run, head, required checks)
  alt WorkGraph run
    Runs->>Graph: externalCheckFinding: one framed finding per candidate for the producers, then reconcileAll
  else standalone run
    Runs->>Runs: recordReviewLocked: one framed change request, requeue within the attempt limit
  end
  Runs->>Runs: check_failure_head = head, one status event naming the outcome (shown in Reviews)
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
- **Parked delivery CI (#173).** After every repository of the tick was listed and observed, the check runs of each
  *parked* delivery head are read again with what is left of the budget, one call each. A head is parked while its pull
  request is open, its subject is resolved for exactly this head and target with no failure other than a check read,
  and the pull request's newest run is published at exactly this commit. A head pushed outside the run, a pull request
  with a newer (remediation) run and standalone pull requests are never read. Unsettled heads (pending checks, none
  yet, or a failed read) are read first and every tick; a settled head (every check run completed and admitted) is read
  again after 10 minutes for reruns and late checks; within each group the least recently read goes first. Completed
  check runs go through `agentRunStore.admitCheckRun`, the admission of the `check_run` webhook: stored on the run
  by check name, a newer result replaces an older one, a failure is written once to the run's event log, and the run's
  status and attempts never change. Admission is idempotent across ticks, restarts and webhook/poll races because it
  happens under the run store's lock against the stored result. Only one page of 100 check runs is read: more is
  recorded as an error and the head never settles. A response naming another commit admits nothing and is recorded as
  an error. A 401 stops the repository; a 403 or 429 stops its check reads for the tick; any other failure is recorded
  on that pull request (`read check runs: …`) and cleared by the next successful read, never clearing a subject
  failure. When each head was last read is kept in memory only; after a restart each parked head is read once more.
- **CI failure remediation (#1042).** Every admitted non-passing check is classified from its conclusion alone and
  the class is written in its error event with what happens next: `failure` is `code_failure`; `cancelled`,
  `skipped` and `stale` are `not_run` (never a pass); `timed_out` and `startup_failure` are `infrastructure`;
  `action_required` is `needs_human`; anything else is `unknown`. No log, title or summary text is read. Only a code
  failure can be routed, and only by this observation, never by the webhook: after the tick's check reads, each parked
  head whose checks all completed (settled) and which holds a code failure without a decision gets one read of its
  target branch's required checks (branch, rulesets, classic protection: 3 calls of the budget). The required checks
  that failed (matched by name, and by app when the rule names one) are routed once per head, under the run
  creator's current repository and worker access: a WorkGraph run adds one finding titled
  `GitHub CI failed on candidate <full SHA>` for its producers through the change-request guards (archived, cancelled,
  merged, older candidate, message limit, full history); a standalone run gets one framed change request, queued only
  when `canRequestChanges` allows another pass (3 attempts, `code.write`, worker online), otherwise nothing is
  written but the reason. Only the check names, quoted and framed as untrusted data with the closing marker escaped, and
  their URL and conclusion reach a prompt. The decision is stored as the run's `check_failure_head` and written as one
  status event, also when nothing is routed: no failed check is required, the creator lost access, the required
  checks are unreadable (a refused read fails closed for a human), or the graph refused. An unreadable access policy,
  a 429 or a GitHub 5xx while reading the required checks defers the decision to the next tick without rereading the
  check runs. A new head starts a new decision; old heads stay history.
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
- **#173, partly**: completed check runs of parked delivery heads are admitted, and required failures routed (above;
  #173 acceptance 5, under owner decision C1's default recorded on #1042's PR). Not covered: durable records of pending
  transitions; legacy commit statuses
  (`/commits/{sha}/status`); a merge done on GitHub reaching the run; polling of new review feedback (reviews still
  arrive by webhook or `syncReviews`). Long waits spend only the observation's GitHub budget, never an engineering
  attempt, but no test asserts that separately.
- **Check identity is the check name**, as for the webhook: two check runs with one name on a commit (a job in two
  workflows, a matrix) keep only the newest result, so an older failure can be hidden by a newer success (#1042 asks
  for exact check identity).
- **#1015 items not addressed**: webhook acceleration and delivery-ID persistence, Dependabot or bot-author handling,
  rate-limit backoff beyond the fixed budget and the per-tick stop on 403/429.
- **#1042, partly**: classification and once-per-head routing of required code failures are done. Not done: known
  flakes and an infrastructure retry by rerunning the exact candidate (#982, needs a GitHub write, owner decision C4);
  missing required checks; bounded, framed log ingestion; a dedicated Reviews badge beyond the event line; routing
  without this observation (a webhook-only control plane never routes); and the H2 re-review and infra-rerun
  demonstrations of its acceptance 2 and 4.

## Verification

- `go test ./cmd/zenchron -run 'TestStandaloneSubject|TestDeliverySubject|TestSubject' -count=1`: subject modes, exact
  head reads, and refusal of each incomplete fact.
- `go test ./cmd/zenchron -run TestObservation -count=1`: first observation, coalescing, head and base changes,
  every transition, delivery only for published runs, per-PR error isolation (oversized and 404 compare), 401/403/500
  keeping records, no closure from an incomplete list, changed repository ID (on a listed pull request and on a closure
  read with an empty list), the per-tick call budget, scope independent of worker liveness, scope following a relink
  and keeping records under an alias of the same repository, no calls without auth, restart, corrupt state, the item cap and the state size bound.
- `go test ./cmd/zenchron -run TestObservation -count=1` also covers parked delivery CI (`github_pull_request_checks_test.go`):
  pending then failed then rerun checks admitted once each with one error event and no status change, the settled
  reread interval, reads only for the run's exact head, only the newest run admitting, restart without duplicates,
  500/401 fail-closed and recovery, 403/429 stopping a repository's reads, a subject failure kept, a partial page never
  settling, one record per check name, and at most 30 calls per tick while a second repository is still listed every
  tick.
- `go test ./cmd/zenchron -run 'TestCheck|TestObservationRoutes|TestObservationDefers' -count=1`: classification and
  required-check matching, a WorkGraph finding routed once (repeat, crash before the decision, frame-closing name), a
  standalone pass queued once and kept across a restart, an exhausted run left to a human without a comment, no
  routing of infrastructure, not-run, unknown, unrequired, other-app or stale results, a revoked creator, no routing
  before every check completed, and deferral (unreadable policy, 502) versus fail-closed (403) required-check reads.
- `go test -race ./cmd/zenchron -run TestObservationAndWebhookAdmitTheSameCheckOnce -count=1`: a webhook delivery and a
  poll of the same check, concurrently, give one record and one event.
