# GitHub issue sync and pull-request reviews

The control plane reads open GitHub issues and pull requests for a selected `github.com/owner/repository` discovered by
the local worker. The Reviews dashboard can comment on an issue, close or reopen it, and submit a top-level comment or
request changes on a selected pull request.
GitHub remains authoritative for provider comments and review state. Submissions are authored as the installed GitHub
App, or as the account that owns `ZENCHRON_GITHUB_TOKEN` when the personal-token fallback is configured.

When a successful agent run changes files in a supported GitHub checkout, the worker pushes only its isolated run
branch with the workstation's configured Git credentials. The control plane uses its GitHub App installation token or
personal-token fallback to find or create the matching pull request against the run's base branch and returns its link
to Reviews. Verification has its own deadline; the push receives a fresh bounded Git deadline after verification. No
merge is performed.

```mermaid
sequenceDiagram
    participant Worker as Local worker
    participant API as Go control plane
    participant Remote as GitHub Git remote
    participant GH as GitHub REST API
    participant UI as Reviews dashboard
    participant Operator as Managed installation operator
    participant Config as Owner-only LaunchAgent plist and PEM
    participant Supervisor as Managed supervisor
    Operator->>Config: Configure App IDs and copy local PEM
    Config->>Supervisor: Reload existing service with saved settings
    Supervisor->>API: Pass GitHub App settings to the control plane only
    Worker->>API: Heartbeat with sanitized github.com locator
    UI->>API: GET open issues and pull requests
    API->>API: Validate project locator and GitHub host
    opt GitHub App configured
        API->>API: Sign short-lived RS256 app JWT
        API->>GH: POST installation access-token endpoint
        GH-->>API: One-hour installation token
        API->>API: Cache token until one minute before expiry
    end
    Note over Supervisor,API: Worker and dashboard never receive GitHub App credentials
    API->>GH: GET open items (anonymous, App token, or PAT)
    loop Issue pages until 100 issues, a short page, or the page cap
        GH-->>API: Up to 100 recently updated issues and pull requests
        API->>API: Filter pull requests and retain up to 100 issues
    end
    API-->>UI: Provider queue data and issue-list completeness header
    UI->>UI: Search loaded titles, numbers, authors, and PR branches locally
    UI->>API: GET selected pull request diff
    API->>API: Validate project locator and pull request number
    API->>GH: GET /pulls/{number} (diff media type)
    GH-->>API: Bounded text diff
    API-->>UI: Diff for review
    UI->>UI: Record the inspected head the first time its diff is shown on the Code changes tab
    alt No head inspected, or listed head differs from the inspected head
        UI->>UI: Block submission; alert names the heads until the operator confirms the loaded current head
    end
    UI->>API: POST PR review (COMMENT, REQUEST_CHANGES or APPROVE, head_sha = inspected head)
    API->>API: Validate repository, PR number, event, body, full head_sha
    API->>API: Bind review identity if configured, else engineering (legacy)
    alt APPROVE without a signed-in operator, or identity not configured
        API-->>UI: 403, 409 or 503 refused and audited; nothing posted
    end
    API->>GH: Bound identity: actor login from the cached GET /app identity (or GET /user)
    alt Bound identity's actor cannot be read (legacy included)
        API-->>UI: 503; nothing sent through another identity
    end
    API->>API: Take the review publication lock (at most 30 s)
    API->>GH: Bound identity: GET /pulls/{number} (current head and author)
    alt Current head differs from head_sha, or a producer/reviewer conflict
        API-->>UI: 409 refused and audited; nothing posted
    end
    opt Legacy binding and APPROVE
        API->>API: Publish as COMMENT; approval_requirement in the answer and receipt
    end
    API->>API: loadReviewIntents for the pull request (unreadable audit: 503, nothing posted)
    opt An intent is unresolved
        API->>GH: GET /pulls/{number}/reviews once
        API->>API: Match actor + head + operation marker; record a match on the run once, then write its receipt
        alt Still unconfirmed (no match, intent under a minute old) or GitHub unreadable
            API-->>UI: 409 or 502; nothing posted
        end
    end
    alt Same decision already succeeded
        API-->>UI: 200 status already_published; nothing posted or recorded
    end
    API->>API: Append intent (unknown + operation_id) to github-actions.audit.jsonl
    API->>GH: Bound identity: POST /pulls/{number}/reviews (commit_id = head_sha, body + hidden marker)
    alt GitHub accepts the requested review event
        GH-->>API: Submitted review (published_as = event)
    else Legacy binding, REQUEST_CHANGES returns HTTP 422 and the publishing login authored the pull request
        API->>GH: POST /pulls/{number}/reviews (COMMENT, commit_id = head_sha)
        GH-->>API: Comment submitted (published_as = COMMENT)
    else GitHub answered 4xx
        API-->>UI: 502 GitHub rejected the review (receipt failed)
    else 5xx, timeout or lost connection
        API-->>UI: 502 not confirmed (receipt unknown); resubmitting checks GitHub first
    end
    opt 2xx without a readable id
        API->>GH: GET /pulls/{number}/reviews once to recover it
    end
    opt PR branch maps to an agent run
        API->>API: Match run ID and project from isolated branch
        alt Run candidate commit_sha equals head_sha
            API->>API: Persist dashboard review feedback on the run, unless its id was already imported from an echo
            opt Recorded and GitHub's review id is known
                API->>API: Remember the id in the same update (published_review_ids); its echo is never feedback
            end
            opt REQUEST_CHANGES and worker can accept another code pass
                API->>API: Requeue the same run and branch
            end
        else Run candidate moved or is unknown
            API->>API: Leave the run untouched (feedback_sync_error)
        end
    end
    API->>API: Append the receipt (succeeded, review ID)
    API-->>UI: Submission, head_sha, published_as, published_by and run-sync status
    UI->>API: POST issue comment
    API->>API: Validate local client, repository, issue number, body, configured auth
    API->>GH: GET issue and reject pull-request numbers
    API->>GH: POST /issues/{number}/comments
    GH-->>API: Created issue comment
    API-->>UI: Submission status
    UI->>API: PATCH issue state (open or closed)
    API->>API: Validate local client, repository, issue number, state, configured auth
    API->>GH: GET issue and reject pull-request numbers
    API->>GH: PATCH /issues/{number}
    GH-->>API: Updated issue
    API-->>UI: Updated state
    opt Successful non-empty agent run with configured auth and GitHub origin
        Worker->>Worker: Commit and verify; start fresh bounded push deadline
        Worker->>Remote: Push isolated run branch with local Git credentials
        Worker->>API: Report branch push result with run completion
        API->>GH: Find or create pull request for branch and base
        GH-->>API: Pull-request number and URL
        API-->>UI: Pull-request link appears in local branch review
    end
```

Endpoints:

- `GET /api/v1/projects/{id}/pull-requests`
- `GET /api/v1/projects/{id}/pull-requests/{number}/diff`
- `GET /api/v1/projects/{id}/issues`
- `POST /api/v1/projects/{id}/issues/{number}/comments`
- `PATCH /api/v1/projects/{id}/issues/{number}`
- `POST /api/v1/projects/{id}/pull-requests/{number}/reviews`

Only GitHub.com remotes with exactly an owner and repository are supported. Pull-request lists contain up to 100 open
items ordered by recent update. Issue lists scan at most 10 pages of 100 GitHub records and return up to 100 issues;
`X-Zenchron-Complete: false` tells the dashboard that the returned issue list may be incomplete. Public reads work
without credentials. Private reads need repository read access. Creating pull requests
and submitting PR reviews need **Pull requests: write**. Posting issue comments and changing issue state needs **Issues:
write** or **Pull requests: write** ([GitHub issue comments](https://docs.github.com/en/rest/issues/comments#create-an-issue-comment), [GitHub issues](https://docs.github.com/en/rest/issues/issues#update-an-issue)). The control plane can authenticate with a GitHub App installation configured by `ZENCHRON_GITHUB_APP_ID`, `ZENCHRON_GITHUB_INSTALLATION_ID`, and `ZENCHRON_GITHUB_APP_PRIVATE_KEY_PATH`. In the managed installation, `auth github-app configure` stores the App IDs and managed key path in the existing owner-only LaunchAgent plist and copies the PEM into an owner-only file outside release directories. Reinstall and self-update preserve the plist environment; the supervisor passes these settings only to the control plane. The control plane signs an RS256 JWT, mints an installation token, and caches the token until one minute before GitHub's one-hour expiry. A configured `ZENCHRON_GITHUB_TOKEN` takes precedence as a personal-token fallback. Authenticated check-run and commit-status reads require **Checks: read** and **Commit statuses: read**. **Actions: read** is optional and enables authenticated GitHub Actions history in Reports. The worker uses workstation Git credentials to push and never receives GitHub API credentials. The dashboard
never receives them either. The review body is limited to 1,000 bytes, and only `COMMENT`, `REQUEST_CHANGES` and
`APPROVE` events are accepted. `APPROVE` is published as an approval only through a configured review identity; the
legacy binding publishes it as a `COMMENT` with `approval_requirement` in the answer. The dashboard does not offer it yet.
Each publication is an audited intent reconciled with GitHub's reviews before any retry, so one decision is never
published twice (see the review outbox in [GitHub identities](github-identities.md)).

Reviews are published as the review identity when any review setting is configured, and never through another identity
when it fails: an identity that cannot be confirmed answers HTTP 503 and nothing is sent. Without a review identity,
`COMMENT` and `REQUEST_CHANGES` keep using the engineering identity as the visible `engineering (legacy)` binding. The
response's `published_by` names the role and actor login, and the dashboard's status line repeats it. Publication needs a
signed-in operator (`accessFor(r).user`, as merges do), so a process on the loopback port without a session, such as an
agent, cannot publish. With a review identity configured, the review is refused with HTTP 409 when its actor authored the
pull request or is the engineering account; an operator who started the run or authorized publishing the candidate
cannot approve it. Every attempt, refusals included, is appended to `github-actions.audit.jsonl`; see
[GitHub identities](github-identities.md).

Every PR review is bound to the exact head the reviewer saw. The request must carry `head_sha`, the full 40-character
head SHA of the listed pull request; a request without it gets HTTP 400 naming the field, so a dashboard loaded before
this change must be reloaded. This follows the existing convention of the pull-request diff and merge endpoints, which
already refuse a missing head. The control plane re-reads the pull request, refuses with HTTP 409 and posts nothing when
the head has moved, and otherwise sends `commit_id: head_sha` so GitHub attaches the review to that commit even if a
push lands between the read and the write. The response reports `head_sha` and `published_as`, the event GitHub
actually recorded. The dashboard records the inspected head the first time the
selected pull request's diff for the listed head is shown on the Code changes tab (a diff that only loaded behind another
tab does not count) and sends that head, never the latest listed one. The binding belongs to the pull request, not the
draft: clearing and retyping a draft keeps it, and selecting another pull request starts with none. With no inspected
head, both review buttons are disabled and an alert says no diff for the current head was inspected; opening Code
changes once the diff loads records it. If a background refresh later moves the head, including a newer diff replacing
the viewed one in place, the buttons stay disabled and an alert names both heads; the draft is kept, and only the
explicit "I reviewed the current head" action re-binds it, which is available only once the current head's diff has
loaded. The dashboard refreshes the pull-request list after each submission or
refusal. The Reviews queue search filters the loaded list by item number, title, author, or pull-request source
branch without another provider request.

Submitting an issue comment, changing issue state, or submitting a PR review is an external write. Each endpoint requires a loopback client and
`application/json`; for issue writes this is a local-preview guard, not user authentication. PR reviews additionally need
a signed-in operator and are audited, as above. GitHub records issue comments under the engineering App or token actor. A worker push or PR creation failure keeps
the local diff available and is shown on the branch review. When a review is submitted from the dashboard for a
Zenchron-created PR, the control plane matches its isolated branch to the originating run and persists the comment,
but only while the run's candidate commit is the reviewed `head_sha`. A run whose candidate moved on, or is unknown, is
left untouched: no comment is stored and nothing is requeued, and the response reports `feedback_sync_error` beside the
review GitHub already recorded on the reviewed head.
`REQUEST_CHANGES` requeues that same run and branch when the worker is online with the profile's coding CLI ready, the profile has write permission,
and has attempts remaining. If the worker cannot accept another pass, the feedback is still stored and the dashboard
reports that no run was queued. An `APPROVE` records its text on the run and never queues remediation (#232). GitHub
refuses `REQUEST_CHANGES` from a pull request's own author with HTTP 422. Only under the legacy engineering binding, and
only when the publishing login (the `ZENCHRON_GITHUB_TOKEN` owner from `GET /user`, or the App's `<slug>[bot]` from the
cached `GET /app` identity read) equals the pull request author, does the control plane submit a `COMMENT` review on
the same head instead; the audit record names the downgrade;
the response then says `published_as: "COMMENT"`, any linked run still records the change request, and the dashboard
says GitHub recorded a comment because the publishing identity authored the pull request. Any other HTTP 422, including
one where the publishing login cannot be read, is returned as a provider rejection naming the pull-request state and
reviewer-permission check. Reviews and inline comments by any of Zenchron's own App identities are never admitted as
feedback, never satisfy the human approval gate and never clear a pending human re-review, whatever association GitHub
reports; their change requests still block a merge (#68, #198). A change request Zenchron itself published, also
through a personal token, is recognized by the review id GitHub returned (`published_review_ids` on the run), never by
author or body: its webhook echo and its sync-reviews listing are never a second feedback entry or a second pass, and an
earlier human review is still imported (#68 D1). An echo arriving before the id is stored is still admitted once, under a
personal token, and the recording then skips it, so it is never a second entry or pass (#1017); a publication whose id was not readable gets it from one listing of the reviews. The id is stored only with the recorded feedback, so a publication
whose recording failed is still imported once by the echo or a sync. Approve is not offered in Live Reviews; it shows the
control disabled and states the reason. Issue comments are submitted as top-level comments
authored as the configured App or personal-token owner.

Issue comment and state endpoints fetch the selected issue first and reject numbers that resolve to pull requests. GitHub's
[Issues API also includes pull requests](https://docs.github.com/en/rest/issues/issues), so UI filtering alone is not a
sufficient boundary.

## Verification

`go test ./cmd/zenchron -run 'TestGitHub|TestReviewGitHubPullRequest|TestListGitHubIssuesPaginatesPastPullRequestsAndReportsTruncation' -count=1` verifies GitHub request headers, repository mapping, issue/PR
separation, bounded PR diff reads, issue-comment and issue-state payloads, PR-number rejection, review payloads, and
local-client/auth/event validation, including the self-authored 422-to-comment fallback and persisted change request.
`TestReviewPublication*`, `TestLegacyEngineeringReviewBindingNeverApproves`, `TestRuntimeActorReviewsAreNeverAdmittedAsFeedback`,
`TestAppApprovalDoesNotSatisfyHumanApproval` and `TestReviewAppApproveTextCreatesNoRemediation` cover identity binding,
refusals, the audit and self-feedback refusal. `TestOwnPublishedChangeRequestEchoIsNotSecondFeedback` and
`TestSyncReviewsSkipsOwnPublishedReview` cover the own-publication echo in personal-token mode. `TestReviewIntent*`
cover the publication outbox: timeouts, 5xx, unreadable ids, duplicate ticks, head changes, crash and restart. `TestReviewGitHubPullRequestBindsExactHead` checks `commit_id`, the 409 with no POST on a moved head, and the 400 for a
missing or short `head_sha`; `TestReviewGitHubPullRequestReportsSelfChangeRequestAsComment` checks that the fallback
applies only to the publishing login's own pull request and is reported as `published_as`;
`TestReviewFeedbackAdmitsOnlyTheReviewedHead` checks that run feedback is admitted only on the reviewed head. It
also verifies GitHub App JWT signature and claims, installation-token caching,
configuration validation, and private-key file permissions using a local fake GitHub server. `cd dashboard && npm run test:e2e -- e2e/github-reviews.spec.ts` checks live queue rendering, issue comments,
close/reopen, both provider review actions, the `head_sha` each review sends, the head-moved refusal, the publishing
identity named in the status line, and the write requests they send. `e2e/github-review-head-binding.spec.ts` checks the head binding: a refresh to a new head blocks
an H1 draft, and a review typed after H2's diff replaced H1's in place is blocked (also after clearing and retyping),
each sending nothing until the operator confirms the new head; a draft written before any diff was viewed stays blocked
until the Code changes tab shows it. The focused `home.spec.ts`
Reviews test covers unavailable state and local-branch review. These checks use fixtures; a real provider write and
private repository are not verified.

The diff read uses GitHub's [`application/vnd.github.diff` media type](https://docs.github.com/en/rest/pulls/pulls) on
the get-a-pull-request endpoint. The REST API also follows GitHub's
[pull-request reviews](https://docs.github.com/en/rest/pulls/reviews) and
[issues](https://docs.github.com/en/rest/issues/issues) endpoints.
