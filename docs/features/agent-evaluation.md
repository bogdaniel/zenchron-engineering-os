# Agent evaluation

Zenchron reports how each agent configuration has actually performed, from settled agent runs, without reducing it
to one score. Runs are grouped into cohorts by provider, provider version, model, role and repository, and every
cohort states its sample size and evidence strength. A new provider version or model starts its own cohort with
insufficient evidence; it never inherits another version's results. Part of #815 (capability 7).

## Feature diagram

```mermaid
flowchart LR
  W[Worker] -- POST /api/v1/agent-runs/{id}/result --> RUNS[(agent-runs.json)]
  RUNS -- archiveSettled: outcome into index --> IDX[(agent-runs archive index.jsonl)]
  UI[Dashboard or API client] -- GET /api/v1/agent-evaluations --> EVAL[agentEvaluations]
  EVAL -- live settled runs, readable repositories --> RUNS
  EVAL -- archived outcomes, readable repositories --> IDX
  EVAL --> COH[Cohorts: provider, version, model, role, repository]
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
- `unknown` also names what is not measured yet: independent review acceptance, escaped defects, human supervision
  minutes, and task classes finer than role and repository.

## Failure lessons for planners

The run outcomes also teach the planner (#60). When a planner run is claimed, Zenchron adds the planned
repository's recurring recorded failures to its context, one line per category with the counts it rests on, for
example `integration_conflict: 2 of 3 recorded runs in this repository ended with merge_conflict; give concurrent
produce units disjoint owns, or order units that touch the same files with depends_on.`

- Categories come from recorded termination reasons only: integration conflict, verification failure, timeout,
  provider failure, worker or sandbox failure, operational interruption. No model judges the cause.
- A category needs at least two occurrences in the repository; an isolated incident is not a lesson.
- Only the planned repository's outcomes are read; other repositories never influence the context. Lessons are
  shared by every project of that repository, like its engineering knowledge; they carry counts and fixed advice,
  never run content.
- The lines are advice on the plan's shape. They change no rule, review, verification or publication gate, and the
  plan is still validated exactly as before.

## Verification

- `go test ./cmd/zenchron -run 'TestAgentEvaluation' -count=1`: task-class and version separation, evidence
  thresholds, access filtering, archived outcomes.
- `go test ./cmd/zenchron -run TestSettledRunsAreArchivedAndStayResolvable -count=1`: the outcome survives archiving
  and restart.
- `go test ./cmd/zenchron -run 'TestRecurringRepositoryFailuresReachThePlanner|TestFailureLessonsNeedRecurrence' -count=1`:
  a recurring failure reaches the planner prompt; an isolated one and another repository's do not.
