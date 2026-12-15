# Objective delivery report

The Objective Workspace exposes the read-only delivery report for an approved WorkGraph. It summarizes only recorded
plan, unit, agent, handoff, review, decision, integration, publication, duration, usage, and failure evidence.

## Feature diagram

```mermaid
flowchart LR
  Client[Objective Workspace or API client] -->|"GET /api/v1/work-graphs/{id}/report"| Handler[orchestration_api.go]
  Handler --> Graphs[(work-graphs.json<br/>graph and messages)]
  Graphs --> Visibility{Objective visible and repository access?}
  Visibility -->|No: 404| NotFound[Not found]
  Visibility -->|Yes| Runs[(agent-runs.json<br/>runs, attempts, usage)]
  Worker[CLI worker] -->|PUT /api/v1/workers/{workerID}/agent-runs/{requestID}| ResultAPI[agent_run_results.go finish handler]
  ResultAPI -->|Validated result and attempt evidence| Runs
  Graphs --> Compute[work_graph_report.go<br/>pure computation]
  Runs --> Compute
  Claim["agent_runs.go claim<br/>runContext ContextPack"] -->|"attempt_log context_pack_digest, context_pack_reused"| Runs
  Worker -->|"result phases: repository_preparation, provider_execution,<br/>integration, candidate_commit, verification, publication"| ResultAPI
  Compute -->|"work_graph_report_stages.go sumStages"| Stages[stage_seconds + queue_wait]
  Compute --> Authority{Exact candidate has durable human authorization?}
  Authority -->|Yes| Recorded[Record actor, time, attempt, plan and graph revision, candidate SHA]
  Authority -->|No| UnknownAuthority[Publication authority remains unknown]
  Compute --> GitHub{Recorded PR URL matches graph repository?}
  GitHub -->|Yes: bounded read-only lookup| API[GitHub pull request API]
  GitHub -->|No or lookup unavailable| UnknownPR[Keep external PR state unknown]
  API -->|Validated state and head SHA| Compute
  Compute -->|GET /repos/{owner}/{repo}/commits/{sha}/check-runs| ChecksAPI[GitHub check runs API]
  ChecksAPI -->|Checks bound to the integrated SHA| Compute
  Compute --> Response[JSON response]
  Response --> ReportUI[ObjectiveDeliveryReport.tsx]
  ReportUI -->|While expanded: refresh every 5 seconds; governed actions invalidate| Handler
  ReportUI -->|Export JSON; revoke blob URL after download dispatch| Download[Typed report download]
  Compute -.->|no writes| ReadOnly[Stores unchanged]
```

## Behavior

- `criteria` lists every acceptance criterion of every unit with the commit it applies to, an owner, its evidence by
  kind and a status (#705, #707). The kinds:
  - `provider_reported`: the producer's own handoff;
  - `zenchron_verified`: the worker's verification of that commit;
  - `independent_review`: a review unit's verdict on that exact commit, or a review unit's own verdict for its
    criteria;
  - `browser`: a check recorded through `POST /api/v1/agent-runs/{id}/evidence`.

  The statuses:
  - `claimed`: provider evidence only;
  - `evidenced`: at least one passing independent kind;
  - `failed`: any failed verification, blocking verdict or failed check;
  - `outstanding`: no evidence yet.

  An integrate criterion that names a browser check counts only browser evidence of the integrated candidate, recorded
  on any of that unit's runs: the same evidence the delegated merge gate requires. Until that exists it stays
  outstanding, owned by the operator or delivery delegate who records it. Evidence is append-only (#733). A correction
  posts a new record of the same kind and candidate with `supersedes` (the earlier record's position) and a reason.
  Each record can be corrected once, so a stale or concurrent second correction answers 409. A delegate may correct
  only records it made; overturning another party's record needs a person. A `withdrawn` result,
  allowed only as a correction, invalidates without replacement, leaving the criterion unverified. A pass needs a new
  passing record. Superseded records stay listed as "(superseded)"; the merge gate and the status use only effective
  records. A failed check of the same commit keeps it
  failed even after a later pass unless an authorized correction supersedes it, as the merge gate refuses any
  candidate with effective failed evidence. Verification only
  counts when it passed or failed; `not_configured` is no evidence. The report shows these under "Acceptance criteria evidence".

- `GET /api/v1/work-graphs/{id}/report` returns a report from durable records plus a bounded, read-only GitHub lookup
  when a recorded canonical PR URL matches the graph repository. It never reconciles or persists. An unknown graph id
  or a graph the caller may not read returns 404.
- Top-level `graph_id`, `graph_revision`, `objective_id`, `objective_title`, `plan_revision`, and `status` identify the
  exact graph snapshot and its approved objective plan.
- Top-level `units` is an array. Each unit has `key`, `kind`, `agent_name`, and `state`; `candidate` and `verdict` are
  omitted when empty; `run_ids` is always an array. `attempts` sums the `attempts` counter of its runs. A run id
  without a stored run adds nothing. `providers` is always an array of sorted distinct strings, each containing the
  run's provider and, when recorded, a space and its provider version.
- `approved_plan` records the approved revision, content hash, summary, approver, and approval time. If its durable
  revision record is missing, the object is omitted and `unknown_evidence` names `approved_plan`; the dashboard does
  not display a zero revision. Workflow identity
  and version come from the compiled plan and graph. Each execution reports the recorded profile and persona IDs,
  names and versions, model from the frozen profile snapshot, provider, candidate commit and its Git tree SHA when
  reported, worker-reported verification, review verdict, publication state (integrate unit only, since no other unit publishes), PR link, attempts, and failures. Tree
  evidence is considered known only when the successful integration run's tree accompanies the selected candidate
  commit. Reviewer runs expose the exact base commit they inspected. Each run also names its accepted result attempt and
  last persisted update time; handoffs carry
  their immutable message ids, and GitHub checks carry their check-run ids. Verification belongs to that run; it
  is not an independent assurance record. `unknown_evidence` includes `policy_backed_assurance` because the current
  WorkGraph has no authoritative policy-backed assurance record bound to a candidate. `publication_authority` is
  recorded only when durable human authorization matches the integrated commit and approved plan revision/hash; it
  includes the graph revision, actor, time, attempt, and source run. Worker verification and green checks do not create or imply
  either fact. The Objective Workspace shows the authorization attempt beside its source run and revision binding.
  Handoffs, decisions and unresolved steps are shown from immutable WorkGraph messages and state.
- `outstanding_steps` lists every unit that is not completed, and also a completed integrate unit that has not
  published (no pull request) with its recorded reason, for example "No independent reviewer is assigned; publication is
  unavailable." Completed work is never presented as published work.
- `unknown_evidence` names evidence the available sources cannot establish. Candidate tree SHA remains unknown until a
  successful integration run records it for the selected candidate. Publication authority remains unknown until an
  exact candidate-bound authorization is durably recorded. Current PR
  state is read from GitHub only when the recorded canonical PR URL matches the graph repository; unavailable or
  invalid responses leave it unknown. The report includes the observed state, draft/merged flags, head SHA, observation
  time, and whether the PR head matches the integrated candidate when one is recorded. GitHub checks are read by the
  exact integrated candidate SHA and include their own observation time; unavailable or mismatched check results stay
  unknown. This read does not change stored graph or run state.
- The browser fetches the report when opened and refreshes it every five seconds while expanded. Objective actions
  invalidate the same report query, so decisions and plan changes appear without presenting a stale snapshot.
- Top-level `measurements` contains:
  - `unit_count`: number of units.
  - `run_count`: number of all run ids, including ids without a stored run.
  - `attempt_count`: sum of unit attempt counts.
  - `failed_attempts`: finished attempts whose status is not `succeeded`.
  - `max_concurrency`: largest number of attempts overlapping in their half-open
    `[started_at, finished_at)` intervals. An unfinished attempt is open-ended.
  - `review_rounds`: number of run ids belonging to review units.
  - `reused_reviews`: review units whose verdict reuses an accepted review of an identical integrated tree (#54);
    they ran no review, so they are not in `review_rounds`.
  - `findings`, `decisions_requested`, and `decisions_resolved`: counts of messages of type `finding`,
    `decision_request`, and `decision_resolution`, respectively.
  - `human_actions`: resolved decisions, plan approvals proven by durable approver/time and graph/revision
    binding, and explicit publication authorizations. A later superseded status does not erase an earlier approval.
    `human_actions_complete` is false because
    the system does not record every human action. It measures coverage, not whether required approvals happened.
  - `required_approvals_complete`: derived only from recorded approvals. It is true when the plan approval is
    recorded, every decision request has a resolution with its ID, and the integrate unit holds a publication
    authorization for its exact candidate, graph, plan revision and plan hash. It says nothing about delivery: an
    authorized candidate whose publication is pending or failed still counts, and delivery is read from `status`,
    `outstanding_steps` and `pull_request_url`.
  - `remediation_passes`: for each produce unit, each attempt after its first when a finding addressed to that unit
    was created between the previous attempt's start and its own start.
  - The wire also carries `cache_write_input_tokens` (#256 K0): the part of input written to a provider cache, reported
    by Claude Code and the native harness and unknown for Codex. The worker boundary refuses impossible counts (negative,
    or cached plus cache-write above input). Per-attempt totals treat it like cached input.
  - Usage is recorded per attempt (#276), so a remediation pass or a retried attempt adds its tokens instead of
    replacing the earlier attempt's. A run's cached input is unknown when any of its reporting attempts did not report
    it or did not report its input count, so cached input never exceeds the known input (#1000). A cost reported by only some attempts is kept as a lower bound and marks the run's usage partial (#1000): $1.25
    reported by one attempt and no cost by a retried one reads "at least $1.25"; a cost no attempt reported stays
    unknown. Runs recorded before per-attempt usage count their last reported usage. Every run response of the
    agent-runs API (`GET /api/v1/agent-runs`, `GET /api/v1/agent-runs/{id}` and the others) reports this same total as
    `usage`, so the dashboard's monthly budget, spend trend, report export and agent totals count every attempt
    (#947); `attempt_log` keeps each attempt's own usage.
  - Usage is complete, partial or unknown (#1000). An attempt cut off by a cancellation, an interruption or a failure
    reports what it observed with `partial: true`: every count (and cost) is a lower bound, never a total. A run's
    `usage` is partial when any attempt reported partial usage or when an attempt that may have called the provider
    reported none (it ran the provider phase, or has no worker-measured phases: still running, a lost lease, or a
    worker older than #276); publication and integration attempts never call a provider.
    This is transient while an attempt runs: it has no phases yet, so a run whose earlier attempt reported usage reads
    as partial ("at least") until the running attempt's result is recorded. A CLI attempt's usage is complete only
    when its stream finished, or when the provider's final account was observed (Claude Code's `result` event, which
    covers the whole session even when it reports a failure). Any other end (a timeout, a cancellation, a provider
    failure, a nonzero exit) marks the usage of its last usage event partial, since the provider may have used more
    afterwards; a Codex `turn.completed` is never taken as final. A native attempt keeps each count it observed: a
    later answered call that omits a count leaves the earlier sum as a partial lower bound, a count never observed stays
    unknown. On the wire, in stored runs and in the run API, `input_tokens` and `output_tokens` are each `null`
    when the provider did not report that count, and `0` only when it measured zero; the native harness and the Codex
    and Claude Code parsers send `null` for a count they did not observe. A run's total keeps a count reported by
    only some attempts as their sum, marked `partial`, and leaves a count no attempt reported `null`; known dollars
    stay a lower bound either way. A measured zero is complete;
    no observation at all is no `usage`, never zero. Aggregates over runs (delivery report, child delivery rows,
    system status, evaluation cohorts) add the known counts and count a run with a `null` count as a lower bound
    (`*_for_some_runs`, `usage_partial_runs`, `runs_with_partial_usage`); they do not say which count was missing.
    The dashboard shows a run's `null` count as "unknown" in run evidence and the Agent Spend CSV. Usage is per attempt and replaced only within that attempt
    (a CLI's final usage event, the native harness's per-call sum), and a duplicate result report is refused with 409,
    so nothing is counted twice. The delivery report lists a partial run's unreported part as
    `input_tokens_for_some_runs`, `output_tokens_for_some_runs`, `cost_usd_for_some_runs` and
    `cached_input_tokens_for_some_runs`; child delivery rows carry `usage_partial_runs`, evaluation cohorts and
    system status `runs_with_partial_usage`, and the routing budget counts a partial run in `unknown_cost_runs`
    while adding its known spend; routing never calls a cohort's cost known when it includes a partial run. The
    dashboard and the macOS menu bar show partial sums as "at least …", and the governed benchmark's `from-report`
    leaves a sum the report lists as incomplete unknown instead of recording it as complete.
  - Remaining gap, tracked under #1000: Claude Code reports usage only in its final `result` event. A Claude Code
    attempt cut off before that event has no usage at all (the run then reads partial or unknown, never complete);
    recovering its per-message usage from the stream is not implemented.
  - Mixed versions: `partial` is omitted when false, so complete reports and stored runs are unchanged, and runs
    recorded before #1000 read as complete. The control plane decodes worker results strictly (unknown fields are
    refused), so a control plane older than #1000 refuses a partial report with HTTP 400 and the attempt then ends as
    a lost lease; a worker older than #1000 reports cut-off usage without `partial`, so it reads as complete. In a
    managed installation the two never mix: the updater waits for active CLI attempts, stops the old control plane
    and local worker together, then starts the new release's control plane and, once it is healthy, the local worker
    from the same release (`managed_runtime.go` `startRelease`); a managed control plane refuses the heartbeat of
    any worker whose protocol version or release revision differs from its own with HTTP 409 (`workers.go`). The
    dashboard is served from the same release, and the menu-bar companion is reinstalled on activation. An unmanaged
    deployment has no such check: upgrade the control plane before its workers. An older dashboard or menu bar
    ignores the field and shows a partial sum without its "at least" qualifier. A `null` token count is not an
    unknown field, so a control plane from before nullable counts decodes it as 0 without refusing it: in an unmanaged
    deployment, upgrade the control plane before its workers. Workers and stored runs from before nullable counts
    always carry both numbers and read as measured. Rollback: the control plane loads
    `agent-runs.json` and archived runs strictly, so a release older than #1000 cannot load state that already holds
    a partial usage, and one from before nullable counts reads a stored `null` count as 0; the managed updater's automatic rollback runs only when the new release fails its startup health
    check, and the durable-state schema version is unchanged.
  - `input_tokens` and `output_tokens`: sums from runs that have usage; `runs_with_usage` shows coverage over
    `model_runs`, the runs that call a model (the integrate unit's runs do not). Missing usage for some model runs is
    listed in `measurements.unknown`.
  - `context_bytes`: total size of the context Zenchron sent for the graph's attempts (task prompt and agent profile
    as serialized in the worker command), measured apart from provider tokens, which also count what the provider
    reads on its own. `attempts_with_context` is coverage; `repeated_contexts` counts attempts that received
    byte-identical context to an earlier attempt of the same unit. Each attempt in a run's `attempt_log` carries
    `context_digest` (SHA-256) and `context_bytes`; any change to what the worker receives (a new finding, handoff,
    base, instruction pack or persona) changes the digest. Attempts claimed before this was recorded make it
    `context_bytes` or `context_bytes_for_some_attempts` in `unknown`.
  - `reused_context_packs`: attempts whose ContextPack knowledge sections were served from a pack compiled earlier
    for identical inputs (actual reuse, #819), apart from `repeated_contexts`, which only compares digests;
    `attempts_with_context_pack` is coverage. Attempts carry `context_pack_digest` and `context_pack_reused`.
  - `cached_input_tokens`: the part of `input_tokens` the provider served from its prompt cache, as reported by Codex
    (`cached_input_tokens`) and Claude Code (`cache_read_input_tokens`); `runs_with_cached_input` shows coverage.
    Unreported cache use is `cached_input_tokens` or `cached_input_tokens_for_some_runs` in `unknown`, never zero.
    Child delivery rows carry the same sum with `cache_unknown_runs`.
  - `cost_usd`: sum from runs that reported a cost; `runs_with_cost` shows coverage. Missing cost for some runs is
    listed in `measurements.unknown`.
  - `stage_seconds` (#276): the worker-measured wall time of each attempt phase, summed over the graph. The phases are
    `repository_preparation`, `provider_execution`, `integration`, `candidate_commit`, `verification` and `publication`.
    It also includes `queue_wait`, each run's time from creation to its first claim. `attempts_with_phases` is the
    coverage. If no attempt reported phases, `stage_seconds` is omitted and `attempt_phase_seconds` is listed in `unknown`. If some finished attempts
    did not report them (an older worker, or a lost lease), `attempt_phase_seconds_for_some_attempts` is listed.
    Queue waits after the first claim, planning time and authority waits are not measured yet. The dashboard shows the
    stages longest first, as "Time by stage".
  - Each unit's `executions[]` row carries `verification_environment`, where that run's last attempt's
    verification ran (#873), and `verification_policy`, the reason the policy gave when the run was first claimed.
    The dashboard shows both on the run row.
  - `wall_clock_seconds`: elapsed time from graph creation to update, present only when status is `completed`;
    otherwise it is omitted and listed in `measurements.unknown`.
  - `unknown`: always a sorted array. It includes unrecorded supervision duration and untracked human actions.
    Recorded values are not invented; unavailable or partial measurements are named here.
- Top-level `pull_request_url` is included when the integrate unit has one. Otherwise it is omitted and never listed
  in `measurements.unknown`.
- The dashboard labels WorkGraph execution status separately from the recorded pull-request link and observed GitHub
  state. A completed graph without a PR link is not presented as published; it shows the integrate unit's recorded
  reason and says execution completion does not establish publication. Publication authority remains unknown.
- Export JSON defers blob URL revocation by one second so browsers can start the download.

## Verification

- Partial usage (#1000): `go test ./cmd/zenchron -run 'TestRunTotalMarksPartialAndUnreportedAttempts|TestInterruptedAttemptUsageIsKeptAsPartialAcrossRetryAndRestart|TestUsageAggregatesQualifyPartialRuns|TestMixedKnownAndUnknownCostIsKeptAsALowerBound|TestRunAPIUsageKeepsUnknownCostAndLegacyRuns' -count=1`,
  `go test ./cmd/zenchron-worker -run 'TestCLIUsageIsPartialUnlessTheFinalReportWasObserved|TestCLIRunCancellationReportsObservedUsageAsPartial|TestNativeHarnessInterruptedAttemptReportsPartialUsage|TestNativeHarnessReportsAnIncompleteAccountAsPartial' -count=1`,
  `go test ./internal/agentkernel -run 'TestRunKeepsReportedUsageOfAnInterruptedExecutionAsPartial|TestRunKeepsObservedCountsWhenAnAnsweredCallOmitsThem' -count=1`,
  `go test ./internal/benchmark -run TestFromDeliveryReportLeavesPartialRunSumsUnknown -count=1`, the menu-bar status
  self-check (see the macOS menu-bar companion doc), and
  `cd dashboard && npm run test:e2e -- e2e/delivery-stage-time.spec.ts --grep 'partial usage and cost'`.
- Stage time (#276): `go test ./cmd/zenchron -run 'TestAttemptPhasesArePersistedOnTheirAttempt|TestDeliveryReportSumsAttemptStages' -count=1`,
  `go test ./cmd/zenchron-worker -run 'TestAttemptClock|TestValidAttemptPhases|TestCLIRunCommitsVerifiedChange' -count=1`,
  and `cd dashboard && npm run test:e2e -- e2e/orchestration.spec.ts --grep 'delivery report shows an unknown result attempt|delivery report retries'`.
- `go test ./cmd/zenchron -run TestDeliveryReportStatesEvidencePerCriterion -count=1` covers:
  - evidence kinds and statuses for producer, review and integrate criteria;
  - a browser criterion outstanding, still outstanding after a check of another commit, then failed after a failed
    check;
  - a review of another commit not counted.
- `go test ./cmd/zenchron -run TestEvidenceCorrectionSupersedesWithoutErasingHistory -count=1` covers:
  - a failure corrected by withdrawal, which leaves the criterion unverified and the gate still refusing;
  - refused corrections: no reason, an over-long reason, unknown or negative record, other candidate, a second
    correction, a withdrawal without `supersedes`;
  - a verified correction that the gate accepts;
  - the full history after a restart.

  `TestEvidenceCorrectionAuthorityAndReplacementFailure` covers a delegate refused when correcting a person's record,
  and a replacement failure blocking the gate again. A correction replaces a record of the same run only, and counts
  toward the run's 20-record limit.

  `cd dashboard && npm run test:e2e -- e2e/orchestration.spec.ts --grep "delivery report"` shows evidenced and
  outstanding criteria at both viewports.

| Test | Proves |
|---|---|
| `TestWorkGraphReportMeasuresACompletedRun` | Measures a completed run, reports GitHub PR state, detects head mismatch, keeps failed lookups unknown, and reconstructs the same durable report after reopening graph and run stores. |
| `TestWorkGraphReportOmitsWhatWasNotRecorded` | Omits unrecorded measurements and lists them in `unknown`. |
| `TestWorkGraphReportRequiresExplicitGitHubPRState` | Missing or malformed PR fields and candidate checks remain unknown; explicit false/null PR fields remain valid. |
| `TestWorkGraphReportIsHiddenFromOtherCallers` | A caller who may not read the graph receives no report. |
| `TestPlanPinsProfileConfigurationAndRejectsStaleApproval` | The approved report source keeps profile/persona versions through restart and edits. |

The Objective Workspace offers a typed JSON export. The browser validates its response shape before displaying or
exporting it; partial usage and human-action measurements remain explicitly qualified. The browser acceptance also
checks observed PR state, candidate-head mismatch, and publication authority separately from execution completion.

Commands: `go test ./cmd/zenchron -run 'TestWorkGraphReport|TestPlanPinsProfileConfiguration' -count=1`; the
focused Playwright acceptance lives in `dashboard/e2e/orchestration.spec.ts`.
