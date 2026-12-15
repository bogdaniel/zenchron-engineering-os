# Review workspace

The Reviews page has one layout, the approved review-workspace frame: metric strip, section navigation, review queue,
detail pane with the review pipeline and six detail tabs, and a summary pane with change statistics, required checks,
review actions, and merge governance. Two data sources feed it ([One dashboard, two data modes](../architecture/dashboard-modes.md)).
**Live** lists the open GitHub pull requests and issues of a connected GitHub.com checkout, loads the selected pull
request's diff, and lists agent runs with the bounded diff of their isolated branch. Reviewers comment on, close, or
reopen issues, submit a pull-request comment or request changes through the control plane, merge an eligible pull
request through GitHub's protected merge endpoint, comment on an agent run, request a follow-up attempt on the same
branch, cancel an active run, and read a run's evidence. **Mock** shows the approved fixtures and changes only this
tab's state. Approval and auto-merge remain GitHub-only. Live reports merge refusal reasons from the control plane and
GitHub. The merge endpoint verifies the signed-in operator's GitHub repository permission before using the control
plane credential, and GitHub enforces branch protection. When a selected run has no nonblank output or error text, the
summary says no review summary was recorded; the branch-selection prompt is reserved for an empty selection.
An unavailable requested run keeps an explicit loading, failure, or unavailable message in the summary instead of the
branch-selection prompt.

## Feature diagram

```mermaid
flowchart LR
    Link["Run deep link"] -->|Select run; clear run parameter on navigation away| Page
    Page -->|"Enter or Space opens the focused local branch row"| RunDetail[Selected run evidence]
    User[Developer or reviewer] --> Page["ReviewsPage · reviews.tsx<br/>one layout, search / filter / pinned selection state"]
    Page -->|reads| Source{"ReviewsSource · reviewsView.ts"}
    Source -->|Mock| Mock["useMockReviews · review-preview.tsx<br/>fixtures, useState only, no requests"]
    Source -->|Live| Live["useLiveReviews · reviewsView.ts<br/>TanStack Query"]
    Page --> Queue["ReviewQueue.tsx<br/>cards for GitHub items, AG Grid for runs"]
    Page --> Detail["ReviewDetail.tsx<br/>pipeline, detail tabs, composers"]
    Page --> Summary["ReviewSummary.tsx<br/>statistics, checks, actions, governance"]
    Page -->|selected run Markdown output or error| Summary
    Page -->|requested run loading, failed, or unavailable| Summary
    Page -->|no selected run| Summary
    Mock -->|selected pull request status and details| FixtureView["Per-PR pipeline, context and merge readiness"]
    FixtureView --> Detail
    FixtureView --> Summary
    Detail --> Patch["PullRequestPatch · Split / Unified<br/>read-only Monaco"]
    Detail --> Local["LocalBranchReview.tsx<br/>run diff, comment, request changes, cancel"]
    Detail --> Evidence["RunEvidence · runEvidence.tsx"]
    Page -->|"Live: newest run publishing the selected PR (repository + number, from /api/v1/agent-runs)"| Evidence
    Page -->|"withRunEvidence: Evidence, CI, Merge stages and checks from the same run"| Summary
    Page -->|"GET /api/v1/agent-runs/{id}/pull-request (shared query with RunEvidence)"| API
    Live -->|"GET /api/v1/projects/{id}/pull-requests"| API[(Go control plane)]
    Live -->|"GET /api/v1/projects/{id}/issues"| API
    Page -->|"GET /api/v1/projects/{id}/pull-requests/{number}/diff · inspected head SHA"| API
    Page -->|"GET /api/v1/agent-runs/{id}/diff"| API
    Shell["main.tsx"] -->|"GET /api/v1/projects, /api/v1/agent-runs"| API
    Shell -->|projects, runs| Page
    Live -->|"POST /api/v1/projects/{id}/pull-requests/{number}/reviews"| API
    Live -->|"POST /api/v1/projects/{id}/pull-requests/{number}/merge · inspected head SHA"| API
    Live -->|"POST /api/v1/projects/{id}/issues/{number}/comments"| API
    Live -->|"PATCH /api/v1/projects/{id}/issues/{number}"| API
    Local -->|"POST /api/v1/agent-runs/{id}/comments, /request-changes, /cancel"| API
    Evidence -->|"GET /api/v1/agent-runs/{id}/events, /pull-request"| API
    Evidence -->|"POST /api/v1/agent-runs/{id}/sync-reviews, /publish"| API
    API -->|open items, head-bound diff, paged checks and reviews, operator permission, review / issue / protected merge writes| GitHub[GitHub REST API]
    API -->|request changes: requeue the same run and branch| Worker[Assigned local worker]
    GitHub -->|Markdown / HTML body| Render[marked, then DOMPurify HTML profile; active tags and style attrs removed]
    Render -->|sanitized HTML| Detail
    Render -->|sanitized HTML| Summary
    API -->|dashboard document with response policy| CSP[Dashboard CSP: same-origin scripts and connections; no framing or external forms]
    CSP --> Page
    Mock -. sends no request .-> API
```

## Behavior

Both modes:

- **Layout.** Six metric cards, the title row, the section bar, and a three-pane workspace. On desktop the queue,
  detail, and summary panes start at 24/52/24 percent and resize with drag handles or arrow keys; the workspace fills
  the viewport below the section bar. Below 1150px the panes stack vertically with the same keyboard-accessible
  separators, the detail tabs scroll in one row on phones, and the stacked workspace is lengthened while a run's
  Evidence is open.
- **Section bar.** Queue tabs change the queue and start it unfiltered on Code changes. The Code Review, Evidence, Merge
  Governance, Policies, and Trusted-main tabs open the matching detail tab of the selected item. The date range,
  repository, and overflow controls sit at the right edge and stay reachable by scrolling the bar on phones; the
  overflow menu resets search and the queue filter.
- **Queue.** Pull requests and issues are selectable cards with number, state, title, author, branch, and update date.
  Search matches number, title, author, and (for pull requests) source branch in the loaded list; the chips filter it.
  The pager states that there is one page. Selection stays pinned while search, filters, or refreshed ordering change;
  when that item is hidden, a neutral no-target state replaces its details and summary values, and its actions are
  unavailable until it is visible or another item is selected.
- **Detail.** The header shows the item, its state, and for a pull request the bookmark, copy-link, and overflow
  actions. A copied link carries `?pull=<number>` and opens that pull request. The diff bar names the file (or the
  number of files), the added and removed line counts, and the Split / Unified switch. A one-file patch omits its Git
  file headers; a patch that spans files keeps them. The unified gutter shows old and new source line numbers from the
  hunks, additions are tinted green and removals red, and the minimap is shown. A diff without a unified hunk shows a
  no-readable-patch state.
- **Summary.** The description renders as sanitized Markdown/HTML with external images removed. Four lines are
  reserved for it; a longer one scrolls and shows every line while hovered or focused. Review actions are ordered
  Approve / Request changes, Merge, Export evidence. Request changes and (for an issue) Add comment open the
  Conversations composer.

Live only:

- **Queues.** Pull Requests, Issues, and Local branches, each with its count. The repository menu chooses among
  connected GitHub.com checkouts and is disabled when there is at most one; with none the label reads "GitHub not
  connected" and the queue says to connect a checkout. Pull-request chips are All / Open / Draft, issue chips are All /
  Open / Closed. Loading, empty, no-match, and failed states are shown in the queue; a failed load is reported and
  never replaced by fixtures.
- **Metrics.** Pull Requests is the number of open pull requests listed, In Review the open ones that are not drafts,
  and Review Queue the agent-run branches with a captured diff. Avg. Review Time, Merge Success Rate, and Policy Gate
  Pass are Unavailable, and no trend graphics are drawn.
- **Pull request.** Files Changed, Lines Added, and Lines Removed are counted from the loaded diff; Commits, Risk
  Score, Evidence Completeness, displayed Required checks, Merge strategy, and Policy are Unavailable unless a linked
  run supplies them (below); the merge
  request checks the current GitHub head, reviews, check runs, commit statuses, and the operator's GitHub permission
  before GitHub enforces branch policy. Target branch is the
  pull request's base. The pipeline shows Open or Draft under Code review and Unavailable for the other stages. The
  six context cards and the AI Suggestions, Checklist, and Approvals tabs state what is not synchronized.
  The Evidence tab shows `RunEvidence` of the newest listed agent run whose repository (compared case-insensitively,
  as the control plane does) and pull-request number match the selected pull request; when several runs match it
  says how many and shows the newest. A pull request no live run published, including one whose run was archived or
  whose run has no recorded repository, keeps the "Evidence unavailable" state. While the agent runs list is loading
  the tab says so, and when that list fails it says the evidence is unknown (an alert) instead of claiming none
  exists. The linked evidence adds the pull
  request's full exact head SHA from GitHub (from the open pull request list when the live status read fails), whether
  it is the run's result commit, the head each review was submitted
  on (marked when it is not the current head; GitHub may still count such a change request), and usage with
  "cost unknown" when any attempt did not report cost. The evidence actions (import change requests, authorize or
  retry publication) appear here as they do for a local branch; the run's comment, follow-up, and cancel controls
  stay in Local branches. With a linked run, the pipeline shows the run's verification under Evidence, the reported
  checks (failing, running, passed, or none) under CI, and Merged or Blocked by review under Merge; Required checks
  lists the same checks and says the required set is not reported, and a merge blocked by a change request disables
  Merge with that reason. Policy gates and an unblocked merge stay Unavailable.
  "Open pull request on GitHub" is in the overflow menu. Conversations submits a comment or a request for changes;
  feedback on a Zenchron pull request is attached to its run, and an eligible request for changes queues a follow-up.
- **Issue.** Labels, the link to GitHub, and the description; Conversations comments on the issue and closes or
  reopens it.
- **Untrusted Markdown.** GitHub descriptions and agent output use the HTML profile; styles, forms, controls, media,
  SVG, MathML and images are removed. Links get `rel="noopener noreferrer"`; the dashboard CSP limits resources to
  the dashboard origin (with GitHub profile avatars allowed) and prevents framing and external form submissions.
- **Selection safety.** Changing the selected pull request, issue, or run clears its unsent draft and action feedback.
  A hidden selected item never falls through to the first visible row, so writes cannot silently target a different item.
- **Local branch.** Agent runs in an AG Grid. The detail shows the run's diff in read-only Monaco with its commit, the
  128 KiB truncation notice, and the pull-request link or publication state; counts come from the loaded diff and are
  lower bounds when it is truncated. Each run stores up to ten comments of 1,000 bytes. Comments and request-changes
  are available on terminal runs with diffs; the latter requires an online worker with the profile's coding CLI ready, `code.write`
  permission and a remaining attempt. "Cancel run" is enabled while the run is queued or running. The Evidence tab
  shows `RunEvidence` ([Issue to pull request](issue-to-pull-request.md)).
- **Governed merge.** The diff request is bound to the selected full head SHA and rechecks the SHA around the diff
  fetch. Merge stays disabled until that exact revision is displayed, then sends the inspected SHA. The control plane
  requires a trusted human approval and successful CI evidence for that SHA from a check run or commit status, rejects
  outstanding change requests, and requires GitHub to report the pull request clean and mergeable. It verifies the
  signed-in operator has write, maintain, or admin permission on the repository before using its configured GitHub
  credential. It reads the repository's enabled merge methods and asks GitHub to merge with the configured method;
  GitHub still applies branch protection. Reviews and check runs are fully paged with a bounded fail-closed limit.
  Success includes GitHub's merge commit and refreshes dashboard queries.
- **Disabled with the reason.** New PR, Approve, Export evidence, the bookmark, the date range, and Auto-merge.
  Nothing in Live simulates a merge.

Mock only:

- One queue, Pull Requests, with five sample pull requests on a single sample page, their categories, review states,
  risk / evidence / CI / comment signals, and reviewer counts; trend badges and sparklines on the metrics; the inline
  discussion over the detailed PR's diff (at most 210px wide and clear of the minimap on desktop, a full-width card on phones).
- Pipeline status, displayed checks, context, readiness, and merge availability are scoped to the selected fixture.
  Blocked, changes-requested, in-review, and draft PRs cannot be merged; approved fixtures without a detailed diff
  report that the diff is unavailable and cannot be merged. Missing fixture details stay unavailable.
- New PR, Approve, Request changes, Merge to Trusted-main, Export evidence, the bookmark, Auto-merge, the Last 7 / 14 /
  30 Days and All Repos / Nova Platform menus, and "Apply" on the sample suggestion change this tab's state only. The
  Approve and Merge confirm with "in this preview only", a requested change is marked "simulated locally for this
  preview", and the New PR dialog is titled "preview only". The GitHub composer is disabled. No API request other
  than the session check is sent.

## Verification

- `cd dashboard && npm run test:e2e -- e2e/github-reviews.spec.ts`: the frame in Live with real counts and honest
  Unavailable values, disabled controls, queue filters, search by branch, the reset menu, safe Markdown rendering, the
  pull-request diff and its statistics, selection pinning and draft clearing when search hides or changes the item, a
  multi-file patch in Unified and Split, issue comment / close / reopen, both
  review actions with their run-sync messages and the exact write requests, the repository menu, a copied `?pull=`
  link, a failed GitHub load without fixtures, a SHA-bound diff, an exact-head merge request and result, and the phone layout without
  overflow.
- `cd dashboard && npm run test:e2e -- e2e/reviews-pull-request-evidence.spec.ts`: a Live pull request's Evidence tab
  shows the publishing run's evidence with the exact head, the head-vs-result fact, per-review heads, and unknown cost
  at 1672×941 and 390×844 without horizontal overflow; another repository's run does not link; several runs show the
  newest with a count; a failed live status read keeps the recorded facts, the webhook-stored reviews, and staleness
  against the listed head; the pipeline and Required checks agree with the Evidence tab; a loading or failed agent
  runs list is reported as such (failed state checked at 390×844 without overflow).
- `cd dashboard && npm run test:e2e -- e2e/reviews-preview.spec.ts`: the same frame in Mock with every local action,
  the Unified minimap, coloured change rows, Split view, the phone layout, and no API traffic beyond the session check.
- `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Reviews'`: the approved frame geometry, the
  not-connected state, local branch diffs and statistics, comments, request-changes, disabled merge, and resizing.
- `cd dashboard && npm run test:e2e -- e2e/keyboard-selection.spec.ts`: local branch rows open from keyboard focus.
- `cd dashboard && npm run test:e2e -- e2e/z_run_evidence.spec.ts e2e/z_agents.spec.ts`: run evidence at desktop and
  phone size, review import, publish retry, and request changes, cancel, and evidence against a real worker.
- The approved build and this build's Mock were pixel-compared at 1672×941, 1672×749, 1512×874, 1440×900, 1280×800,
  1024×768, and 390×844 and are identical.
- `go test ./cmd/zenchron -run 'TestGitHub|TestAgentRunQueuePersistsAndFencesClaims'` checks review
  validation/submission, persistence, runtime gating, same-run requeue, feedback prompts, and diff retrieval. The
  focused worker test checks follow-up execution on the existing worktree. `npm run typecheck` validates the dashboard
  types.
