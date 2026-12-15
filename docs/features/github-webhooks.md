# GitHub webhooks: reviews and CI results

GitHub tells the control plane when a review is submitted on a run's pull request and when a check run finishes on
its commit. A change request from someone who can push to the repository queues a follow-up attempt of the same run,
on the same branch and pull request, without anyone copying the review into Zenchron. Check results are stored with
the run as evidence. Nothing is merged, and a failed check never starts work by itself.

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
  participant Worker as zenchron-worker
  Reviewer->>GH: Submit review "Request changes" on the run's pull request
  GH->>Tunnel: pull_request_review (X-Hub-Signature-256, X-GitHub-Delivery)
  Tunnel->>API: Forward only /api/v1/github/webhook
  API->>API: HMAC-SHA256 of the raw body with ZENCHRON_GITHUB_WEBHOOK_SECRET
  API->>Deliveries: Delivery id seen before? then answer "duplicate"
  API->>Runs: Find the run by repository + pull request number
  API->>API: Branch and review commit must equal the run's branch and current commit (reviewsCurrentCommit)
  API->>API: Reviewer must be OWNER, MEMBER, or COLLABORATOR
  API->>Policy: May the user who started the run still touch the repository and the worker?
  API->>Runs: Under one update, re-check the review id; append observation and, when imported, feedback + import id
  API->>Runs: Queue attempt N+1 when eligible (at most 3 attempts)
  GH->>API: pull_request_review_comment (X-Hub-Signature-256, X-GitHub-Delivery)
  API->>Runs: Serialize comment event and reconciliation; match repository, PR, branch, candidate, trusted commenter
  alt Parent review is already admitted
    API->>Runs: Require its trusted CHANGES_REQUESTED state and matching author
    API->>Runs: Persist comment revision or terminal deletion tombstone
    API->>Runs: A delayed create uses a newer pending edit; without one, keep the stale event settled
    API->>API: Create or revise one untrusted finding; a deletion withdraws it
  else Parent review has not arrived
    API->>Runs: Persist up to 20 bounded candidate comments and comment revision state
    GH->>API: pull_request_review
    API->>Policy: Recheck the run creator's current repository and worker access
    API->>Runs: Admit matching trusted change request, including an empty review body
    alt Review is a change request
      API->>API: Reconcile current pending comments while comment events are serialized
    else Review is approved or commented
      API->>Runs: Delete its pending comments without routing them
    end
  end
  API->>API: Reconcile the WorkGraph so producers receive the finding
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
   `POST /api/v1/agent-runs/{id}/sync-reviews` remains the fallback that imports change requests on demand. For a
   WorkGraph's published run it reads the pull request from GitHub and admits each change request through the same
   admission as a webhook delivery (branch, exact commit, trusted reviewer, the creator's current access, an open pull
   request, deduplication), so the request reaches the producers as a finding (#272). It never re-runs the
   integration run on its own. Verify with `go test ./cmd/zenchron -run TestSyncReviewsRoutesAWorkGraphChangeRequestToTheProducers -count=1`.
   For a run outside a WorkGraph, sync imports a change request only when its `commit_id` is the run's current commit,
   the same `reviewsCurrentCommit` rule the webhook applies, re-checked under the store lock (#1090). A refused review
   is dropped silently: the response reports `imported: 0` and no reason, as for "nothing new".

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
- **Inline review comments (#887, #888).** A newly created inline comment can arrive before or after its parent
  review. Up to 20 bounded comments are persisted per run while waiting for the parent; they are routed only after a
  trusted `CHANGES_REQUESTED` review for the current candidate is admitted and the run creator still has repository
  and worker access. A bodyless change request can admit its inline comments. The comment author must match the review author, and
  its pull-request branch, head, and comment commit must name the run's current integrated candidate. Each comment is
  a finding tied to the review id, with its path and line; text is escaped and framed as untrusted. Edits revise that
  finding, and deletion withdraws it. A delayed initial-create event uses a newer durable pending edit, or is ignored
  when that revision is already applied or withdrawn. Deletion is terminal even when GitHub gives it the same update
  timestamp as the last text revision. Comment event handling and pending reconciliation are serialized across the run
  ledger and WorkGraph writes, so a newer edit or deletion cannot be overwritten by a stale pending snapshot. The tombstone
  survives restart and rejects delayed creates or edits. A withdrawn finding does not schedule another producer pass,
  while unrelated findings still do. The review observation is persisted before pending comments are reconciled, so a
  replay uses durable review and pending-comment state. Pending comments of approved and comment-only reviews are
  deleted when their parent review is recorded, so ordinary discussion does not consume the per-run pending limit.
  Comment text is limited to 1,000 bytes and each review to 20 comments. Completed graphs use
  the same history-capacity guard as top-level review findings before reopening. Outsider comments, old commits, and
  comments for closed, merged, cancelled or archived graphs route nothing. Comment revisions and withdrawals update the
  existing finding and do not create another finding or pass by themselves.
- A review that arrives while an attempt is still running is stored but not imported; `sync-reviews` imports it later,
  only while the reviewed commit is still the run's current commit. The run's current commit is its latest candidate:
  once an attempt produces a newer one, a review of the earlier head is refused by sync as the webhook defers it, also
  while the newer candidate awaits publication authority and the pull request on GitHub still shows the earlier head
  (#1090). The reviewer re-requests changes on the new head.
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

- `go test ./cmd/zenchron -run TestWebhook -count=1` uses signed fixtures against the real control-plane handlers and
  a fake GitHub API: unsigned, wrongly signed, and tampered deliveries; a disabled endpoint; a change request that
  queues exactly one follow-up and whose replay changes nothing; the follow-up prompt and the new commit on the same
  pull request; a stale review of the previous commit; the three-attempt limit; reviews for another repository, pull
  request, branch, or commit and from outsiders; approvals and comments; failed, out-of-order, foreign, and rerun
  check runs; delivery ids surviving a restart; and a run whose creator lost and regained repository access.
- `go test ./cmd/zenchron -run 'TestGitHubInlineReviewCommentsRouteToProducersAsUntrustedFindings|TestInlineChangeRequestCannotReopenGraphWithoutReservedHistoryCapacity' -count=1`
  delivers two inline comments before a bodyless parent review, reloads the pending run state, checks replay and
  concurrent deduplication, and verifies the producer prompt includes both paths, lines, and untrusted framing while
  rejecting an outsider and an old commit. It also checks that a late comment routes after the producer consumed the
  earlier findings and that a completed graph cannot reopen without reserved history capacity.
- `go test ./cmd/zenchron -run TestGitHubInlineCommentsOfNonChangeReviewsAreCleared -count=1`
  delivers more comment-only reviews than the pending-comment limit and confirms their inline comments are cleared;
  it then admits a change-request comment and verifies it reaches the producer.
- `go test ./cmd/zenchron -run 'TestInlineCommentDeletionAtEqualTimestampIsTerminal|TestPendingInlineDeletionRacingReviewAdmissionSurvivesRestart|TestWithdrawnInlineFindingDoesNotRequeueCompletedProducer' -count=1`
  checks equal-timestamp deletion, terminal tombstones through restart and racing parent admission, and the frontier after
  producer completion with unrelated findings preserved.
- Concurrent duplicate-webhook and webhook-versus-`sync-reviews` regressions run with `-race`.
