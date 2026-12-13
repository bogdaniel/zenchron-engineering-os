# GitHub webhooks: reviews and CI results

GitHub tells the control plane when a review or inline review comment is submitted on a run's pull request and when a
check run finishes on its commit. A change request from someone who can push to the repository queues a follow-up
attempt of the same run, on the same branch and pull request, without anyone copying the review into Zenchron. On a
WorkGraph pull request, inline comments from that trusted change request join its untrusted finding with file and line.
Check results are stored with the run as evidence. Nothing is merged, and a failed check never starts work by itself.

## Feature diagram

```mermaid
sequenceDiagram
  actor Reviewer
  participant GH as GitHub
  participant Tunnel as Optional tunnel
  participant API as Control plane: POST /api/v1/github/webhook
  participant Deliveries as agent-runs.json.deliveries
  participant Runs as agent-runs.json + events
  participant Policy as Access policy
  participant Graph as WorkGraph store
  participant Worker as zenchron-worker
  Reviewer->>GH: Submit review "Request changes" on the run's pull request
  GH->>Tunnel: pull_request_review (X-Hub-Signature-256, X-GitHub-Delivery)
  GH->>Tunnel: pull_request_review_comment (created)
  Tunnel->>API: Forward only /api/v1/github/webhook
  API->>API: HMAC-SHA256 of the raw body with ZENCHRON_GITHUB_WEBHOOK_SECRET
  API->>Deliveries: Delivery id seen before? then answer "duplicate"
  API->>Runs: Find the run by repository + pull request number
  API->>API: Branch and review commit must equal the run's branch and published commit
  API->>API: Reviewer must be OWNER, MEMBER, or COLLABORATOR
  API->>Policy: May the user who started the run still touch the repository and the worker?
  API->>Runs: Under one update, re-check the review id; append observation and, when imported, feedback + import id
  API->>Runs: Retain each bounded inline comment by exact ID; reconcile after either event is saved
  API->>Policy: Recheck the run creator's current repository and worker access before routing late comments
  API->>Graph: Update one framed finding with exact included and omitted comment IDs
  API->>Graph: Reconcile; reset a producer's handoff boundary when the finding was consumed
  API->>Runs: Queue attempt N+1 when eligible (at most 3 attempts)
  API->>Deliveries: Remember the delivery id
  Worker->>API: POST /api/v1/workers/{id}/agent-runs/claim
  API-->>Worker: Prompt including "Requested changes: <reviewer> on GitHub: ..."
  Worker->>GH: git push to the same run branch (updates the pull request)
  GH->>API: check_run completed for the new head commit
  API->>Runs: Store the check on the run; a failure is written to the event log
```

## Setup

1. Choose a secret of at least 16 bytes and set `ZENCHRON_GITHUB_WEBHOOK_SECRET` on the control plane. Without it the
   endpoint answers 404.
2. In the repository or the GitHub App, add a webhook to `<control plane origin>/api/v1/github/webhook` with content
   type `application/json`, the same secret, and the events **Pull request reviews**, **Pull request review comments**,
   and **Check runs**.
3. GitHub must be able to reach the webhook endpoint. If using a tunnel, forward only
   `/api/v1/github/webhook`; do not expose the rest of the control plane. A tunnelled control plane needs
   authentication and an access policy. Deliveries can also be replayed by hand with a signed request;
   `POST /api/v1/agent-runs/{id}/sync-reviews` remains the fallback that imports change requests on demand.

## Behavior

- The HTTP server bounds header reads to 5 seconds, full request reads to 30 seconds, and idle keep-alive connections to 2 minutes. The read deadline also applies to unsigned webhook bodies before HMAC validation.
- A delivery without a valid `X-Hub-Signature-256` over the exact body is refused with 401 and changes nothing.
- Each `X-GitHub-Delivery` id is handled once. The newest 5,000 ids are kept in `agent-runs.json.deliveries` and
  survive a restart. The same review or check arriving under a new delivery id is also applied only once.
- Concurrent review webhooks and `sync-reviews` calls re-check the review id while updating the run. Imported
  feedback and its import id are persisted together, so retries cannot append the same review twice.
- A delivery that does not match a run is acknowledged with 200 and ignored, so GitHub does not retry it: another
  repository, another pull request, another branch, a commit that is not the run's current published commit, or a
  check run GitHub lists for a different pull request.
- **Reviews.** Only reviews from repository owners, members, and collaborators are used. A change request with text
  is appended to the run's feedback once and queues a follow-up attempt when the run is finished, has attempts left
  (three per run), its worker reports the provider ready, and the user who started the run may still touch the
  repository and dispatch to that worker under the current access policy. Otherwise the text is kept as feedback and
  nothing is queued. A run started without an access policy has no recorded creator; under a policy its reviews are
  kept as feedback only. Approvals and comment reviews are stored as observations.
- A review that arrives while an attempt is still running is stored but not imported; `sync-reviews` imports it later.
- **Inline review comments.** Created comments are bounded to 2,000 bytes each and 20 per review. Trusted comments on
  the current WorkGraph candidate are retained with exact IDs until their parent review is submitted; whichever event
  arrives second reconciles the complete stored set. Only comments by the submitting author join a trusted
  `CHANGES_REQUESTED` finding, and creator repository and worker access is checked again when late comments arrive.
  The prompt includes each included comment's file path and line inside the same untrusted-input frame. Comments that
  exceed the finding's aggregate size are listed as omitted by ID, and their IDs remain in the finding record. A late
  comment updates the existing finding and makes its producers see the update on their next pass. Comments by outsiders,
  on older commits, or on closed, merged, cancelled, or archived graphs route nothing. Edited and deleted inline
  comments are not imported.
- **Check runs.** A completed check run for the run's published commit is stored on the run by name; a later result
  for the same check replaces an earlier one, an earlier one arriving late is ignored, and results for a commit the
  run has replaced are dropped. A conclusion other than success, neutral, or skipped is also written to the run's
  event log. Checks never change the run's status or queue an attempt.
- The webhook is not a session: it can only be posted to, and it grants no API access.
- With authentication disabled, non-webhook requests must use a loopback `Host` and cannot carry forwarding headers.
  The webhook remains protected by its GitHub signature; a tunnel must forward only that route.
- A queued follow-up is still subject to the checks every claim makes: it is handed only to the run's worker, and
  only while that worker is granted the repository.
- The run exposes `github_reviews` (`id`, `state`, `author`, `commit_sha`, `submitted_at`, `imported`, `queued`) and
  `checks` (`name`, `status`, `conclusion`, `url`, `commit_sha`, `completed_at`) in `GET /api/v1/agent-runs`.

## Verification

- `go test ./cmd/zenchron -run 'TestWebhook|TestGitHubInlineCommentsJoinTheirTrustedCurrentChangeRequest' -count=1`
  uses signed fixtures against the real control-plane handlers and a fake GitHub API: unsigned, wrongly signed, and tampered deliveries; a disabled endpoint; a change request that
  queues exactly one follow-up and whose replay changes nothing; the follow-up prompt and the new commit on the same
  pull request; a stale review of the previous commit; the three-attempt limit; reviews for another repository, pull
  request, branch, or commit and from outsiders; approvals and comments; failed, out-of-order, foreign, and rerun
  check runs; delivery ids surviving a restart; and a run whose creator lost and regained repository access.
- Concurrent duplicate-webhook and webhook-versus-`sync-reviews` regressions run with `-race`.
