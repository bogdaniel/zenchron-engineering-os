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
  UI -- GET /api/v1/projects/{id}/agent-routing --> ROUTE[agentRouting]
  ROUTE -- assignmentProblem, independence --> PROF[(agent profiles)]
  ROUTE -- provider ready, version, sandboxed commands --> WK[Project's online worker]
  ROUTE -- cohorts of the worker's provider version --> EVAL
  ROUTE --> REC[Eligible candidates ranked, others with exclusions]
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
- `go test ./cmd/zenchron -run 'TestAgentRouting|TestRouting' -count=1`: eligibility before ranking, version-bound evidence,
  unknown cost, cold start, provider fallback, reviewer independence, role validation, access, total order, and
  product budgets (run cap, remaining budget, unknown cost, live, archived and last-month runs).
