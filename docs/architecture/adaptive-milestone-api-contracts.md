# Adaptive milestone: API contracts for the dashboard (#815)

The control plane exposes these milestone surfaces (the planning-lessons endpoints and the cohort review outcomes
arrive with #840; this doc merges after it). They are live API only: no dashboard view exists for them yet.
This file is the shared contract with the dashboard work, which is owned separately. Every field below is in the
code on main; a dashboard view must use the live endpoint, keep Mock data in the preview fixtures, and show
`unknown` values as unknown, never as zero.

## Agent evaluation and routing (docs/features/agent-evaluation.md)

- `GET /api/v1/agent-evaluations` returns `{cohorts: [...], unknown: [...]}`. Each cohort has these fields:
  - identity: `provider, provider_version, model, role, repository, runs`, `evidence` (insufficient | limited | moderate)
  - run results: `succeeded, failed, cancelled, first_attempt_succeeded, terminations{reason: count}`,
    `verification_passed, verification_failed, median_active_seconds`
  - usage: `input_tokens, output_tokens, runs_with_usage, cost_usd, runs_with_cost`
  - review outcomes, each with its own denominator: `independently_accepted, accepted_first_review, review_findings,
    later_findings, remediation_passes, review_verdicts, review_accepts, escaped_findings`
  - escaped defects after merge: `delivered_candidates, attested_candidates, escaped_defects,
    escaped_defects_state` (unknown | verified_zero | recorded); `unknown` lists `escaped_defects_after_merge`
    unless every cohort with delivered candidates is verified_zero
  - Filtering: only repositories the caller may read.
- `POST /api/v1/agent-runs/{id}/escaped-defects` takes `commit_sha` (the merge audit's candidate), optional
  `as_delegate`, and one of:
  - a defect: `requirement` (the plan's objective ID or a frozen requirement ID), `severity: high|medium|low, title,
    evidence, discovered_at`;
  - an attestation of no defects: `observed_until, evidence`;
  - a withdrawal: `withdraws: <record id>, reason`;
  - a verified remediation: `remediates: <record id>, fix_commit, fix_pull_request, verification`.
  It returns 201 with the record, which adds `id, run_id, graph_id?, repository, objective_id?, requirement_id?,
  fix_run_id?, by, at`. Evidence references are https URLs or issue or pull request numbers; `by` is the caller or
  `delegate:<name>`.
  - Errors:
    - 400 for an invalid record, a time outside merge..now, or a requirement not resolvable in the run's plan for the
      caller;
    - 403 for an `as_delegate` without an active delivery delegation, or a withdrawal by anyone but the record's
      recorder or an administrator;
    - 404 when the run is missing or its repository can't be read;
    - 409 when the run's candidate was not merged, `commit_sha` is not that candidate, `fix_commit` is not a merged
      candidate of the repository (other than the defective one, merged after the defect's discovery), the named record is missing, withdrawn or already remediated, an attestation meets
      a standing defect, or the run holds 50 records.
- `GET /api/v1/projects/{id}/agent-routing?role=producer|reviewer&capabilities=a,b&independent_of=<agent>&product_id=<id>`
  returns `{project_id, repository, role, capabilities, budget?, candidates: [...]}`. Each candidate has:
  - `agent_id, name, provider, provider_version, model, eligible, exclusions[], rank` (0 means unranked)
  - `evidence, runs, first_attempt_success_rate?, cost_state` (known | partial | unknown)
  - `mean_known_cost_usd?, median_active_seconds?, reason`
  - `budget`: `product_id, monthly_budget_usd?, spent_known_usd, unknown_cost_runs, remaining_usd?, runs_this_month,
    max_runs_per_month?`
  - Errors:
    - 400 for an unknown `role`, unknown or repeated `capabilities`, or a product that doesn't include the project;
    - 404 when the project can't be read or its worker is offline, or the product is not found.
- Plans carry `strategy`, `strategy_reason`, `recommended_strategy`, `recommended_strategy_reason` and `shape_reason`.
  Units carry `assignment_reason`; an empty or `"auto"` `agent_id` is filled by routing. The product engineering
  policy has `deterministic_routing`.

## Planning lessons (docs/features/agent-evaluation.md)

- `GET /api/v1/planning-lessons?repository=<remote>` returns the lessons the caller may see, each with `id, kind, line,
  status` (active | stale | superseded | suppressed | corrected) and its latest override.
- `POST /api/v1/planning-lessons/overrides` takes `{repository, lesson, action: suppress|correct|restore, advice?, reason}`.
  It needs an administrator when access is enforced (403 otherwise).

## Knowledge withdrawal (docs/features/product-workspace.md)

- `POST /api/v1/products/{id}/knowledge/{entry}/withdraw` takes `{reason, kind: correction|security}`.
  - `security` needs an administrator.
  - A repeat withdrawal returns 409; a caller who can't read the source gets 404.
- `GET /api/v1/products/{id}/environment`: each `knowledge[]` entry may carry
  `withdrawal {knowledge_id, reason, kind, by, at}`.
  - `by` is always present, and empty when the caller can't read the source.
  - `kind` may be absent on withdrawals recorded before kinds existed; absent means `correction`.
- Plan approval returns 409 when the plan froze withdrawn knowledge. A graph held by a security withdrawal shows units
  as held, with the reason.

## Delivery measurements (docs/features/objective-delivery-report.md)

- `GET /api/v1/work-graphs/{id}/report` → `measurements` adds:
  - usage coverage: `model_runs` (runs that call a model; integrate runs do not). `runs_with_usage`,
    `runs_with_cached_input` and `runs_with_cost` are measured against it, not `run_count`.
  - cached tokens: `cached_input_tokens?, runs_with_cached_input`
  - context sizes: `context_bytes?, attempts_with_context, repeated_contexts`
  - context packs: `attempts_with_context_pack, reused_context_packs`
  - `unknown` names whatever is partial.
- Run `attempt_log[]` entries add `context_digest, context_bytes, context_pack_digest, context_pack_reused`.
- Child delivery rows add `cached_input_tokens, cache_unknown_runs`.

## States a view must cover

Loading, empty (no runs or lessons yet), error (403, 404, 409 messages shown as returned), `insufficient` evidence,
unknown cost, held graphs, withdrawn knowledge, and partial measurements.
