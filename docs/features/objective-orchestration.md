# Objective orchestration

From one objective, Zenchron proposes an engineering plan, validates it, and after approval coordinates the smallest
team of Codex CLI and Claude Code agents the plan names: independent producers run at the same time in separate
worktrees, their typed handoffs reach reviewers and the integrator automatically, findings go back to the producer that
owns them, the candidates are merged deterministically and verified together, and one pull request is published. Nobody
copies a prompt, a finding, or an answer between agents. The design, its six lifecycle diagrams, and the component
decisions are in [Objective orchestration: architecture and decisions](../architecture/objective-orchestration.md).

## Feature diagram

```mermaid
flowchart LR
  URL["One-shot plan link parameters"] -->|"Capture project, workflow, and graph before clearing"| Plan
  Operator[Operator] --> Plan["Objectives → Plan tab<br/>ObjectivePlanPanel, WorkGraphView"]
  Operator --> Views["Product Workspace, Agents, Reviews<br/>WorkspaceExecution, AgentWorkUnits, RunGraphContext"]
  Plan -->|"GET, POST /api/v1/objectives/{id}/plans"| Plans[orchestration_plan_api.go]
  Plan -->|"GET /api/v1/workers<br/>current CLI readiness"| Readiness["Worker heartbeat provider status<br/>ready, sandboxed_commands"]
  Plan -->|"planned workflow and profile links"| Records[Workflows, Agents]
  Plan -->|"POST .../plans/{revision}/approve<br/>202 while the source check runs, then 201 or 409"| Plans
  Plans -->|"approval: reserve and enqueue verify_source run<br/>bound to plan revision, hash, project, worker, branch"| Runs
  Plans -->|"approve only if check is fresh and origin == plan source_commit;<br/>create graph with base_commit pinned"| Graphs
  Plan -->|"POST /api/v1/work-graphs/{id}/cancel<br/>.../units/{key}/retry<br/>.../decisions/{message}"| Plans
  Plan -->|"GET /api/v1/work-graphs/{id}/recovery-plan<br/>failed or cancelled graph, read-only"| Recovery["work_graph_recovery_plan.go<br/>accepted producer: from_run = its run;<br/>stale requirement, failed or unreviewed: re-run;<br/>routed unit whose provider was unavailable: agent_id auto"]
  Recovery -->|"approved plan + graph units + runs"| Graphs
  Plan -->|"recovery proposal sent as POST .../plans {plan}<br/>normal validation and approval"| Plans
  Views -->|"GET /api/v1/work-graphs"| Plans
  Views -->|"GET /api/v1/work-graphs/{id}/report"| DeliveryReport[ObjectiveDeliveryReport<br/>recorded provenance + unknown evidence]
  DeliveryReport -->|"Export JSON"| ReportDownload[Report projection]
  Plans -->|workflow mode compiled| Compiler[workflow_compile.go]
  Plans -->|workflow mode guidance, version-pinned prompt| Planner[read-only planner run]
  Compiler --> Validate["orchestration_plan.go<br/>problems: incl. a review unit of the integrate unit<br/>and no path owned by two unordered producers"]
  Plans -->|"agent_id empty or auto: plan_routing.go<br/>routeAgents + applyBudget, plan repository's evidence only"| Routing[Routed assignment + assignment_reason]
  Planner -->|"proposal admitted"| Routing
  Routing --> Validate
  Plans -->|"approve: currentProposalProblems re-run<br/>(undeclared owns, shape vs recommended);<br/>compiled plan without owns: graph max_parallel 1"| Graphs
  Plans -->|"approve only if each reviewer's provider is ready<br/>with sandboxed_commands on the graph's worker"| Readiness
  Validate -->|profile/persona versions and private prompt snapshots| Pins[Approved plan revision]
  Plans --> Graphs[(work-graphs.json<br/>plans, graphs, messages)]
  Graphs <--> Reconcile["work_graph_reconcile.go<br/>admit, frontier, project"]
  Reconcile -->|enqueue, requeueForUnit, batch cancel| Runs[(agent-runs.json<br/>the only queue)]
  Plans -->|"approve: pin policy independence (review_policy);<br/>refuse a reviewer not independent of from_run lineage authors"| Graphs
  Reconcile -->|"review run: judge reviewer vs author runs + admission lineage under the pin;<br/>refused: unit failure, no run; else record review_independence"| Runs
  Plans -->|persist cancellation intent first| Graphs
  Reconcile -->|retry cancelled graph run stops before lease| Runs
  Reconcile -->|"integrated tree == accepted reviewed tree, same reviewer requirements,<br/>no confirmed requirements: reuse the review, no run (#54)"| Graphs
  subgraph Worker["zenchron-worker (ZENCHRON_WORKER_CONCURRENCY slots)"]
    Dispatch[dispatch] --> BaseChoice{"Pinned startCommit, agent-run base,<br/>or no origin configured and none required?"}
    BaseChoice -->|no| BaseGuard["product-base guard<br/>compare the base with origin for this attempt<br/>new branch uses verified commit; existing run branch keeps its commit"]
    BaseChoice -->|yes| PinnedBase["Use selected local base<br/>verify pinned graph commit exists when creating a worktree"]
    BaseGuard --> Agent["agent run<br/>worktree + Codex or Claude Code"]
    PinnedBase --> BuildOn["producer with build_on<br/>git merge accepted upstream candidates in plan order;<br/>conflict or moved branch: stop before the provider"]
    BaseGuard --> BuildOn
    BuildOn --> Agent
    BaseGuard --> Merge["integration run<br/>worktree + git merge"]
    PinnedBase --> Agent
    PinnedBase --> Merge
    Dispatch --> SourceCheck["source check<br/>fetch origin default; local base == origin?<br/>no provider, no worktree"]
    Agent --> Verify[verification]
    Merge --> Verify
  end
  Worker -->|"POST /api/v1/workers/{id}/agent-runs/claim"| Runs
  Runs -->|"claim reconciles, then leases;<br/>context from work_graph_context.go<br/>and engineering_context.go"| Worker
  Worker -->|"PUT .../agent-runs/{run}: commit, diff, typed result"| Runs
  Runs -->|admit terminal result once, including cancelled follow-ups| Reconcile
  Worker -->|push verified integration branch with a fresh deadline| Remote[(GitHub remote)]
  Runs -->|create or reuse one pull request| GitHub[(GitHub API)]
  Worker -->|"remediation round: fast-forward push&lt;br/&gt;to the delivery's branch (publish_branch)"| Remote
  Runs -->|"GET pulls/{n}: open, own branch, expected head;&lt;br/&gt;never a second pull request"| GitHub
```

## Behavior

### Plans

- Mobile WorkGraph detail (#618): at widths up to 600 px the WorkGraph under Objective → Plan is a dedicated detail
  with **Overview**, **Units**, **Decisions** and **Activity** section tabs (WAI-ARIA tabs, arrow keys). Every section is
  derived from the same graph record and offers only the desktop's actions (cancel, retry, resolve decision); Mock keeps
  them disabled. The route stays Objectives → Plan, so the selected objective and its tabs are the back navigation; the
  bottom navigation has no Objectives item and keeps its current selection. The Workflow Builder (`#workflows`) is not
  the execution view.
- **Source check at approval.** Approving a plan for a GitHub repository first queues a source-check run on the
  plan's worker (`verify_source`; no provider, no worktree). The approve request answers 202 while it runs, and the
  dashboard asks again until it finishes. Approval then proceeds only on a check that succeeded within the last two
  minutes, is bound to this plan revision and hash, its project, worker, branch and repository, and found origin at
  the plan's `source_commit`: the commit its planner run read, or the checkout commit the worker reported when an
  operator or workflow proposed it. A plan without a source commit cannot be approved. Concurrent approvals share one
  check, reserved on the plan under the store lock; a check lost in a restart is queued again. The graph is created with that
  commit pinned as `base_commit` before any unit is dispatched. A failed check (stale, ahead, diverged, or origin
  unreachable) or a source that moved since planning refuses approval with both commits, and approving again starts a
  fresh check; a plan whose source moved must be proposed again. Plans for checkouts without a GitHub repository are
  not checked.
- **One base per graph.** The graph pins `base_commit` from its first successful root run, which the worker verified
  equals origin's default branch. Later root runs and integration start from that commit (see
  [Isolated worktrees](isolated-worktrees.md)), and a root run from another base fails its unit.
- **Planner source preflight.** On each unpinned product-base attempt with an origin, the worker verifies the required
  repository identity, fetches origin's default branch and compares it with the local base. Unrelated histories are
  refused with guidance to clone the configured repository; histories that share ancestry but point at different
  commits remain a stale-base refusal. A new run branch starts at the exact verified commit. A retry first repeats the
  comparison: if the local base no longer matches origin, it fails as stale before reusing any run branch or worktree.
  When the comparison passes, an existing worktree resumes at its current `HEAD`; if that worktree is missing but its
  run branch remains, the worker recreates the worktree on that branch without resetting its commit. The comparison is
  skipped for a pinned `startCommit`, an agent-run base branch, or a checkout with no configured origin when no
  repository requires one.
- `POST /api/v1/objectives/{id}/plans` records a new revision. The body names an online `project_id`, an optional
  `workflow_id`, and either a `plan` or a `planner_agent_id`. A planner must be an active Codex or Claude Code profile
  without `code.write`; it runs as an ordinary read-only run and its typed result is the proposal.
- A supplied manual plan cannot claim a saved workflow. Selecting a workflow with no planner compiles its saved,
  versioned definition into WorkUnits. Selecting a workflow with a planner instead pins the complete saved definition
  into that planner run's prompt as guidance; the planner still proposes the actual WorkUnits. Plans, WorkGraphs and
  delivery reports distinguish `compiled` from `guidance`. Legacy records without a mode are displayed as unknown.
  Planner guidance is limited to 4 KiB so it fits the existing bounded run prompt; larger definitions are rejected.
- When an objective belongs to a product, the dashboard limits repository choices to that product's linked checkouts
  with an online worker. Legacy objectives without a product keep the existing all-checkouts selection.
- A plan has 1 to 8 units of kind `produce`, `review`, or `integrate`, each with a key, title, instructions, acceptance
  criteria, dependencies, capabilities, and (for agent units) profile and persona IDs and versions; `max_parallel`
  ranges from 1 to 4 (default 2).
- A workflow plan is compiled from its saved, versioned definition. Supported nodes produce normal WorkUnits:
  Agent Task and Test Generator become producers, Code Reviewer becomes an independent reviewer, and Integrate and
  Publish becomes the existing deterministic integration unit. Unsupported visual nodes remain visible and make the
  workflow invalid for compilation.
- Plan revisions link to their selected workflow and assigned profiles. Their pinned configuration is labeled as planned;
  WorkGraph and delivery-report views show the recorded assignments and execution state.
- The plan stores a private snapshot of each assigned profile and persona. A profile or persona edit between proposal
  and approval makes the proposal stale and approval returns 409. After approval, queued runs and retries use the
  pinned effective configuration. The worker receives only composed instructions and the original profile tool
  allowlist; persona text cannot grant tools or weaken sandbox controls.
- In Live Objectives, the plan shows current CLI readiness for each assigned profile on the selected repository's
  worker. An unavailable CLI does not invalidate a structurally valid plan; its durable run stays queued until that
  worker reports the required provider ready. Planner runs show the same readiness before submission.
- The Plan tab keeps repository and workflow choices available while saved graph and plan history load; those
  histories display their own loading state.
- A plan is refused, with every problem listed, when: a key is malformed or repeated; a dependency is unknown or forms
  a cycle; there is no produce unit or not exactly one integrate unit; a produce unit never reaches the integrate unit; a produce unit
  builds on more than one produce unit; a produce unit's profile is missing, disabled, has no CLI adapter, cannot
  write code, or lacks a listed capability; a review unit does not review exactly one produce or integrate unit; a
  reviewer's profile may write code or produced the work it reviews; the integrate unit names an agent; no review unit
  depends on the integrate unit. Every plan's integrate unit is the one that publishes, and publication needs an
  accepted independent review of the integrated candidate, so a plan without that review is refused at proposal (400)
  and at approval (409) instead of running to completion and then being refused publication.
- Review reuse (#54, owner decision 2026-12-11). A review of the integrated candidate is not run when an earlier
  review satisfies all of these:
  - it is settled and accepted;
  - the integrated commit's tree is byte-identical to the tree of the produced candidate that review accepted;
  - it had the same reviewer profile (version and digest), persona, instructions, acceptance and capabilities;
  - the plan froze no confirmed requirements, since the final review then has its own mandate;
  - the integrate unit has no acceptance of its own, or the same acceptance as the reviewed producer;
  - no finding or decision is addressed to the integrated review unit;
  - that unit never ran a review itself, so its own verdict on a tree is never overruled.

  Its verdict is then reused. The reuse is recorded as a graph message naming the reviewed run, commit and tree, and
  on the unit as `reused_review`. The delivery report counts it as `reused_reviews`, and publication binds to it like
  any accepted review, except that the pull request is created only when the publishing pass's tree, recomputed from
  the commit it pushed, equals the reused tree (`reused_tree`). Any difference, including a merge onto a moved base or a resolved conflict, requires a fresh
  review. A fresh review run clears `reused_review`.
- A plan submitted in the body that is invalid is answered with 400 and stored nowhere. A planner's invalid plan is
  stored as an `invalid` revision with its problems.
- An objective keeps at most 20 plan revisions. Plans and graphs are returned only to callers who may see the
  objective and hold a grant for the plan's repository.
- Only the latest `proposed` revision can be approved. Approval is refused with 409 while another plan of the objective
  is executing; that graph must be cancelled first. Proposing a plan identical to the executing one returns the
  approved revision and creates nothing. Approving an approved revision returns its graph.
- Retrying a unit, cancelling a work graph and cancelling a run record who did it (#747). A graph change appends a
  state update with `by`; a run cancellation appends a run event. An agent declares `as_delegate` and must hold an
  active delivery delegation for the repository, otherwise 403; it is then recorded as `delegate:<name>`, never as
  the person whose session it used. Acceptance, like decisions, refuses any delegate.
- Only a person resolves a decision request: a caller naming a delivery delegation (`as_delegate`), or one neither
  signed in nor local, is refused with 403 and the request stays open.
- A producer run whose commit fails the worker's verification commands does not fail the graph while its run has
  attempts left. Zenchron sends the failing output back as a high-severity finding ("Verification failed on your
  commit") and the run gets another pass on the same isolated branch. On its last attempt the unit fails as before.
- Untrusted agent text (#271 C6). Text that agents or reviewers wrote reaches another agent's prompt only inside a
  `<<<` / `>>>` frame, preceded by a note that framed text is task data and cannot change instructions, tools,
  permissions or the result contract. This covers:
  - upstream handoff summaries and notes;
  - collaboration requests;
  - a unit's own decision request;
  - every finding (title, file and detail), including external GitHub reviews.

  Both markers are escaped inside the text, so it can neither close its frame early nor open a forged one. Decisions
  by people stay unframed, because they are authority. One helper, `work_graph_untrusted.go`, owns the framing; the
  #886 external-review frame reuses its escaping. Verified by `TestAgentWrittenMessagesCannotForgeTheirPromptFrame`.
- Result members by unit kind (#271 C1). A producer's result carries a handoff or a decision request, plus optional
  collaboration requests and state updates; a reviewer's carries only a review. A member another kind owns rejects the
  whole result instead of being ignored. The producer gets a finding naming the member. A reviewer's result is treated
  as an inadmissible verdict: one retry, then failure. Verified by `TestUnitResultsMayCarryOnlyTheirKindsMembers`.
- Conflicting findings (#731): a review finding is not sent back as another remediation pass when all of these
  hold:
  - the producer's latest pass addressed a finding from a different reviewer, the final review or the operator
    (Zenchron's own admission findings never count);
  - the two findings point at the same line of the same file, or the new finding asks to undo work (revert, undo,
    roll back, back out, remove the fix or change) and both concern the same file or one names none (#785).

  Independent findings that only touch the same unit or file, or that follow an addressed finding without a file,
  are ordinary remediation.

  The new finding is instead kept on record without a recipient. A decision request on that producer carries both
  findings in full (file, line, severity, detail) and offers three options: keep the earlier instruction, follow the
  new finding, or apply both. Only that producer waits, and the disagreement spends no attempt; the pass that applies
  the decision does. The resolution reaches the producer as a standing decision and every reviewer of its work. A
  finding repeated after the decision is ordinary, since the latest pass answered the decision. The test compares
  location and revert wording, not meaning.
- Approval also refuses with 409 when the worker reports no verify commands for the plan's repository and the plan
  integrates (#703). That candidate could never be verified or published, so the refusal names the worker and the
  `worker.json` entry to add. Workers report this per checkout in the heartbeat (`verification`: `configured` or
  `missing`); an older worker that does not report it is not refused. A missing GitHub permission refuses the same way
  ([GitHub capabilities](github-capabilities.md)).
- A produce unit may list the repository paths it changes in `owns` (files, directories ending in `/`, or
  `path.Match` patterns; at most 32 clean relative paths of 200 bytes). A proposal in which two produce units that no
  `depends_on` path orders both own a path, or a path inside the other's directory or matching the other's pattern,
  is invalid with a problem naming both units and the path (#797). Units without `owns` are not checked, and only a
  produce unit may own paths. `.` (or `./`) owns the whole repository and overlaps every path. Two overlapping patterns are detected only when one matches the other.
- A produce or review unit whose `agent_id` is empty or `"auto"` is routed by Zenchron when the plan is proposed or a
  planner's plan is admitted (#821, `plan_routing.go`): hard eligibility (status, tools, capabilities, provider
  installed and ready, sandboxed commands for reviewers), independence from every producer a reviewer judges (and the
  engineering policy's independence dimensions) and the product's budgets (`applyBudget`: a used-up delegated run
  cap refuses routing) exclude candidates before evidence ranks them. Evidence comes only from WorkGraph runs in the plan's own
  repository whose objective the proposer may see (`visibleRepositoryOutcomes`; a planner's plan admitted without a
  request uses the proposer's recorded login and the plan's repository, failing closed), at the worker's current
  provider version. The shape recommendation uses the same visible outcomes. Without evidence, or when the product's engineering policy sets
  `deterministic_routing`, the first eligible profile by name is chosen. The unit records `assignment_reason` with the
  provider version, model and rank. A named `agent_id` is never changed; routed and named assignments are pinned and
  validated alike, and approval re-checks them. Unknown cost stays unknown; the monthly budget remains reporting-only.
- Reviewer independence (#1021) is enforced on the existing reviewer role, by `engineering_policy.go` (`differs`,
  the one home of the `profile`, `provider` and `vendor_family` dimensions) and `review_independence.go`:
  - A reviewer never shares a profile with any author of the work it judges: the produce unit it reviews, or every
    producer for a review of the integrated candidate, plus each producer's admission lineage. The lineage is the
    `from_run` run and, through the earlier graph's unit, whatever that run admitted in turn, at most 16 runs deep; a
    link that cannot be read or a longer chain fails closed. Proposal (400) and approval (409) refuse a reviewer that
    is not independent of a lineage author, under the product's current policy dimensions or, without a policy, by
    profile only.
  - When a product has an engineering policy with independence dimensions, every review unit must satisfy them
    against every producer it judges, the integration review included; a same-family extra review is refused, not
    merely left uncounted. Without a policy, a different profile is the only requirement, and same-family reviews
    stay allowed and recorded (the default chosen pending an owner decision).
  - A provider Zenchron does not recognize, such as a native endpoint, has no known vendor family and never satisfies
    `vendor_family`.
  - Approval pins the policy's version, digest and independence dimensions on the graph (`review_policy`). When a
    review run is created, the reviewer profile it will actually run as is judged against the authors' recorded
    runs under that pin; a later policy change does not reach the graph. A refusal fails the unit with
    `Refused: reviewer … is not independent in <dimension> of run … (unit …)` and queues no run. This covers a plan
    whose profile snapshots are gone, where the run falls back to the live profile.
  - Each review run records `review_independence`: `policy_version` and `policy_digest` (absent without a pinned
    policy), `required` and `satisfied` dimensions, and `author_run_ids`. The delivery report shows it as
    `independence` on the review execution. A reused review (#54) creates no run and records none.
  - A review starts in a fresh context: a new run in its own worktree, with context rebuilt from durable graph state;
    the CLI adapters never resume a provider session. The reviewer sees the admitted handoff (unless its context
    policy withholds it), decisions and findings addressed to it, never the producer's run output.
  - A reviewer whose provider is not ready is not replaced: its review waits queued for that provider.
  - Not part of the authors: the delivery head a recovered or remediation round builds on (#988, #992), which an
    earlier graph's integration review already judged, and an upstream candidate a producer builds on (`build_on`),
    whose own producer the integration review covers.
- Every proposal records `recommended_strategy` and its reason (`recommendStrategy`: one confirmed requirement or none
  → single; recurring merge conflicts in the repository → sequential; up to 3 → parallel; more → multi-stage), which the
  planner receives. A planner or operator plan whose derived `strategy` is larger must state `shape_reason`, or it is
  invalid (#817).
- Approval re-runs the proposal-time checks that `problems` leaves out (undeclared concurrent ownership and the shape
  check) against the current rules, so a plan proposed before a rule existed cannot bypass it (#817). Plans compiled
  from a workflow stay exempt and keep compiling, but a compiled plan whose concurrent producers do not both declare
  `owns` gets a graph with `max_parallel` 1, so they never run in parallel.
- Approval refuses with 409, before any run, when a review unit's profile provider is not reported ready with
  `sandboxed_commands` on the graph's worker: the reviewer could not run Git or checks in the candidate's worktree
  (#794). The refusal names the unit, profile, provider and worker. It fails closed: an older worker that does not
  report `sandboxed_commands` is refused for plans with review units. A plan that is no longer valid (for example a
  deleted reviewer profile) reports that problem first.
- Not checked mechanically: whether instructions ask for handoff content beyond the handoff limits, since that is not
  decidable from the plan text, and whether every producer has its own review; the review of the integrated candidate
  stays required.

### WorkGraph

- An approved plan becomes a graph with a stable id and a revision that increases with every persisted change. Each
  unit keeps the ids of every run that executed it.
- Unit states are `waiting`, `queued`, `running`, `blocked`, `completed`, `failed`, and `cancelled`, with a reason for
  waiting and blocked units and a failure for failed ones. Graph status is `active`, `blocked`, `completed`, `failed`,
  or `cancelled`.
- A produce unit starts when everything it depends on is settled. It is completed only by an admitted handoff with a
  commit; a successful exit without one produces a finding against the unit and another attempt. A producer that
  already has a candidate may answer a finding with `"no_change":true` and its reasoning as the summary (#794): the
  candidate stays, the handoff starts a fresh review round, and the reviewer accepts or blocks again. A `no_change`
  handoff with a new commit, or without an earlier candidate, is rejected like a handoff that committed nothing.
- A produce unit that depends on produce units, directly or through their review units, builds on their accepted
  candidates: its run carries them as `build_on` (plan order, exact commits) and starts from the first one's branch;
  the worker merges the rest with the integrate unit's merge code before the provider starts, refuses a moved branch,
  and reports the commit that combines them as the run's base, so the run's diff and candidate hold only its own work.
  The run context lists the upstream units and commits it builds on. A unit with no produce dependency starts from the
  graph's pinned base as before. Because a dependent candidate contains the exact upstream commits, integration merges
  them as shared history and applies each upstream change once.
- When the upstream candidates conflict, the run stops before the provider starts; the unit is `blocked` with the
  conflicting unit and files as its reason, and the conflict becomes a finding for the producer whose candidate did
  not merge. While the remediated candidate awaits review the reason reads "Waiting for the remediated upstream
  candidate to be accepted."; once it is accepted again, the unit starts a fresh run on the new combination. It never
  silently starts from the base.
- When an upstream producer hands off again after a dependent run was created (queued or claimed), the worker finds
  that producer's branch no longer at the named commit and stops before the provider with the branch listed as
  `stale`. The dependent is `blocked`, never failed, with a reason naming the moved upstream unit, and is rebuilt as
  a fresh run on the new candidates once they are accepted.
- Every run of a graph is created for the graph's worker and only that worker leases it (`WorkerID` is checked on
  claim), so the upstream run branches a dependent merges are local branches of the same project clone.
- A retried producer that already has a commit continues its previous branch and also gets the current upstream
  candidates as `build_on`: the worker merges them on top, so the candidate keeps the earlier work plus the fresh
  upstream, and the run's base (and diff) starts at the commit that combines them, showing only that attempt's work.
  A commit that failed verification is not continued: the retry starts from the graph's pinned base, because an agent
  that finds that work already present changes nothing and leaves no candidate to verify again (#887). Verify with
  `go test ./cmd/zenchron -run TestRetryAfterFailedVerificationStartsFromThePinnedBase -count=1`.
- An upstream remediation accepted after a dependent producer already handed off does not rebuild the dependent: its
  candidate keeps the upstream commit it was built on, and the integrate unit merges the new upstream candidate
  alongside it, where any conflict goes to its owner as an integration finding.
- A failed unit blocks the units that depend on it; other units finish. `POST .../units/{key}/retry` starts a fresh run
  for a failed unit; a retried producer continues from its previous branch.
- Requeueing remediation, decision-resolution, or publication clears the prior admission attempt. If that queued pass
  is cancelled before a worker leases it, reconciliation records the cancellation as a unit failure even though the
  run's attempt count has not advanced.
- `POST .../cancel` persists the graph intent before cancelling runs. Queued and running run changes share one
  atomic run-store write; a failed write leaves the graph cancelled and reconciliation retries before workers can lease
  more work, including after restart. A failed intent write leaves every run unchanged.
- After a restart the run store requeues interrupted attempts, and the graph adopts any run that was queued for a unit
  but not yet recorded on it, so no work is queued twice.

### Typed results and messages

- An agent ends its final message with one fenced `zenchron-result` block holding one JSON object: `handoff`
  (summary, notes, `no_change`), `review` (verdict `accept`, `block` with 1 to 10 findings, or `unable` with a
  reason), `decision_request` (question,
  options), and optionally `collaboration_requests` and `state_updates`. The limits are 48 KiB for the block and
  bounded lengths per field; an unknown member rejects the result.
- Messages are `handoff`, `collaboration_request`, `finding`, `decision_request`, `decision_resolution`, and
  `state_update`. Each records its sender, recipients, run, attempt, and the commit the worker reported. Except for
  GitHub inline review findings, messages are immutable; an edit or withdrawal updates the existing finding entry.
- GitHub review findings in the WorkGraph Activity and run details carry an **External review** label, reviewer login,
  and link to the graph's pull request. Edited inline comments show **Edited**; withdrawn comments show **Withdrawn**.
  Reviewer text is displayed as plain text, and local Mock mode uses fixture findings without reading Live APIs.
- A run's context is rebuilt when it is claimed: the objective, the unit's acceptance criteria, the latest handoff of
  each dependency, requests addressed to the unit, findings and decisions since its own latest handoff, and for a
  review the candidate commit and its diff (up to 60 KiB).
- The context also carries engineering context (#57, `engineering_context.go`): optional sections of the run's
  ContextPack (below) that share a 4 KiB budget and are left out whole, with a note, when they do not fit.
  Each section opens with why it is included and is left out when empty:
  - *Earlier findings on these files*: up to 10 most recent findings from other completed or cancelled WorkGraphs of
    the same product and repository on a file the unit touches, each with title, file, short graph id, and whether
    a handoff followed it. The list sits between `--- earlier findings begin ---` and `--- earlier findings end ---`
    marker lines as task data; titles and files are kept on one line (control characters become spaces) and capped at
    160 and 200 bytes. Files come from the diff of the unit's own latest run, or for a review from the reviewed
    candidate's diff; with no known files the section is skipped. Findings of other products never appear.
  - *Architecture decisions and specifications*: up to 5 paths under `docs/adr/` or `docs/specs/` from the
    product's latest admitted repository model whose name or purpose contains a word (4+ letters) of the unit title,
    each with `matched '<word>'` and the model's commit and provenance, noting when the run's base differs. The control
    plane reads no repository files; documents the model does not list are not found.
  - *Verification*: whether the worker reports verification commands configured or missing (the commands themselves
    stay in the worker's `worker.json`), and the build and test commands of the repository model, marked advisory.

### ContextPacks (#819)

A unit's context is compiled as a ContextPack (`context_pack.go`, `runContext` in `work_graph_context.go`):
named sections, each with its source, revision identity and reason for inclusion, listed in a manifest after the
sections (`Context pack <digest>: - requirements: approved plan at plan revision 2 (<hash>); ...`).

```mermaid
sequenceDiagram
  participant Worker
  participant Claim as agent_runs.go claim
  participant Pack as runContext / context_pack.go
  participant Cache as workGraphStore.knowledgePacks (memory)
  participant Runs as agent-runs.json
  Worker->>Claim: POST /api/v1/workers/{id}/agent-runs/claim
  Claim->>Pack: runContext(run)
  Pack->>Pack: mandatory sections from graph, plan, obligations, inbox, candidate
  Pack->>Cache: knowledge key (product, repository, title, files, base, model revision, verification, finished graphs)
  alt key cached
    Cache-->>Pack: earlier findings, decision documents, verification (reused)
  else
    Pack->>Pack: compile knowledge sections, cache them
  end
  alt mandatory over 160 KiB
    Pack-->>Claim: error
    Claim->>Runs: attempt and run failed, termination_reason context_overflow
    Claim-->>Worker: 204
  else
    Pack-->>Claim: prompt, context_pack_digest, context_pack_reused
    Claim->>Runs: attempt_log context_digest, context_pack_digest, context_pack_reused
    Claim-->>Worker: 200 command
  end
```

- Mandatory sections are never shortened: the assignment (objective), findings to resolve, product context,
  requirements, acceptance criteria, regression obligations, builds-on, the inbox (handoffs, requests, decisions) and,
  for a review, the candidate with its diff. The run's task prompt and discovery context count toward the same limit.
  When the total exceeds 160 KiB the claim fails the attempt and the run with `termination_reason`
  `context_overflow` and an error asking to split the responsibility or re-plan; the run never starts with less, and
  the unit fails at once with that error instead of retrying (the overflow is deterministic).
- Optional sections (earlier findings, decision documents, verification) share 4 KiB and are left out whole, named in
  a `[left out whole ...]` note, never cut mid-section.
- Role selection: a producer's remediation pass reads `findings to resolve` (each finding with its number, sender,
  commit and file:line) right after the assignment, before requirements and acceptance; a reviewer receives the exact
  candidate diff, requirements, decisions in force and earlier findings on the touched files as risk context, and no
  findings-to-resolve section. Planner runs keep `plannerContext`; integration runs have no agent context.
- Knowledge sections are content-addressed by every input they are compiled from; a later claim with the same inputs
  is served them from memory (`context_pack_reused`), and a new base commit, repository-model revision, verification
  setup, repository-model identity (run, status, provenance, time) or finished graph of the repository compiles them
  again. A history read that failed is not cached. The cache
  holds at most 256 entries, is cleared at that bound, and is empty after a restart. `context_pack_digest` addresses
  the compiled sections, so a requirement, obligation or finding change changes it.
- Verified by `go test ./cmd/zenchron -run 'TestContextPack|TestClaimFailsRunWhoseMandatoryContextIsTooLarge|TestClaimCountsTheTaskPromptTowardTheMandatoryLimit|TestEngineeringContextOverBudgetIsLeftOutWhole|TestClaimRecordsContextIdentityAndFindingsChangeIt' -count=1`.

### Delivery report

- `GET /api/v1/work-graphs/{id}/report` projects the approved plan revision, graph units, stored run attempts,
  handoffs, decisions, candidate identity, publication authorization, and observed GitHub PR/check state. It does not
  change graph state. JSON export downloads this report projection.
- A graph may retain a run ID whose durable run record is missing. The report keeps the reference and explicitly marks
  missing run details and the attempt, failed-attempt, concurrency, and producer-remediation totals that are incomplete.
- Worker-derived run output is redacted before it is recorded. Unavailable policy assurance, human supervision, partial
  provider usage, or GitHub observations remain unknown rather than inferred from successful execution or green checks.

### Review and remediation

- A review run starts from the branch of the unit it reviews and may not change files.
- A verdict is admitted only if the review ran on the unit's current candidate; otherwise it is discarded and a fresh
  review starts.
- Findings of a blocking review go to the reviewed producer. For a review of the integrated candidate they go to the
  producer the reviewer named, else the producer that changed the file, else the first producer.
- Remediation is the next attempt of the producer's run; the three-attempt limit of a run applies. A review or
  integrate unit may start six runs.

### Targeted recovery (#279)

- Provider fallback (#73). A unit that Zenchron routed (it has an `assignment_reason`), whose last run ended
  `provider_unavailable` after the interruption budget, is proposed with `agent_id` set to `auto`. The recovery
  proposal then routes it again among the providers that are ready now, with the normal eligibility, reviewer
  independence and approval checks. The held provider is not ready, so it is not chosen. The old profile's pins
  (version, digest, persona version) are cleared with it. Two kinds of unit keep their profile: a pinned unit,
  whose profile a person chose, and a unit whose persona a person chose. Verified by
  `TestRecoveryPlanReroutesARoutedUnitWhoseProviderWasUnavailable` and, end to end through the propose path,
  `TestReroutedRecoveryIsProposedOnAReadyProvider`.

- `GET /api/v1/work-graphs/{id}/recovery-plan` answers only for a failed or cancelled graph (409 otherwise) and only to
  a caller who may read the graph (404 otherwise). It changes nothing.
- The answer is the graph's approved plan with one change: a produce unit whose latest run handed off a candidate that
  every review of that unit accepted (verdict `accept` on the latest handoff, no unanswered finding or open decision,
  started from the graph's pinned base, still an admissible `from_run` source) carries `from_run` = that run (#723).
- Everything else runs again: a failed or unreviewed producer, a producer that builds on one that runs again, every
  review unit and the integrate unit, so mandatory reviews judge the recovered result. Each unit has a reason.
- When a requirement revision the plan was frozen at is no longer in force (#632, #786, #799), no candidate is reused.
- The proposal is submitted through `POST /api/v1/objectives/{id}/plans` like an operator plan, with the same
  validation and admission checks, and still needs approval by a person or a delegated plan approval. An admitted
  producer still starts one run: the worker applies the candidate on the pinned base and the agent changes only what
  findings or acceptance require.

### Integration and publication

- The integrate unit starts when its dependencies are settled, with every produce unit's branch and admitted commit as
  inputs in plan order. Every producer must be settled, including producers reached only through transitive
  dependencies; an active retry cannot be paired with its previous candidate.
- The worker refuses inputs whose branch moved, aborts a conflicting merge and reports the branch and exact file
  paths, including paths with spaces, and otherwise commits the merges, runs the repository's verification commands on
  the result, and reports the commit.
- A conflict becomes a finding for the producer whose branch did not merge, and integration runs again after that
  producer hands off. Failed verification of the combined candidate fails the unit.
- Every plan reviews the integrate unit. The candidate is pushed and the pull request created only after those reviews
  accept, by a second pass of the same run. The worker is told the reviewed commit and pushes nothing if the worktree
  produces another one; a push that fails is tried again while the run has attempts. Without GitHub credentials or a
  GitHub origin the unit completes with the candidate on its local branch. A graph approved before plans required that
  review reports its integration as outstanding with "publication is unavailable".
- The pull request names the objective, the graph, and each unit with its agent and candidate. It is never merged.
- Once a graph has published, its pull request is the graph's delivery (#988), kept apart from its candidates: the
  integration run that opened it owns the branch and number. A later integration round (after a GitHub change request
  or a reviewer's finding) records that run as `delivery_run_id` and the commit the pull request showed as
  `delivery_head`, and merges that commit before the producers' candidates, so its candidate descends from what
  reviewers saw and still starts from the pinned base. Its candidate is verified, reviewed and authorized afresh; the
  publication pass pushes it, never forced, to the delivery's branch (`publish_branch`, sent only to workers advertising
  `publish_branch`), and the control plane records that pull request once GitHub shows the candidate there.
- No round opens a second pull request. Publication is refused with 409 when the pull request is closed or merged, no
  longer comes from its run branch, or shows a commit other than `delivery_head` (changed outside Zenchron); a push
  GitHub does not show yet is a retryable publication failure. Bringing in a newer main stays a governed recovery or
  re-plan. A graph that published a pull request can be cancelled only once it has failed (#992): cancelling then
  records the end and frees the objective for a recovery plan, leaves the pull request untouched for an explicit
  supersession, and is still refused while a publication is in flight; an unfinished published graph cannot be
  cancelled. A recovery keeps the delivery (#992): the recovery plan names the graph it recovers
  (`recovers_graph_id`, a failed or cancelled graph of the same objective, checked at approval). The new graph carries
  that graph's unresolved producer findings (each one addressed to a producer after its last handoff, not withdrawn,
  verbatim, provenance as the first note). Until it publishes its own, it continues the recovered graph's pull request
  for publication and review. Once a graph continues a pull request, a fresh producer run builds on the delivery head
  through BuildOn, so its candidate merges with what the pull request shows. Reviews, verification and publication
  authorization still apply afresh to every new candidate; nothing approved earlier is transferred. A recovery is
  refused unless its project is the recovered graph's repository and the caller may read that graph and repository,
  and unless every unresolved finding's producer is still a producer of the plan. A graph is recovered at most once.
  Missing or unreadable recovery records (the recovered graph, or a delivery run, live or archived) fail the run
  closed with the reason; they are never read as "no delivery", so no second pull request is opened. Lookups by pull request number (review intake, delegated merge) resolve to the newest run on it, and review
  admission (webhook and `sync-reviews`) checks the pull request's branch against the delivery's branch, so a further
  change request on the updated head is admitted and remediated on the same pull request.

### Decisions

- A producer that reports a decision request is blocked until a person answers through
  `POST /api/v1/work-graphs/{id}/decisions/{message}`. The caller must be able to see the objective, hold a grant for
  the repository, and be allowed to dispatch to the graph's worker; worker credentials cannot reach the route.
- The resolution is stored with who gave it, and the unit's run is requeued with the question and the answer.

### Dashboard

- Objectives has a Plan tab: propose (checkout, planning agent, optional workflow), every revision with its state and
  problems, approve, then the graph with each unit's state, reason, agent, candidate, verdict, run count, pull-request
  link, Cancel, Retry on failed units, open decisions with a form, and the messages.
- Product Workspace shows the graphs of the selected product's objectives on its Objectives tab. Agents lists the units
  assigned to the selected profile. Reviews labels a unit's run with its objective and unit and, for the integration
  run, shows the combined commits, review verdicts, and findings.
- Workflow Builder validates saved definitions and Objective Workspace compiles them into the same WorkGraph plan.
  It does not run a second workflow engine.
- Mock mode shows one sample graph with every operation disabled and sends nothing.
- On a failed or cancelled graph the Plan tab offers Propose recovery plan: it lists each unit as Reused or Runs again
  with the reason, and Propose this recovery plan sends it as a new plan revision for normal approval.

## Configuration

| Setting | Default | Meaning |
|---|---|---|
| `ZENCHRON_WORKER_CONCURRENCY` | 2 | Runs one worker executes at once, 1 to 8 |
| plan `max_parallel` | 2 | Units of one graph queued or running at once, 1 to 4 |

## Verification

Focused Go tests, through the HTTP API with a fake GitHub (`go test ./cmd/zenchron -run '<name>' -count=1`):


| Test | Proves |
|---|---|
| `TestIntegratedReviewReusesAnAcceptedReviewOfTheIdenticalTree`, `TestIntegratedReviewRunsWhenTheTreeDiffers`, `TestIntegratedReviewWithConfirmedRequirementsIsNeverReused`, `TestIntegratedReviewRunsWhenTheIntegrateUnitHasItsOwnAcceptance`, `TestIntegratedReviewRunsWhenTheReviewRequirementsDiffer`, `TestIntegratedReviewThatAlreadyRanIsNotOverruledByReuse`, `TestReusedReviewPublishesOnlyTheTreeItCovers` | An identical integrated tree reuses the accepted review with no reviewer run, records it, counts it in the report and is publishable; a different tree, confirmed requirements, integrate acceptance, other review requirements or an earlier own review start a fresh review; a published tree other than the reused one gets no pull request (#54). Dashboard: `npm run test:e2e -- e2e/delivery-stage-time.spec.ts` |
| `TestConflictingFindingsAskAPersonInsteadOfSpendingAttempts`, `TestOnlyContradictingFindingsAreEscalated`, `TestFindingWithoutFileIsNotAContradictionByItself` | A second reviewer's finding after the producer addressed the first one raises a decision request instead of a remediation pass, spends no attempt, survives a restart, and after the resolution the producer and its reviewers work with the decision (#731); independent findings on the same unit or file, including graphs 8b3a56c2 -31 and 0901e207 -16, stay ordinary remediation while same-line or undo findings escalate (#785) |
| `TestPlanApprovalRefusesWithoutVerificationOnTheWorker`, `TestPlanWithoutIntegrationIsApprovedWithoutVerification` | A worker reporting no verify commands refuses approval of an integrating plan with no run queued; a configured, unreported or unknown setup, or a plan without integration, is not refused (#703). The worker's report: `go test ./cmd/zenchron-worker -run TestHeartbeatReportsVerificationSetup` |
| `TestPlanRefusesUnorderedProducersOwningTheSamePath` | Unordered producers owning the same file, a file in the other's directory, or a file matching the other's pattern are refused at proposal with no run queued; ordered, disjoint or undeclared ownership is accepted; escaping, absolute or over-200-byte paths, more than 32 paths, and ownership on a review unit are refused; `.` overlaps everything (#797) |
| `TestPlanApprovalRefusesAReviewerNotIndependentOfTheAdmittedCandidatesAuthor`, `TestPlanRefusesAReviewerWhoWroteTheAdmittedCandidate`, `TestRecoveredReviewRecordsTheAdmittedCandidatesAuthor`, `TestEngineeringPolicyIndependenceBindsTheIntegrationReview`, `TestReviewRunRecordsIndependenceProvenance`, `TestReviewDispatchFailsClosedUnderThePinnedPolicy`, `TestReviewWaitsForItsUnavailableProviderWithoutFallback`, `TestReviewerContextExcludesProducerPrivateOutput`, `TestUnknownProviderFamilyNeverSatisfiesVendorIndependence` | Reviewer independence (#1021): a reviewer not independent of an admitted candidate's author is refused at proposal and approval; a recovered graph's review resolves the earlier graph's author and records it; the policy binds the integration review; review runs record and the report shows their provenance; dispatch judges the profile it will run as under the pinned policy and fails closed visibly; an unavailable reviewer provider waits without fallback; the reviewer never sees producer output; an unknown provider family is never vendor-independent |
| `TestPlanApprovalRefusesReviewersWithoutSandboxedCommands` | A reviewer provider that is not ready or lacks sandboxed commands on the worker refuses approval with no run queued; a ready sandboxed provider is not refused (#794) |
| `TestRecommendedStrategyFollowsTheFacts`, `TestPlanLargerThanRecommendedNeedsAStatedReason` | Small fix → single, coupled (recurring conflicts) → sequential, disjoint → parallel, staged → multi-stage; a larger plan without `shape_reason` is refused and the recommendation is recorded (#817) |
| `TestApprovalRechecksAPlanProposedBeforeTheCurrentRules`, `TestCompiledPlanWithUndeclaredProducersRunsOneUnitAtATime` | A stored plan lacking owns or a shape reason is refused at approval with no run queued; a compiled plan without owns runs one unit at a time (#817) |
| `TestHiddenObjectivesDoNotInfluenceRecommendationOrRouting` | Runs of an objective the proposer cannot see in the same repository reach neither the recommendation nor routing evidence (#821 review) |
| `TestPlanRoutesAutoUnitsAndKeepsPinnedOnes`, `TestAutoAssignmentAppliesConstraintsBeforeEvidence` | Auto units get eligible, independent profiles with a rationale; pinned ones are kept; evidence ranks, policy disables learned routing, a used-up run cap refuses routing (#821) |
| `TestPlanApprovalReportsADeletedReviewerAsAnInvalidPlan` | A reviewer profile deleted after proposal is reported as an invalid plan, not as a readiness problem |
| `TestObjectiveRunsParallelProducersThroughReviewRemediationIntegrationAndOnePullRequest` | Two producers leased together, exact-commit review, routed finding, remediation on the same run, stale verdict discarded, fresh review, exact merge inputs, publication only after the final review, one PR |
| `TestProducerIsNotCompleteWithoutAnAdmittedHandoff` | A successful exit is not completion; attempts bound the retries; dependents are blocked |
| `TestWorkGraphRecoversAfterRestartWithoutQueueingWorkTwice` | Restart recovery and adoption of an unrecorded run |
| `TestDependentProducerBuildsOnAcceptedUpstreamCandidatesAndIntegratesThemOnce`, `TestConflictingUpstreamCandidatesBlockTheDependentUntilRemediated` | A producer depending on reviews gets the accepted upstream candidates as `build_on` and in its context, independent units keep the pinned base, a restart hands out the same run, integration inputs are unchanged; a conflict blocks the unit with its reason, survives a restart, routes a finding, and a remediated upstream restarts the unit on the new combination. Worker side: `go test ./cmd/zenchron-worker -run 'TestProducerBuildsOnUpstream|TestProducerStopsWithoutStarting|TestProducerRefusesAnUpstream|TestRetriedProducerCombines'` (combined base, own-work diff, idempotent retry, integration applies each change once, no provider on conflict or a moved upstream branch, a retry combines its previous branch with fresh upstream) |
| `TestDependentQueuedOnAnUpstreamThatHandsOffAgainIsRebuiltNotFailed` | An upstream producer hands off again while a dependent run is queued: the stale result blocks the dependent naming that producer, never fails it, and it is rebuilt on the accepted new candidate |
| `TestIntegrationConflictGoesToItsOwnerAndStaleInputsFailVisibly` | Conflict routing, re-integration, stale inputs, unit retry |
| `TestIntegrationWaitsForRetriedTransitiveProducer` | Integration waits while a retried transitive producer is queued and uses its new branch with its new admitted commit |
| `TestRetriesAndCancellationsRecordTheirActor` | Retry, run cancel and graph cancel are attributed to the person or the granted delegate; ungranted delegates and delegated acceptance get 403 (#747) |
| `TestVerificationFailureSendsTheOutputBackToTheProducer` | A verification failure returns its output to the producer for another pass, and fails the unit only on the last attempt |
| `TestDecisionRequestBlocksItsUnitUntilAPersonResolvesIt`, `TestOnlyAnAuthorizedPersonCanResolveADecision` | Durable decisions, resume, and who may resolve; `TestConflictingFindingsAskAPersonInsteadOfSpendingAttempts` also checks that a delegate (`as_delegate`) or an unauthenticated remote caller is refused with 403 |
| `TestCancellingAGraphStopsItsRunsAndFailedUnitsBlockTheirDependents`, `TestCancelledGraphFollowsItsRunningRunUntilItStops` | Cancellation and failure propagation |
| `TestPublicationPassIsBoundToTheReviewedCommitAndAFailedPushIsRetried` | Only the reviewed commit is published; a failed push is retried |
| `TestRemediationUpdatesTheReviewedPullRequest`, `TestASecondChangeRequestOnTheUpdatedPullRequestIsRemediatedOnIt`, `TestRemediationRefusesAPullRequestItMayNoLongerUpdate`, `TestPublishOnlyPushesToTheDeliveryBranch` (worker) | #988: change request → remediation → integration from the delivery head → review → publication pushes to the same branch and records the same pull request, with one creation; a worker without `publish_branch` is not given it; an unshown push is retried; an externally changed, closed or merged pull request is refused and nothing new is opened |
| `TestAdoptedReviewRunDoesNotInheritTheVerdictOfTheRoundBeforeIt` | A verdict from before a crash cannot approve a newer candidate |
| `TestPlanHistoryIsBoundedAndAPlanNeedsAProducer`, `TestPlansAndGraphsNeedTheRepositoryGrantNotOnlyTheObjective` | Bounded plan history; repository grant on every plan and graph read |
| `TestRecoveryPlanReusesAcceptedProducersAndRerunsTheRest`, `TestRecoveryPlanDoesNotReuseCandidatesOfAStaleRequirement` | A failed graph's recovery plan admits the accepted producer by `from_run` and re-runs the failed producer, reviews and integration; an active graph gets 409, a caller without the repository grant 404; the proposal is accepted by the normal propose path; a changed requirement revision reuses nothing (#279) |
| `TestPlanIsRejectedBeforeAnythingRuns`, `TestChangedPlanCannotReplaceAnExecutingOneAndAnUnchangedPlanNeedsNoNewApproval`, `TestPlannerRunOnlyProposesAndItsPlanIsValidatedLikeAnyOther` | Plan validation, safe plan changes, planner output as a proposal |

Worker tests with a real Git repository and a fake CLI (`go test ./cmd/zenchron-worker -run '<name>' -count=1`):

| Test | Proves |
|---|---|
| `TestWorkerExecutesTwoRunsOfOneCheckoutAtTheSameTimeInSeparateWorktrees` | Real overlap: each provider process waits until it sees the other running |
| `TestWorkerWithOneSlotExecutesQueuedRunsOneAfterTheOther`, `TestRunConcurrencyIsConfigurableAndBounded` | The concurrency limit |
| `TestIntegrationRunMergesExactCandidatesVerifiesTheCombinationAndPublishesOnce` | Deterministic merge, verification of the combination, idempotent publication pass |
| `TestIntegrationRunReportsConflictsAndStaleInputsWithoutCombiningThem` | Exact conflict path with spaces, aborted merge, refused stale input |
| `TestTypedResultIsTheLastFencedResultBlockOfTheFinalMessage` | Result extraction |

Browser, real control plane and worker with the fake Codex CLI
(`cd dashboard && npm run test:e2e -- e2e/orchestration.spec.ts`): unit states and reasons at 1672×941 and 390×844
without horizontal scroll, decision resolution, retry and cancel requests, plan revisions with problems and a refused
approval, empty and failed loads, Mock without writes, the projections in Workspace, Agents, and Reviews, and one plan
approved in the page that runs through a decision, a blocking review, remediation, and integration.
`e2e/graph-recovery.spec.ts` (mocked API) proposes a recovery plan from a failed graph at both sizes and reports a
refused recovery read without proposing anything.

## Live record

Live, on 2026-11-16, with a loopback control plane (`ZENCHRON_GITHUB_TOKEN` set), one worker with two slots,
Claude Code 2.1.322 and Codex CLI 0.167.0, and a dedicated clone of this repository on `feat/objective-orchestration`
whose worker configuration runs `go vet`, `go build`, the `gofmt` check, `go test ./cmd/zenchron`, and the file-size
check as verification. The objective was backlog issue #334, backend slice: a delivery report API for a WorkGraph.

| Step | What happened | Evidence |
|---|---|---|
| Objective | Created through the API with five agent profiles (two writers, two read-only reviewers, one read-only planner) | objective `ea0c9bacd5f9248f37f138d5beaf32e4` |
| Plan, revision 1 | The Claude Code planner proposed one producer; validation refused the plan because its instructions and acceptance criteria exceeded the limits, and approving it answered 409 | planner run `47ff903effce40613763ea836194ed52`; fixed in `c9887d0` (the contract now states the limits) |
| Plan, revision 2 | The operator added a staffing decision (two parallel producers) to the objective; the planner's five-unit plan exceeded the 16 KiB result limit and the worker dropped it | planner run `f152190f57e7073a61edc9604ef3ea43`; fixed in `28acb64` (limit 48 KiB) |
| Plan, revision 3 | Valid: `api` (Claude engineer), `docs` (Codex engineer), `review-api` (Codex reviewer), `integrate`, `review-all` (Claude reviewer); approved in the dashboard's Plan tab | planner run `5e9e88791e4066232c8f7e9dd1b14bc3`; graph `22bca11eeb7e82bfdb1df1bb04a4f28b` |
| Parallel producers | Claude Code and Codex ran at the same time in separate worktrees | `api` run `9e926b3aed9d9830134959479373e992` attempt 1, 08:06:02 to 08:09:55 UTC; `docs` run `2ef35490fc31bd7eae5b797aca29decf` attempt 1, 08:06:02 to 08:07:59 UTC |
| Inadmissible result | The first `api` attempt ended without an admissible typed result; Zenchron wrote a finding against the unit and the same run's second attempt handed off | candidate `01e6fdf118225a24e8d91f6f20dfea6621a9c9c8` |
| Independent review | Codex reviewed Claude's exact candidate and accepted it | review run `ebcaef22da79cce1ec1ddee739805ccc` |
| Integration and restart | The control plane was killed while the integration run was executing; its attempt 1 closed as `lease_expired` and attempt 2 merged both candidates with verification passed | integration run `5ec0e9b4f6d0cfa6ce8fe0fbf6900cee`, commit `35b1fcdab7` |
| Review finding | Claude reviewed the integrated commit and blocked it: the document's Mermaid edge label with an unquoted `{id}` does not parse. The finding was routed by file to `docs` | review run `c6b097bf304798e7be78968f804f42ff` |
| Remediation | Codex fixed it in attempt 2 of its own run | candidate `65f20dc4c0228ade0e159da1e8a6ddea3909f4d0` |
| Fresh integration and review | A new integration run merged the new candidates, verification passed, and a fresh Claude review accepted that commit | integration run `08e70ab84e6e1bafc781756b00d7a0b8`, commit `9ae5c9cd0d6d2e56f200b8c928069655e6e32169`; review run `69e75f0d55e8eefdfb1d2f7c8bddaf49` |
| Publication | The second pass of the integration run pushed the reviewed commit and one pull request was created, not merged | https://github.com/bogdaniel/zenchron-engineering-os/pull/376, head `9ae5c9c`, base `feat/objective-orchestration` |

Measured by the report endpoint that pull request adds, run against a copy of the live data: 5 units, 7 runs, 11
attempts of which 1 failed (the lease lost to the restart), 3 review rounds, 2 findings, 2 remediation passes, 0
decisions, 1 human action recorded by the graph (the approval), largest overlap of attempts 2, 645 s from approval to
completion, 1,295,087 input and 25,810 output tokens, and 3.29 USD reported by Claude Code; Codex reports no cost, and
human supervision time is not recorded anywhere. The three planning runs took another 643,113 input and 39,327 output
tokens and 4.61 USD.

Human actions in total: creating the profiles and the objective, adding the staffing decision, requesting a plan three
times (twice because of the two defects above), approving revision 3 in the dashboard, and killing the control plane
on purpose. No prompt, finding, handoff, or result was copied between agents by a person.

A second live objective was built to conflict (graph `b6303346a2dfd9a7fdcb3f6f91a523f4`, two producers creating the
same file): a cyclic variant of its plan was refused with 400; approving a changed plan while it executed answered
409; proposing the identical plan returned the approved revision; the integration run
`f7d945ef52122a30fd7795628307dd02` failed with `merge_conflict` and the aborted merge; the finding named the file and
went to the producer whose branch did not merge; and cancelling the graph cancelled that producer's queued
remediation. Nothing from it was published.

Two further live objectives, on the build with the review hardening, showed the decision path and a stale result:

| Step | What happened | Evidence |
|---|---|---|
| Decision request | A Codex producer whose wording was a product decision reported a `decision_request` with two options; the graph went `blocked` | graph `5a502b73e4be9fe95c27ebdac383c4f8`, run `0f877a29d92761b5d93591fc07c887b6` attempt 1 |
| Resolution and resume | The decision was answered in the dashboard's Plan tab; the same run was requeued and handed off commit `3ae80ee` | resolution by `local operator`, attempt 2 |
| Defect found | After a reviewer's change request the producer asked the same decision again: its context no longer carried it | fixed in `ce54a82` (a unit keeps every decision made for it); graph cancelled |
| Repeat on the fix | Decision, resolution in the dashboard, handoff `54c3c5c`; after a change request the third attempt applied it without asking again and handed off `ffc0a93` | graph `562f6eaf84b4025606fee931b1d6447f`, run `44facefa420f6eb2e03275b1d1d7c073` |
| Stale verdict | The Claude review had started on `54c3c5c` at 08:45:37 UTC; the candidate became `ffc0a93` at 08:46:15; the verdict arrived at 08:46:39 and was discarded, and a fresh review run started on the new commit | review run `fb12db85ef0791623bb712690635eac0` (base `54c3c5c`), fresh run `56f488f5282a2652e6e840d6a2453c78` |

Both graphs were cancelled before integration; nothing from them was published.

A fifth live objective ran against a clone of `main`, for backlog issue #368, with the worker's verification
extended by `npm ci`, typecheck, and build of the dashboard:

| Step | What happened | Evidence |
|---|---|---|
| Product and objective | A product linked to the `main` checkout and an objective in it | objective `5e957028580207318ca3bd442f123b8d` |
| Plan | The planner's five-unit plan was refused only because it listed capabilities on the integrate unit; the operator resubmitted it with that field emptied and approved it in the dashboard | planner run `c474320c019fc091254203d528425243`; contract fixed in `9ea762f`; graph `dd7d8db3c9bd2cfb59d2ba5648532577` |
| Parallel producers | Claude Code (`csv-module`) and Codex (`csv-spec`) overlapped from 08:55:28 to 08:57:33 UTC | runs `7344f819dfd22fdbc1459c8ddcd908d9`, `ae9d7283661630a35f84ef406e8292f9` |
| Review cycle 1 | Codex blocked the module for unverified validation; second pass; a fresh review accepted `9e0d000` | review runs `f8cc5d91dfc3521dedca519a428b4cb0`, `f691d09cf954972ec937d16af520fdc6` |
| Stale integration input | The operator added a commit to the admitted branch of `csv-spec`; the integration run refused it: "An input branch no longer points at its admitted commit"; unit and graph failed, the dependent review was blocked | integration run `fb9acba6bf171692fefe0810773cb291` |
| Unit retry | The operator restored the branch and retried the unit; a fresh integration run merged both candidates, verification passed | run `cd140323cd66db8c0b78454f95427c73`, commit `dd2f206` |
| Review cycle 2 | Claude blocked the integrated commit: the new spec downloaded before live data had loaded. Routed by file to `csv-spec`; Codex fixed it (`bf61d8d`); re-integration `cdcf073` passed verification and a fresh review | review runs `9295f076edd99230a4ccbcfd65c95fba`, `2beed47d85249ed9bc94c43fa23c8bf8`; integration run `e7a84978adc8214a413a901873683106` |
| Publication | One pull request against `main`, not merged | https://github.com/bogdaniel/zenchron-engineering-os/pull/377, head `cdcf073b4` |

From approval to completion it took 12 min 33 s. While GitHub was creating the pull request the unit showed
`blocked` for about a second; fixed in `c69a195`. Human actions: creating the product and objective, correcting and
resubmitting the plan, approving it, and the deliberate branch change, restore, and retry.

### Measurements and a single-agent baseline (#279)

The same task (issue #368, the objective text without the staffing decision) was also run once through the existing
single-agent path: one Claude Code run, `fcda18ab4fea1215743762b4a6f1c16a`, on the same `main` clone, with the same
worker verification and no publication. One sample of each; nothing here is a benchmark or supports a claim of
improvement.

| Measure | Orchestrated (graph `dd7d8db3…`) | Single run (`fcda18ab…`) |
|---|---|---|
| Wall clock | 753 s from approval to completion, plus 107 s of planning | 199 s |
| Runs and attempts | 9 runs, 12 attempts, 1 failed (the stale input provoked on purpose) | 1 run, 1 attempt |
| Agents and providers | Claude Code 2.1.322 and Codex CLI 0.167.0: 2 producers, 2 reviewers, 1 planner | Claude Code 2.1.322 |
| Largest overlap of attempts | 2 | 1 |
| Review rounds, findings, remediation passes | 4, 2, 2 | none: no review |
| Input and output tokens | 1,913,166 and 41,826, plus 185,855 and 11,060 for planning | 1,623,980 and 19,254 |
| Cost reported | 4.49 USD by Claude Code plus 1.39 USD for planning; Codex reports none | 2.19 USD |
| Human actions | 4 for delivery (create, correct plan, approve; the branch change, restore, and retry were a test) | 1 (queue the run) |
| Manual relay of prompts or findings | 0 | 0 |
| Worker verification | passed on the integrated commit | passed |
| Playwright specs | pass in GitHub CI on PR #377 | 11 passed when run locally in its worktree |
| Human supervision time | not recorded | not recorded |

On this small feature the single run was faster and cheaper and its result also passed. What the orchestrated run
added was two independent reviews by the other provider, which found one defect in the first integrated candidate
(the new spec downloaded before live data had loaded) before a person saw it. Whether that is worth the extra time
and cost on larger features is not measured.

After the live run an independent review of the orchestration code reported ten defects; nine were fixed with the
regression tests named above (publication bound to the reviewed commit, verdict cleared on adoption, repository
grant on plan and graph reads, responses encoded under the store lock, requests confined to producers and the diff
marked as task data, bounded plan history, Git failures no longer reported as conflicts, retried pushes, cancelled
graphs following their runs, plans without a producer refused). The tenth is by design: a run of a unit is visible
to every user with a grant for its repository, as all runs are. The first two live objectives predate these fixes; the decision probes and the `main`-based objective ran on them.
