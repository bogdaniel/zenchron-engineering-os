# Issue to pull request

A user picks a GitHub issue and an agent profile; Zenchron runs the installed Codex CLI or Claude Code CLI in an
isolated Git worktree on the project's worker, verifies and commits a candidate, then waits for a person to authorize
publishing that exact commit. Only the authorized publish-only pass pushes the run branch; the control plane then
opens a pull request that closes the issue. Execution completion never implies publication.

## Feature diagram

```mermaid
sequenceDiagram
  actor User
  participant UI as Dashboard (Agents, Reviews)
  participant API as Control plane
  participant Store as agent-runs.json + events
  participant GH as GitHub API
  participant Worker as zenchron-worker
  participant Tree as Run worktree
  participant CLI as Codex or Claude Code CLI
  participant Remote as GitHub Git remote
  User->>UI: Agents > Run Agent: choose project and GitHub issue
  UI->>API: GET /api/v1/projects/{id}/issues, GET /api/v1/workers
  UI->>API: POST /api/v1/agent-runs {agent_id, project_id, issue_number}
  API->>GH: GET issue and comments
  API->>Store: Queue run with issue snapshot, profile snapshot, run branch
  Worker->>API: PUT /api/v1/workers/{id}/heartbeat (projects, providers)
  Worker->>API: POST /api/v1/workers/{id}/agent-runs/claim
  API->>Store: Lease attempt N to the assigned worker
  API-->>Worker: Prompt with issue text, profile, branch, base branch
  Worker->>Tree: git worktree add + git worktree lock
  opt Retry after a branch was published
    Worker->>Remote: Fetch the published run branch
    Worker->>Tree: Preserve a divergent local tip on a recovery branch
    Worker->>Tree: Reset the run branch to the published tip
  end
  Worker->>CLI: Start in worktree, prompt on stdin, own process group
  loop every 2 seconds
    CLI-->>Worker: JSON event lines
    Worker->>API: POST .../agent-runs/{run}/progress (redacted events)
    Note over Worker: Keep the in-flight batch intact; overflow drops oldest unsent events
    API->>Store: Renew lease, append events
    API-->>Worker: cancel_requested
  end
  Worker->>Tree: Collect bounded diff with worker-safe Git environment
  Worker->>Tree: git add + commit on the run branch
  Worker->>Tree: Run configured verification commands
  Worker->>API: PUT .../agent-runs/{run} (candidate, commits, verification, usage)
  API->>Store: Persist candidate and await human authorization
  User->>UI: Review exact candidate and authorize publication
  UI->>API: POST .../agent-runs/{run}/publish {candidate_sha}
  API->>Store: Persist actor, time, attempt and exact authorized SHA
  API->>Worker: Queue publish-only pass bound to authorized SHA
  Worker->>Tree: Recheck candidate and run configured verification
  Worker->>Remote: Push the exact authorized commit
  Worker->>API: PUT .../agent-runs/{run} (branch-pushed evidence)
  API->>GH: Find or create pull request for exact candidate SHA
  GH-->>API: Return pull-request head SHA
  alt Returned head matches the authorized candidate
    API->>Store: Persist publication and pull-request identity
  else Newly created head mismatches
    API->>GH: PATCH /repos/{owner}/{repo}/pulls/{number} {state: closed}
    API->>Store: Record pull-request creation failure
  end
  User->>UI: Reviews > Local branches > Evidence, Code changes
  UI->>API: GET /api/v1/agent-runs, .../events, .../diff, .../pull-request
  User->>UI: Retry failed PR creation or import change requests
  alt Retry failed PR creation
    UI->>API: POST .../publish {candidate_sha}
    API-->>UI: 2xx; show success without parsing a body
  else Import change requests
    UI->>API: POST .../sync-reviews
    API-->>UI: {imported}; validate response and refresh runs
  end
  User->>UI: Request changes
  UI->>API: POST .../request-changes
  API->>Store: Requeue the same run and branch with the feedback
```

## Run lifecycle

```mermaid
stateDiagram-v2
  [*] --> queued: run created
  queued --> running: assigned worker claims (attempt +1)
  queued --> cancelled: cancelled before claim
  running --> succeeded: provider finished, verification not failed
  running --> failed: provider error, limit reached, or verification failed
  running --> cancelled: cancellation requested
  running --> queued: lease expired or control plane restarted (attempts < 3)
  running --> failed: lease expired on the third attempt
  succeeded --> queued: change request (attempts < 3)
  failed --> queued: change request on a run with a diff (attempts < 3)
  cancelled --> queued: change request on a run with a diff (attempts < 3)
  succeeded --> queued: human authorizes exact candidate; publish-only pass
  succeeded --> [*]
  failed --> [*]
  cancelled --> [*]
```

Three values are kept apart on every run:

- `status` is the lifecycle state above.
- `verification` is `passed`, `failed`, `not_configured`, or empty when verification did not run.
- `publication` is `awaiting_authorization`, `published`, `push_failed`, `pull_request_failed`, `no_changes`, or empty
  when publication is not configured or no publication outcome is recorded.

`termination_reason` says why the last attempt ended: `completed`, `provider_exit`, `wall_clock_timeout`,
`inactivity_timeout`, `tool_timeout`, `cancelled`, `lease_lost`, `verification_failed`, or `worker_error`. A provider
that exits successfully is therefore not reported as delivered work unless verification and publication say so.

## Behavior

- Issue batches (#268): `POST /api/v1/issue-batches` with one agent profile, one online checkout and 1 to 20 distinct
  issue numbers queues one ordinary governed run per issue, each carrying the batch id. Every issue is checked first
  (exists, is not a pull request, written by an owner, member or collaborator), so one bad issue queues nothing. The
  existing worker concurrency limit decides how many run at once. `GET /api/v1/issue-batches/{id}` reports per-issue
  run status, pull request links and counts by status. Batch runs are asked for the same typed handoff WorkGraph
  producers give; a run that succeeds without one is shown as needing a handoff and not counted as delivered. A
  finished batch enters governed review, integration and merge through
  [Governed issue fleet](governed-issue-fleet.md) (#723).
- The batch request may carry `id`, 32 hex characters that become the batch id (#937); each run id is derived from it
  and the issue number. Repeating the request with the same `id`, agent, checkout and set of issues returns the same
  batch and queues nothing; any other request under that `id` answers `409`. A batch's runs are saved in one write, all
  of them or none, so a refusal or a restart never leaves part of a batch queued. The batch stays whole, for its status,
  repeats and admission, after its runs are archived; runs archived before the archive index recorded their batch are
  not listed. The dashboard keeps one `id` per unchanged batch until it is accepted or
  refused with `409`. The answer to a repeated batch keeps the `201` status and adds `"replayed": true`, and the panel
  says that nothing new was queued. Verify with `go test ./cmd/zenchron -run 'TestIssueBatchSubmissionIsIdempotent|TestIssueBatchIsStoredWholeOrNotAtAll' -count=1`.
- A run is bound to one project, which is one worker's checkout. It waits in the queue until that worker reports the
  profile's provider as installed and signed in.
- A run can be started only from an issue written by a repository owner, member, or collaborator; an issue from
  anyone else is refused, because its text becomes the agent's task. The title, body, labels, and comments from owners,
  members, and collaborators are snapshotted when the run is created. Comment reads include the newest 100 comments;
  the context marks when older comments or other content were omitted to fit its limit. Comments from anyone else are
  not sent to the agent.
- Each run has its own branch `zenchron/agent-run/<run id>` and its own worktree. The worker refuses any other branch
  name, so two runs never share files and a run cannot push to another branch.
- The provider process gets the prompt on stdin. Codex runs under a permission profile built by the worker: the
  worktree is writable (read-only when the profile lacks `code.write`), the temporary directory is writable, network
  access is off, and home directories, mounted volumes, every checkout the worker serves, and the other runs'
  worktrees are unreadable, including ones created after the run started; operator-listed read paths are re-allowed.
  The agent runs Git against a read-only copy of only its run and base branches, and npm against a read-only
  offline cache (see [Isolated Git worktrees](isolated-worktrees.md)). Codex is reported ready only after a self-test
  of that sandbox at worker start. Claude Code runs
  without user settings or MCP servers and with file tools only, unless the profile has both `code.write` and
  `tests.run`, the worker runs on macOS with Seatbelt, and Claude Code's sandbox self-test passed after the worker
  started (it runs after detection; until it passes, and after it fails until the worker restarts, runs get no Bash):
  then it also gets Bash, forced into Claude Code's sandbox with
  the same rules, which refuses commands that cannot be sandboxed and refuses to start without a working sandbox.
  [Worker enrollment and project access](worker-enrollment-and-project-access.md) states the boundary by provider
  and operating system.
- Every provider and every verification command starts through the attempt's exclusive claim on the worktree and
  under `zenchron-worker guard`, which records every process the command starts. When the provider exits, when the
  run is cancelled, or when the worker process dies for any reason, the guard stops them all, including tool commands
  Codex starts as their own session. A new attempt first stops whatever an earlier attempt left and fails instead of
  running beside it, so two attempts never write the same worktree.
- Claude Code hooks are disabled for every run, and the worker's own Git commands run with Git hooks disabled, because
  a hook can be a script in the worktree that would run outside the sandbox. After the provider exits, Git staging,
  diff, and commit commands use the provider environment allowlist, disable filesystem-monitor hooks, and exclude
  nested repository status from collected diffs. Provider and verification processes
  inherit only a fixed list of variables (path, home, locale, temporary directory, proxy and certificate settings,
  CLI configuration directories) plus the operator's per-repository `environment`; tokens in the developer's shell
  and provider API keys never reach them, so a subscription sign-in is never replaced by API billing.
- The profile's model is passed to the CLI; the model name `default` leaves the choice to the CLI's own configuration.
- Events and the final message are redacted for known credential formats, the worker token, and local absolute paths,
  and bounded: 1,000 bytes per event, 300 stored events per run, 20,000 bytes of final output. The worker buffers at
  most 200 progress events; while a batch is being sent, overflow drops only the oldest events waiting behind it, so
  a failed report can retry its intact batch.
- A successful execution with changes is committed and verified, then remains a candidate until that exact commit is
  authorized: by a person directly, or by a delegate acting under an active product delivery delegation for the
  repository (`as_delegate`), recorded as `by: delegate:<name>` with `delegated_by: <person>`. A failed verification keeps the commit on the local branch and publishes nothing. The publish-only
  pass requires a clean worktree, checks out and rechecks the exact candidate SHA, and runs configured verification
  before pushing it. Without configured commands verification is `not_configured`; whoever authorizes publication sees that
  recorded state first. If a publish-only result omits execution result, usage, or provider version, the
  control plane preserves the values already recorded for the execution instead of replacing them with empty data.
  When it checks out a different authorized SHA, the worker restores the run branch after verification and before push;
  failed verification attempts restoration without resetting or discarding changed files.
- Before a later attempt on a pull-request run, the worker fetches the published run branch. If verification left a
  divergent local commit, it preserves that commit on a local recovery branch before resetting the run branch to the
  published tip. A dirty worktree fails closed, so recovery never discards uncommitted changes. Reconciliation acquires
  the Git worktree lock first, bounds remote operations by the Git-stage deadline, and can use the owner's SSH agent
  without exposing provider API keys or worker bearer credentials.
- The control plane creates the pull request with its GitHub credential only after the exact candidate was authorized
  (directly or by a delegate) and the worker pushed the exact candidate. It is titled after the issue and ends with `Closes #<issue>`. Creation reuses an existing
  pull request for the same branch and base only when GitHub reports the authorized candidate SHA as its head.
  An open PR with another head fails closed; a closed PR for an older candidate is skipped so the current candidate can
  receive a new PR. If branch movement causes a newly created PR to return another head, the control plane closes it
  through the Pull Requests API and reports creation failure; if closing fails, it records that failure instead of
  treating the mismatched PR as delivered. The run evidence identifies the possibly open PR and tells the operator to
  close it before retrying. A same-candidate PR remains reusable after an uncertain GitHub response. If GitHub fails
  after the push, `POST /api/v1/agent-runs/{id}/publish` retries without duplicating the matching PR or reopening a
  closed PR.
- A change request from the dashboard, one delivered by a [GitHub webhook](github-webhooks.md), or one imported
  from GitHub with `sync-reviews`, queues another attempt on the
  same branch and worktree. The new candidate remains local until its exact SHA is authorized, directly or by a delegate; the next
  publish-only pass updates the existing pull request. A run has at most three execution attempts; a run with an
  existing PR can use one additional publish-only claim after a changed candidate is explicitly authorized. When
  several change requests are imported at once, all are kept and the newest queues the attempt.
- Evidence actions validate the `sync-reviews` response before showing the imported count. Publication retry is a
  success on any 2xx response and does not depend on a response body.
- The worker retries delivering a result up to four times after a connection or server error, so a finished run is
  not repeated because one request failed. It stops an attempt when the control plane answers a progress report with
  conflict, unauthorized, forbidden, or not found, and never pushes from an attempt that lost its lease.
- Cancelling a running run stops the provider's whole process group and keeps the partial diff. Cancelled and
  interrupted worktrees are never deleted automatically.
- If the control plane restarts or a worker disappears, the attempt's lease lapses, the run is queued again, and the
  old attempt can no longer report or finish. The next attempt continues in the same worktree.

## Dashboard

A local address opens in Mock mode. Choose Live in the sidebar, or add `?mode=live` before the `#` (for example
`http://127.0.0.1:4173/?mode=live#reviews`), to see the control plane's real data on every page; any other host starts
in Live.

- **Agents > Run Agent.** The queue dialog lists the selected project's open GitHub issues; choosing one makes the prompt
  optional and states that the pull request will close the issue. The project line and the note under it say whether
  the project's worker reports the agent profile's CLI as installed and signed in. Until it does, "Queue run" is
  disabled for a CLI profile and the note says to sign in on the worker and restart it.
  If the issue list cannot be loaded the dialog says so and a prompt-only run is still possible.
- **Reviews > Local branches > Evidence.** For the selected run: issue link, provider and version, worker, branch,
  base and result commits, execution result, verification, publication, pull-request link, reported usage, the pull
  request's check runs, every attempt, and the event log, which refreshes every two seconds while the run is active.
  This view labels authorization only for direct runs; graph-bound publication authority is shown with its exact
  candidate, graph revision, and plan contract in the Objective Delivery Report.
  Loading, failure, and empty states are shown per section. At desktop width the evidence scrolls inside the detail
  pane's tab area. On a phone-sized screen (760px wide or less) the evidence is laid out at its full length and the
  whole detail pane scrolls instead, so the pane's full height (about 630px at 390×844) shows evidence; the event log
  keeps its own scroll area of at most 260px, as on desktop.
- **Reviews > Local branches > Code changes / Conversations** are unchanged: the stored diff, comments, request
  changes, and cancel. The Local branches queue exists in Live only; the Mock fixtures hold no agent runs.

- **Agents > Run Agent > Create a new issue.** Creates a GitHub issue from a title and description and selects it for
  the run.
- **Integrations and Settings.** The Local workers card lists which coding CLIs are ready on online workers.
- **Evidence actions.** "Import change requests from GitHub" on a run with a pull request, and "Retry pull request"
  when the branch was pushed but GitHub did not create the pull request. Both report the outcome in place.

## API

| Method and path | Purpose |
|---|---|
| `GET /api/v1/projects/{id}/issues` | Open issues of a project's repository |
| `POST /api/v1/projects/{id}/issues` | Create an issue `{title, body}` |
| `GET /api/v1/workers` | Workers with `providers: [{id, version, ready}]` |
| `POST /api/v1/agent-runs` | Start a run `{agent_id, project_id, issue_number?, prompt?}` |
| `GET /api/v1/agent-runs` | Runs with status, verification, publication, commits, attempt log |
| `GET /api/v1/agent-runs/{id}/events?after=<sequence>` | Bounded execution events |
| `GET /api/v1/agent-runs/{id}/diff` | Stored branch diff |
| `GET /api/v1/agent-runs/{id}/pull-request` | Live pull-request state, check runs, and reviews |
| `POST /api/v1/agent-runs/{id}/cancel` | Cancel a queued or running run |
| `POST /api/v1/agent-runs/{id}/request-changes` | Queue a follow-up attempt with feedback |
| `POST /api/v1/agent-runs/{id}/sync-reviews` | Import change requests submitted on GitHub |
| `POST /api/v1/github/webhook` | Signed GitHub deliveries for reviews and check runs |
| `POST /api/v1/agent-runs/{id}/publish` | Authorize the exact candidate SHA for publication or retry PR creation after a GitHub failure |

Agent profiles select a CLI with `provider` set to `codex-cli` or `claude-code`. A profile with any other provider
value can be saved but not run: `POST /api/v1/agent-runs` refuses it with `409`. The CLI process runner is the only
execution implementation.

## Setup

1. **Control plane GitHub access.** Set GitHub App credentials or `ZENCHRON_GITHUB_TOKEN` as described in
   [GitHub issue sync and pull-request reviews](github-review-sync.md). It needs Issues and Pull requests write access.
   Without it runs still execute and commit locally but are not published.
2. **CLIs on the worker machine.** Install and sign in to the ones you want: `codex login` and `claude auth login`.
   Check with `codex login status` and `claude auth status`. The worker detects them at startup; restart it after
   installing or signing in.
3. **Git push access.** The worker pushes with the workstation's own Git credentials for the checkout's `origin`.
4. **Worker configuration.** Point `ZENCHRON_WORKER_CONFIG` at a JSON file. It is the worker's repository allowlist and
   the only source of verification commands:

   ```json
   {
     "repositories": {
       "github.com/acme/api": {
         "verify": [["go", "vet", "./..."], ["go", "test", "./...", "-count=1"]]
       }
     }
   }
   ```

   An optional `"environment": {"GOCACHE": "/tmp/zenchron-gocache"}` beside `verify` is added to the provider and
   verification processes. Use it for tool caches a sandboxed agent must be able to write; it cannot set worker,
   GitHub, or provider API-key variables. An optional `"read_paths": ["/Users/dev/go/pkg/mod"]` lists absolute paths
   both provider sandboxes may read in addition to the worktree, for dependency caches in the home directory. An
   optional `"verification_vm": {"image": "<image directory>"}` runs the `verify` commands in a network-less VM on
   Apple silicon instead of the host (see [Verification-only VM](../architecture/verification-vm.md)).

   Commands are argument lists run in the worktree without a shell. Without this file the worker serves every checkout
   under `ZENCHRON_PROJECTS_ROOT` and reports verification as `not_configured`.
5. **Start the worker** with `ZENCHRON_PROJECTS_ROOT` set to a checkout or a directory of checkouts.

Worker settings:

| Variable | Default | Meaning |
|---|---|---|
| `ZENCHRON_WORKER_CONFIG` | unset | Repository allowlist and verification commands |
| `ZENCHRON_RUN_TIMEOUT` | `2h` | Wall-clock limit for one provider execution |
| `ZENCHRON_RUN_INACTIVITY_TIMEOUT` | `15m` | Longest silence while no tool is running |
| `ZENCHRON_RUN_TOOL_TIMEOUT` | `45m` | Longest silence while a provider-started tool is running |
| `ZENCHRON_VERIFY_TIMEOUT` | `30m` | Limit for all verification commands together |
| `ZENCHRON_WORKTREES_ROOT` | `/Library/Caches/zenchron-<uid>/worktrees` (macOS), `/var/tmp/zenchron-<uid>/worktrees` | Where run worktrees are created; must be outside home directories and checkouts |

`zenchron-worker cleanup-worktrees` removes run worktrees that are not locked by a running attempt and contain no
modified or untracked files. Run branches and their commits stay.

## Recovery and troubleshooting

| Symptom | Cause and action |
|---|---|
| Run stays `queued` | The assigned worker is offline or does not report the provider as ready. Check `GET /api/v1/workers`; sign in to the CLI and restart the worker. |
| `failed` with `inactivity_timeout` or `tool_timeout` | The provider was silent past the limit. Raise the limit or request changes; the partial work is in the worktree. |
| `failed` with `verification_failed` | Read the `verification` events for the failing command's output. Request changes to let the agent fix it. |
| `publication` is `awaiting_authorization` | Review the exact candidate SHA and verification evidence in Reviews or Objective Workspace, then authorize it from the dashboard. |
| `publication` is `push_failed` | The workstation could not push the authorized candidate to `origin`. Fix Git credentials, then retry the exact authorized publication. |
| `publication` is `pull_request_failed` | The branch is on GitHub and prior human authority is recorded. Retry PR creation from the dashboard or with the same candidate SHA. |
| Attempt log shows `lease_expired` | The worker or control plane stopped mid-run. The run was queued again automatically. |
| Sandboxed Claude Code cannot run the build tool | The tool's cache is in the home directory. Set its cache variable under `environment` in the worker configuration to a path in the temporary directory. |
| Old state file rejected at startup | Run records gained fields; a binary from before this change cannot read new state. Restore a backup before rolling back. |

## Verification

Automated, deterministic:

- `go test ./cmd/zenchron-worker -run 'TestCLI|TestGitStage|TestStaleLease|TestRunRejects|TestRunFails|TestCleanupWorktrees|TestProvider|TestWorkerConfig|TestRunLimits' -count=1`
  drives a fake CLI through the real process runner in real Git repositories: verified commit, verification failure,
  provider failure, inactivity versus a long-running tool, wall-clock limit, cancellation with partial diff, lost
  lease, unauthorized branch, option-like model names, redaction, and cleanup safety.
- `go test ./cmd/zenchron -run 'TestIssueRun|TestPullRequest|TestProgress|TestStaleAttempt|TestRunWaits|TestResult|TestVerificationFailure' -count=1`
  covers the issue snapshot, latest-comment pagination and truncation, untrusted-comment filtering, identity linking,
  idempotent publication, lease renewal and fencing, provider gating, result validation, and review import against a
  fake GitHub API.
- `cd dashboard && npm run test:e2e:agent-runtime` runs the real control plane and worker binaries end to end
  through the fake Codex CLI in `dashboard/e2e/fake-cli` (see [Agent run queue](agent-run-queue.md)).

- `cd dashboard && npm run test:e2e -- e2e/z_run_evidence.spec.ts` covers the queue dialog (issue selection and
  creation, the request body, a blocked unready provider, issues unavailable), the Mock/Live switch,
  Settings readiness, the Evidence actions, and the Evidence panel (summary, checks, attempts,
  events, failure and empty states, no horizontal overflow) at 1672×941 and 390×844 against mocked API responses.
  At 390×844 it also checks that the evidence is not clipped inside the detail pane, that the pane shows at least
  half the screen height and scrolls, and that the last event and "Add comment" can be scrolled into view.
  `npm run test:e2e -- e2e/z_agents.spec.ts --grep 'real worker run'` checks the panel against a run executed by the
  real control plane and worker.

Live, on 2026-11-11 against `bogdaniel/zenchron-engineering-os` with a loopback control plane and one worker:

| Step | Evidence |
|---|---|
| Issue created through Zenchron | [#339](https://github.com/bogdaniel/zenchron-engineering-os/issues/339), [#341](https://github.com/bogdaniel/zenchron-engineering-os/issues/341) |
| Codex CLI 0.167.0 run | Run `91622f32ea88dff006e417bed76a6d62`, base `8d4731c`, commit `bda3e9d`, verification `passed`, [PR #340](https://github.com/bogdaniel/zenchron-engineering-os/pull/340) |
| Review continuation | `request-changes` on the same run produced attempt 2, commit `0daa6cd` on the same pull request |
| Claude Code 2.1.322 run | Run `e2b04e4418ca2eba6f1332470561df03`, commit `14ee1d8`, verification `passed`, [PR #342](https://github.com/bogdaniel/zenchron-engineering-os/pull/342) |
| Control-plane restart mid-run | Run `541d18526f598d04d1a298b43b75bcb3`: attempt 1 `lease_expired`, attempt 2 claimed in the same worktree |
| Cancellation | The same run and run `ebf56847dab4d59fff2ff784bd8ce483` ended `cancelled`; no provider process remained |
| Codex run started and inspected in the dashboard, final build | Issue [#351](https://github.com/bogdaniel/zenchron-engineering-os/issues/351) chosen in the queue dialog; run `ff05244b6995c241c4c1c8c83e43e899`, commit `a2d221b`, verification `passed`, [PR #352](https://github.com/bogdaniel/zenchron-engineering-os/pull/352); evidence read from Reviews |
| Issue created in the dashboard, sandboxed Claude Code run, build `5c0a62c` | Issue [#355](https://github.com/bogdaniel/zenchron-engineering-os/issues/355) created in the queue dialog; run `787f04a04bc9a7282a378a73af8142da`, commit `fc70b15`, [PR #356](https://github.com/bogdaniel/zenchron-engineering-os/pull/356). In attempt 1 the agent could not run Go (no writable build cache); after `environment` was added (`ab1d58d`) a change request from Reviews produced attempt 2, in which the agent ran `gofmt`, `go vet`, and `go test` itself and the worker's verification passed |
| Codex under the read-confining profile, build `ec7333c` | Change request from Reviews on run `ff05244b…` produced attempt 2, commit `77f8b87` on PR #352, verification `passed`; asked to print a file in the home directory, the agent reported the sandbox denied it |
| Worker killed with SIGKILL mid-run, build `ec7333c` | Run `d635c3be1a980aafb781164a83c626f0`: both `codex exec` processes were gone 2.2 s after the kill; after the worker restarted the lease expired, attempt 2 was claimed, and the run was cancelled |
| Restart and cancellation repeated on the final build | Run `4e2d7f7cc2bf8549cd7ac171c59cc7e2`: control plane killed mid-run, attempt 1 `lease_expired`, attempt 2 resumed; cancelled with the Reviews "Cancel run" button in 0.8 s, partial diff kept, no provider process left |
| Claude Code run started and inspected in the dashboard, final build | Issue [#353](https://github.com/bogdaniel/zenchron-engineering-os/issues/353); run `48513125f6833b6d21a270471ef47891`, commit `b5921c7`, verification `passed`, [PR #354](https://github.com/bogdaniel/zenchron-engineering-os/pull/354) |

Live, on 2026-11-14 with the build of this change (base `966ebfb` plus the later fixes on the branch), a loopback
control plane with `ZENCHRON_GITHUB_TOKEN` and `ZENCHRON_GITHUB_WEBHOOK_SECRET`, and one worker with verification
`gofmt -l cmd internal`, `go vet ./...`, `go build ./...`:

| Step | Evidence |
|---|---|
| Codex CLI 0.167.0 on a backlog issue | Issue [#372](https://github.com/bogdaniel/zenchron-engineering-os/issues/372); run `f798e755f6a6b8eebbdaca11832d89c1`, worker `3e8b90682340009a68a3bb631a30dedd`, branch `zenchron/agent-run/f798e755…`, attempt 1 commit `c5d522c`, verification `passed`, [PR #373](https://github.com/bogdaniel/zenchron-engineering-os/pull/373) (wire type, control-plane change, worker log, tests, two documents) |
| Review and remediation, authorized user | A review comment was posted on PR #373 and the same text sent with `request-changes`; attempt 2 produced commit `bfa91c4` on the same branch and pull request, verification `passed` |
| Claude Code 2.1.322 on a backlog issue | Issue [#371](https://github.com/bogdaniel/zenchron-engineering-os/issues/371); run `ed288f2bfd99fbfeebbd69db75278fb9`, attempt 1 commit `be815d9`, verification `passed`, [PR #374](https://github.com/bogdaniel/zenchron-engineering-os/pull/374). The agent ran `go test ./cmd/zenchron-worker -run TestCleanupWorktrees`, `go vet`, and `go build` itself inside its sandboxed shell |
| Review delivered through the webhook | Review `5907229109` on PR #374 was posted on GitHub and delivered to `POST /api/v1/github/webhook` as a `pull_request_review` event built from that review and signed with the webhook secret. A delivery signed with another secret got 401; the valid one answered `follow-up attempt queued`; the same delivery again answered `duplicate`; the same review under a new delivery id answered `ignored: the review is already recorded` |
| Worker killed during that follow-up | In attempt 2 the worker (pid 6940) was killed with SIGKILL while Claude Code was working; the guard and the provider were gone within one second. The lease expired, the attempt was closed as `lease_expired`, the restarted worker claimed attempt 3 in the same worktree, and it finished with commit `b6ab8d3` on PR #374, verification `passed` |
| Two developers, two workers, disjoint repositories | A control plane with GitHub sign-in configured and an access policy, two real workers with their own identities, sessions for `alice`, `bob`, and the administrator `carol`: 36 of 36 checks passed, covering scoped listings, refused cross-project runs, reads, change requests, worker claims and results, products, token rotation with overlap and immediate revocation, grant and worker removal, and the audit log. The provider in this scenario was the fake Codex CLI, because it tests authorization, not a model |

GitHub did not originate the webhook delivery: the control plane listened on loopback, and GitHub does not let a pull
request's author submit a change request, so the review was a comment review whose delivery was built with the state
`changes_requested`. Everything after the control plane received the delivery ran unmodified.

The first six rows of the 2026-11-11 table used the build before the independent review fixes; the dashboard rows used builds that include
them. Those dashboard rows were driven by a Playwright script acting on the real pages; the hand-run walk-through is
recorded under "Repeating the live check". A newly created issue can
take a few seconds to appear in GitHub's issue list and therefore in the dialog.

The first live Codex run (`b1e099df2b806f6f136f9a7e94d963a6`) failed in the worker after the provider had finished: a
Git deadline had started before the provider ran. That defect is fixed and covered by
`TestGitStageDeadlineStartsAfterProviderFinishes`.

### Repeating the live check

1. Start the control plane with GitHub credentials and a worker with `ZENCHRON_PROJECTS_ROOT` on a clone of the target
   repository and a `ZENCHRON_WORKER_CONFIG` that lists it.
2. `GET /api/v1/workers` must show the provider with `"ready": true`; `GET /api/v1/projects` gives the project id.
3. Open the dashboard in Live mode (`?mode=live` on a local address). Agents > Create Agent: provider `codex-cli` or `claude-code`, model `default`, tools including
   "Write files in isolated branch" (and "Run tests" for a sandboxed Claude Code shell).
4. Agents > Run Agent: choose the project, choose or create the GitHub issue, Queue run.
5. Reviews > Local branches: select the run's branch, open Evidence, and watch the events until the run is terminal;
   then read Verification, Publication, the pull-request link, and its checks. The same data is available from
   `GET /api/v1/agent-runs`, `.../events`, and `.../pull-request`.

On 2026-11-11 the repository owner performed this walk-through by hand on `http://127.0.0.1:4174/?live`: issue
[#353](https://github.com/bogdaniel/zenchron-engineering-os/issues/353) chosen in the queue dialog for a Claude Code
profile, run `3288dd4206a46ab48c4e5330d174fb44`, commit `d1340d6`, verification `passed`,
[PR #363](https://github.com/bogdaniel/zenchron-engineering-os/pull/363) with green checks, all read from the Evidence
panel. The other dashboard rows in the table above were driven by a script acting on the same pages.

## Outstanding

- On a phone-sized screen the Evidence detail pane is still a scroll area inside the page (about 630px tall at
  390×844), because the page's stacked, resizable panes are kept as they are; the evidence does not extend the page
  itself. The comment box and "Cancel run" sit below the evidence in that pane, so a long run needs scrolling to
  reach them.
- A sandboxed agent cannot open network connections, including local test servers: a Codex run could not run Go
  tests that bind a loopback port. The worker's verification runs outside the sandbox and covers them.
- A build that needs a dependency cache in the home directory runs inside the agent only if the operator lists that
  cache under `read_paths`.
- Provider sandbox behavior is tested against the installed Codex 0.167.0 and Claude Code 2.1.322 on macOS, with and
  without a model call (see [Worker enrollment and project access](worker-enrollment-and-project-access.md)). CI has
  neither CLI, so there only the arguments, the self-test logic, and the process control are tested.
- A webhook delivery from GitHub itself to a deployed control plane, and a change request submitted by a second
  GitHub account, have not been exercised; see the note under the 2026-11-14 table.
- A successful execution with a GitHub repository remains `awaiting_authorization` until a person authorizes its exact
  candidate. The record captures the run, candidate, WorkGraph revision at authorization, and approved plan revision/hash.
  Before each publish-only pass, the control plane rechecks the current candidate, producer inputs, and accepted reviews;
  it does not require the whole graph revision to remain unchanged as publication status advances.
- Usage is whatever the CLI reports. Codex reports tokens without cost; Claude Code reports a cost figure even under
  a subscription. No budget is enforced beyond the time limits and the four-claim cap.
