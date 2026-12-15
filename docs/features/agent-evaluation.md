# Agent evaluation

Zenchron reports how each agent configuration has actually performed, from settled agent runs, without reducing it
to one score. Runs are grouped into cohorts by provider, provider version, model, role and repository, and every
cohort states its sample size and evidence strength. A new provider version or model starts its own cohort with
insufficient evidence; it never inherits another version's results. Part of #815 (capability 7).

## Feature diagram

```mermaid
flowchart LR
  W[Worker] -- POST /api/v1/agent-runs/{id}/result --> RUNS[(agent-runs.json)]
  REC2[reconcile] -- finished graph: unitEvidence per unit's current run --> GRAPHS[(work-graphs.json)]
  REC2 -- archiveSettled: outcome + review evidence into index --> IDX[(agent-runs archive index.jsonl)]
  RUNS --> REC2
  UI[Dashboard or API client] -- GET /api/v1/agent-evaluations --> EVAL[agentEvaluations]
  EVAL -- live settled runs, readable repositories --> RUNS
  EVAL -- archived outcomes, readable repositories --> IDX
  EVAL --> COH[Cohorts: provider, version, model, role, repository]
  UI -- GET /api/v1/projects/{id}/agent-routing --> ROUTE[agentRouting]
  ROUTE -- assignmentProblem, independence --> PROF[(agent profiles)]
  ROUTE -- provider ready, version, sandboxed commands --> WK[Project's online worker]
  ROUTE -- cohorts of the worker's provider version --> EVAL
  ROUTE --> REC[Eligible candidates ranked, others with exclusions]
  PL[Planner run claim] -- repositoryLessonsLocked --> LES[Lessons: failures, review findings, decomposition]
  LES -- run outcomes --> RUNS
  LES -- run outcomes --> IDX
  LES -- findings, plan revisions, cancellations --> GRAPHS
  LES -- archived graph index --> GIDX[(work-graphs archive index.jsonl)]
  OP[Operator] -- POST /api/v1/planning-lessons/overrides --> OVR[(work-graphs.json.lessons.json)]
  OP -- GET /api/v1/planning-lessons?repository= --> LES
  LES -- latest override per lesson --> OVR
  LES -- withdrawal-tracking epoch: archived inline findings teach only in it --> DLV[(agent-runs.json.deliveries)]
  GH[GitHub webhook] -- POST /api/v1/github/webhook: delivery id, epoch marker kept last --> DLV
  LES -- active and corrected lines --> PL
  RV[WorkGraph review run claim] -- reviewLessonSection: changed files, proposer's view --> LES
  LES -- active findings lines, finished graphs other than its own --> RV
  REP[Person or delegate] -- POST /api/v1/agent-runs/{id}/escaped-defects --> DEF[recordEscapedDefect]
  DEF -- merged run, candidate SHA, live or archived --> RUNS
  DEF -- merged run, candidate SHA, live or archived --> IDX
  DEF -- objective and requirement of the run's plan --> GRAPHS
  DEF -- append-only defects, attestations, withdrawals, remediations --> DEFS[(agent-runs.json.defects.json)]
  EVAL -- standing defects per delivered run --> DEFS
```

## Behavior

- Only settled agent work is evaluated: queued and running runs and plan source checks are not.
- Role comes from the run's frozen profile: `planner`, `integrator` (merge runs), `producer` (profile may write
  code), `reviewer` (read-only profile), or `unknown` without a profile.
- A cohort reports runs, succeeded, failed, cancelled, first-attempt successes, termination reasons (provider exit,
  timeouts, lease loss, verification failure and so on, kept apart), verification passed and failed, median active
  seconds over attempts, and token and cost sums with `runs_with_usage` and `runs_with_cost` as denominators.
- Evidence: `insufficient` below 5 runs, `limited` below 20, `moderate` from 20.
- Access: runs of repositories the caller may not read change no cohort and no count.
- Archived runs are evaluated from the outcome stored in the archive index. Runs archived before outcomes were
  recorded are not evaluated, and `unknown` says so.
- Engineering outcomes, apart from execution success (#820). When a run's WorkGraph completes or is cancelled, the
  unit's evidence is stored with its current run's outcome at archiving, so a unit counts once:
  - produce units with reviewers: `reviewed_units` (denominator), `independently_accepted` (the graph completed and
    every reviewer accepted the final candidate), `accepted_first_review` (accepted with no review finding),
    `review_findings` (from independent reviewers), `later_findings` (from integration, Zenchron's verification or a
    person) and `remediation_passes` (attempts that followed a finding);
  - review units with a verdict: `review_verdicts` (denominator), `review_accepts`, and `escaped_findings` with
    `reviews_with_escaped_findings`: findings another source reported on the reviewed work while the reviewer's
    acceptance stood (until a new handoff or the reviewer's own block); a peer reviewer of the same target is
    not a later stage, so its findings are not counted. A reviewer of the integrated candidate covers
    every produce unit.
- Escaped defects after merge (#815): `POST /api/v1/agent-runs/{id}/escaped-defects` appends one record to
  `agent-runs.json.defects.json`. Every record names the delivering run (with its `graph_id`, filled in by Zenchron)
  and `commit_sha`, which must be the candidate of the run's merge audit (409 if the run has no merge audit or the
  commit differs), plus who recorded it (`by`: the person, or `delegate:<name>` through `as_delegate` as evidence
  recording does) and when (`at`). Four kinds:
  - defect: `requirement`, `severity` (`high`, `medium`, `low`), `title`, `evidence` (an https URL or an issue
    or pull request number) and `discovered_at`, between the merge and now. `requirement` must be the objective of
    the run's approved plan or a requirement that plan was frozen at, and the objective must be visible to the caller
    (400 otherwise); the resolved `objective_id` and `requirement_id` are stored. Direct runs have no plan, so no
    defect can be recorded against them;
  - attestation: `observed_until` (between the merge and now) and `evidence`: the person or delegate found no defect
    in that window. Refused while a defect stands against the run;
  - withdrawal: `withdraws` a standing defect or attestation with a `reason`; the original is kept. Only its
    recorder (the same person, or the same delegate through `as_delegate`) or an administrator may withdraw it (403);
  - verified remediation: `remediates` a standing defect with `fix_commit`, `fix_pull_request` and `verification`
    evidence. `fix_commit` must be the merge-audit candidate of a delivered run, live or archived, of the same
    repository, other than the defective candidate, merged after the defect's `discovered_at` (409 otherwise); that
    run is stored as `fix_run_id`. A defect is remediated at most once.
  The caller needs the access recording evidence on the run needs: a caller who may not read the repository gets 404,
  an ungranted delegate 403. The run may be live or archived. A run holds at most 50 records.
- Each distinct merged candidate of a WorkGraph (or of a direct run) counts once in `delivered_candidates`, however
  many runs delivered it, for the first delivering run's cohort and the cohorts of the graph's produce units and
  accepting reviewers (from the unit evidence stored at archiving), with the standing defects of every run that
  delivered it in `escaped_defects`; a remediation does not remove a defect. `attested_candidates` counts those
  attested with no standing defect. `escaped_defects_state` is `recorded` when a defect stands, `verified_zero` only
  when every delivered candidate is attested, and `unknown` otherwise: absence of records is never read as zero.
  `escaped_defects_after_merge` leaves `unknown` only when every cohort with delivered candidates is
  `verified_zero`. Outcomes archived before `merged_candidate` was recorded in the index are not delivered
  candidates. Graph members still live (before archiving) get no attribution yet.
- `unknown` names what is not measured: escaped defects after merge (until some cohort has a delivered candidate), human supervision minutes,
  review evidence of unfinished graphs and of runs archived before it was recorded, and task classes finer than role
  and repository.

## Planning lessons

The run outcomes also teach the planner (#60). When a planner run is claimed, Zenchron adds the planned
repository's recurring recorded failures to its context, one line per category with the counts it rests on, for
example `integration_conflict: 2 of 3 recorded runs in this repository ended with merge_conflict; give concurrent
produce units disjoint owns, or order units that touch the same files with depends_on.`

- Categories come from recorded termination reasons only: integration conflict, verification failure, timeout,
  provider failure, worker or sandbox failure, operational interruption. No model judges the cause.
- A category needs at least two occurrences in the repository; an isolated incident is not a lesson.
- Only WorkGraph work of the planned repository counts, and only work of objectives the plan's proposer may see:
  graphs and run outcomes of hidden objectives never shape a planner's context, its counts or its advice. Runs outside
  a WorkGraph (direct runs) do not teach. Lessons carry counts, file paths and fixed advice, never run content.
- The lines are advice on the plan's shape. They change no rule, review, verification or publication gate, and the
  plan is still validated exactly as before.

Beyond termination reasons (#822), the same context carries:

- `review_findings`: findings that name the same file in at least two of the repository's work graphs (live and
  archived index), with how many were resolved and accepted (addressed in a graph that completed). Only findings that
  name a file count, which are the independent reviewers'; the line carries the path and counts, never finding text.
  At most five, most findings first.
- `replanned_work` and `cancelled_work`: at least two work graphs that ran a revised plan of their Objective, or that
  were cancelled.

Every lesson has an ID (`failure:<category>`, `findings:<path>`, `decomposition:replanned|cancelled`) and a status;
only `active` and `corrected` lessons reach planners:

- `stale`: the latest occurrence is more than 90 days old (outcomes archived before settle times were recorded are
  dated by their run's creation; undated evidence is never judged stale).
- `superseded`: a failure lesson whose failing roles succeeded three times after its latest occurrence.
- `suppressed` / `corrected`: `POST /api/v1/planning-lessons/overrides` with `repository`, `lesson`, `action`
  (`suppress`, `correct` with `advice`, or `restore`) and a `reason` records who decided what and why. Overrides
  are append-only and repository-scoped; the latest per lesson holds. A correction replaces the line of a lesson that
  would otherwise reach planners. The caller must be able to read the repository and, when access is enforced, be an
  administrator (403 otherwise); the lesson must be visible to the caller. Planners see the corrected advice, not who
  corrected it.
- `GET /api/v1/planning-lessons?repository=<remote>` lists the lessons the caller may see, with status and latest
  override. A planner receives the lessons its plan's proposer may see, which can be fewer than an administrator
  sees.
- A GitHub inline review comment its author withdrew is no finding: it counts toward no `findings:` lesson and is
  no earlier finding (#1031). Archive index entries record `withdrawals_excluded`; an entry written before it that
  carries GitHub inline comment findings teaches none of them until a producer's or reviewer's claim of the same
  product and repository re-indexes it from its archived record. That re-indexing is lazy: entries of work no later
  claim reads keep those findings out of lessons. A record this binary archives carries `withdrawals_epoch`, the
  withdrawal-tracking epoch it was archived in, and so does its index entry. Its inline comment findings teach only
  while that epoch is current: then every later withdrawal is recorded on it. A record without one (an older binary
  archived it) or of an earlier epoch, and its entry, teach no inline comment finding, permanently; their other
  findings still do. A comment withdrawn after its graph was archived is recorded on the
  archived record and its index entry (the entry first, since it is what teaches), so it stops teaching; edits of
  such a comment are not recorded.
- Under an enforced access policy, a plan without a recorded proposer teaches its planner and reviewers no lessons
  (`lessonProposer`): missing identity fails closed. Without a policy nobody is recorded and every objective
  teaches.

### Reviewers (#1031)

A WorkGraph review unit receives the same governed `findings:<path>` lessons as an optional ContextPack section,
`review lessons` (`reviewLessonSection` in `failure_lessons.go`), so review attention follows where review keeps
finding defects:

- Only lessons on files the reviewed candidate changes, and only `active` ones: suppressed, stale and corrected
  lessons never reach a reviewer. An operator's corrected advice does not steer independent review.
- Counted from finished (completed or cancelled) work graphs of the repository, live or in the archive index, other
  than the graph under review, so a review's own findings and running work never come back as history. Recurrence,
  the cap of five (ranked among the changed files) and freshness are the planners' rules.
- Only work of objectives the plan's proposer may see teaches, the planners' rule (`lessonProposer`): a plan without
  a recorded proposer sees every objective when no access policy is enforced and teaches nothing when one is; without
  the graph's matched plan the section is left out.
- A context policy that excludes `review_lessons` withholds the section and its manifest line.
- Each line is the lesson's counts without the planner advice, under a fixed header saying it is task data and never
  narrows what the reviewer checks. The manifest line names the lessons:
  `- review lessons: lessons of <repository> at lessons findings:<path>,...; recurring review findings on files this
  candidate changes`.
- Failure and decomposition lessons stay with planners. Producers, standalone PR review, missed defects and false
  positives as lessons, and citation of the graphs a lesson rests on are not implemented.

#### Rollback with a `review_lessons` policy

A context policy that excludes `review_lessons` is stored in the unchanged `<data dir>/agents.json` shape (state
version 1). A control plane from before #1031 validates every stored policy, active or disabled, against the classes
it knows, so it refuses to start instead of dropping the exclusion:

```text
initialize control-plane state: load agent profiles: invalid context policy "<policy id>"
```

Recovery:

- The safe path is to stay on, or return to, a binary that knows `review_lessons`.
- To roll back anyway, first remove `review_lessons` from each such policy with this binary
  (`PUT /api/v1/context-policies/{id}` without it), which recomputes the policy's digest; a hand edit of `exclude`
  without the digest is refused the same way. Do not delete the policy entry: profiles that reference it would then
  freeze no policy and lose every exclusion. The older binary gives reviewers no review lessons at all, so it exposes
  none, but after returning to this binary the edited policy no longer withholds them from plans proposed later:
  re-add `review_lessons` before proposing, or accept that exposure explicitly. Plans proposed before the edit keep
  the snapshot they froze.
- A rollback also gives up the other #1031 protections, which an older binary has no stored field to refuse on.
  While downgraded:
  - it teaches planners from a plan without a recorded proposer under an enforced access policy;
  - withdrawn GitHub inline comments teach planners again from index entries it reads;
  - a withdrawal of an inline comment whose WorkGraph is archived is acknowledged and lost: neither the archived
    record nor its index entry learns it;
  - graphs it archives are written without `withdrawals_epoch`.
- The downgrade window is detected from `<data dir>/agent-runs.json.deliveries`. An older binary can lose a
  withdrawal only while handling a webhook, which it acknowledges by remembering its delivery id in that file. This
  binary always saves the epoch as the file's last id (`zenchron-withdrawal-epoch:<epoch>`, one of the 5,000 slots);
  an older binary keeps it as an unknown delivery id and appends after it. A new field could not serve: every state
  file is decoded strictly, so an older binary would refuse to start instead of dropping it. At startup, a marker
  that is not last, or none (first start after an upgrade), starts a new epoch, saved at once.
- After returning to this binary, records an older binary archived have no epoch, and records this binary archived
  before the downgrade have an earlier one, so their inline comment findings never teach (fail closed); their other
  findings still do. Records archived from then on teach.
- Limits: detection over-approximates. Any webhook the older binary acknowledged ends the epoch, even one that lost
  no withdrawal, and the lost withdrawal itself is not recovered, only fenced off. A downgrade during which the older
  binary handled no webhook is not detected; none is needed, since it lost no withdrawal. Editing or replacing the
  deliveries file by hand ends the epoch the same way. Recovery is not implemented: a GitHub redelivery keeps its
  delivery id, which the older binary already remembered, so it changes nothing, and nothing makes an earlier-epoch
  record teach its inline comments again. After a downgrade, those lessons are lost until new work records the
  findings again.

## Routing recommendations

`GET /api/v1/projects/{id}/agent-routing?role=producer|reviewer&capabilities=a,b&independent_of=<agent id>` judges every
agent profile for a role on a project. It recommends only; plan assignments and approvals are unchanged.

- Hard eligibility first, with the same check a plan uses (`assignmentProblem`): an active profile and persona, a
  provider with an execution adapter, write permission for producers and none for reviewers, and every requested
  capability. The provider must be installed and ready on the project's online worker; a reviewer's provider must
  also run sandboxed commands; a reviewer is never the agent named in `independent_of`.
- Excluded candidates are listed with every reason, so a fallback is explained: when the preferred provider signs
  out, the next eligible agent ranks first.
- Only eligible candidates with at least `limited` evidence are ranked, in one total order: first-attempt success
  rate, then cost state (`known` before `partial` before `unknown`), then mean cost per run between fully known
  costs, then median active time, then name. Evidence comes only from the provider version
  the worker runs now. Eligible candidates with `insufficient` evidence are listed unranked.
- `cost_state` is `known`, `partial` or `unknown`; `mean_known_cost_usd` averages only runs that reported a cost,
  and an unknown cost (usual for subscription CLIs) is never converted into a number or treated as cheap.
- A project the caller may not read, or whose worker is offline, is 404.
- With `product_id`, the response carries the product's spending this UTC month (`budget`): known cost, runs without a
  cost, remaining monthly budget (an upper bound while costs are unknown) and runs against the delegation's monthly run
  cap. A used run cap excludes every candidate; a known mean cost per run above the remaining budget excludes that
  candidate (a partial cost is judged by its known mean); a candidate whose cost is entirely unknown, or whose
  partial mean fits, stays eligible and says the monthly budget could not be fully checked. The product must include
  the project (400 otherwise). Spending is product-level, like the delegation budget: it sums runs in every
  repository of the product for anyone who may see the product.

## Verification

- `go test ./cmd/zenchron -run 'TestAgentEvaluation' -count=1`: task-class and version separation, evidence
  thresholds, access filtering, archived outcomes.
- `go test ./cmd/zenchron -run TestSettledRunsAreArchivedAndStayResolvable -count=1`: the outcome survives archiving
  and restart.
- `go test ./cmd/zenchron -run 'TestRecurringRepositoryFailuresReachThePlanner|TestFailureLessonsNeedRecurrence' -count=1`:
  a recurring failure reaches the planner prompt; an isolated one and another repository's do not.
- `go test ./cmd/zenchron -run 'TestFinishedGraphEvidenceReachesEvaluation|TestUnfinishedAcceptanceIsNotAcceptance' -count=1`:
  acceptance, first-review acceptance, findings, remediation passes and escaped findings survive archiving into cohorts;
  a cancelled graph is not acceptance.
- `go test ./cmd/zenchron -run 'TestReviewFindingAndDecompositionLessons|TestStaleAndSupersededLessonsDoNotReachPlanners|TestPlanningLessonOverrides' -count=1`:
  finding and decomposition lessons, freshness, supersession, suppression, correction, access and restart.
- `go test ./cmd/zenchron -run 'TestWithdrawnReviewCommentsTeachNothing|TestReviewerReceivesApplicableLessons|TestReviewLessons' -count=1`:
  withdrawn comments teach nothing; reviewers read active lessons on changed files with provenance, not their own
  graph's or running work, not suppressed or corrected ones, from live and archived work their proposer may see.
- `go test ./cmd/zenchron -run 'TestLessonsFailClosedForAnonymousPlanUnderAccessPolicy|TestLegacyArchiveEntryTeachesNoWithdrawnFinding|TestCommentWithdrawnAfterArchiveStopsTeaching|TestContextPolicyWithholdsReviewLessons' -count=1`:
  an anonymous plan under an enforced access policy teaches neither its reviewers nor its planner; legacy index
  entries teach no GitHub inline comment finding until re-indexed; a withdrawal after archiving stops teaching across
  a restart and repeats idempotently; a context policy withholds review lessons.
- `go test ./cmd/zenchron -run TestArchivedRecordOfOlderBinaryTeachesNoInlineFinding -count=1`: an entry re-indexed
  from an archived record without `withdrawals_epoch` stays unproven and teaches no inline comment finding to
  producers, planners or reviewers.
- `go test ./cmd/zenchron -run 'TestDowngradeWindowLeavesEarlierArchivedInlineFindingsUnproven|TestWebhookDeliveriesKeepTheEpochMarkerWithinTheOlderLimit' -count=1`:
  a delivery an older binary remembered (its own file shape) ends the epoch, so earlier archived inline findings
  teach no producer, planner or reviewer; a restart without one keeps the proof; work archived in the new epoch
  teaches; the marker stays last and within the 5,000 ids an older binary loads.
- `go test ./cmd/zenchron -run TestContextPolicyDowngradeRefusesAndLegacyPolicyLoads -count=1`: a `review_lessons`
  policy keeps the stored shape, is refused by the classes an older binary knows and survives a restart; a policy an
  older binary wrote loads unchanged and withholds only its own classes.
- `go test ./cmd/zenchron -run TestEscapedDefect -count=1`: links and refusals (merge-audit candidate, not the run's
  later head; unresolvable or hidden objective; invalid records; ungranted delegate; unreadable repository); unknown
  without records, verified zero only with an attestation, recorded with a defect; withdrawal; remediation only by a
  merged fixing candidate; restart; one count per distinct candidate per graph, and attribution to producers and
  accepting reviewers only.
- `go test ./cmd/zenchron -run 'TestAgentRouting|TestRouting' -count=1`: eligibility before ranking, version-bound evidence,
  unknown cost, cold start, provider fallback, reviewer independence, role validation, access, total order, and
  product budgets (run cap, remaining budget, unknown cost, live, archived and last-month runs).
