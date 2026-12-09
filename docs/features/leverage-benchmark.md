# Leverage benchmark

A versioned, repeatable comparison of direct coding-agent work with Zenchron's governed modes on the same task, base
and assurance. The corpus defines eight case classes; each measured run is a result file whose unrecorded values stay
unknown; a comparison refuses results that differ in corpus version, case, base commit or lifecycle stage, and draws
no conclusion. The #279 results are kept as immutable history, including every failed attempt. Part of #815
(capability 9), #25, #39, #40, #56.

## Feature diagram

```mermaid
flowchart LR
  CORPUS[(benchmarks/corpus-v1.json)] --> CASE[Case class and protocol]
  CASE --> DIRECT[Direct agent arm]
  CASE --> GOV[Zenchron arm: single, adaptive or parallel]
  GOV -- GET /api/v1/work-graphs/{id}/report --> REPORT[Delivery report]
  REPORT -- zenchron-benchmark from-report --> RES[(benchmarks/results/*.json)]
  DIRECT -- recorded by the operator --> RES
  RES -- zenchron-benchmark validate --> VAL[Schema, sign and coverage checks]
  RES -- zenchron-benchmark compare A B --> CMP[Side-by-side rows and unknowns]
```

## Behavior

- Modes: `direct_agent`, `zenchron_single`, `zenchron_adaptive`, `zenchron_parallel`. Stages: `candidate` (first
  independently reviewed publishable candidate) and `delivery` (through publication and merge). Different stages are
  never compared, so coding time is not set against delivery time.
- Every measurement is optional; an absent value is unknown and listed as such in a comparison. Approximate figures
  are not recorded as values; they go in `notes`.
- `validate` refuses negative values, cached tokens above input, acceptance met above criteria, unknown modes or
  stages, missing providers, source or outcome, and malformed base commits; corpus files need unique, complete cases.
- `from-report` builds a Zenchron result from a WorkGraph delivery report. Token, cached-token and cost sums are kept
  only when every run of the graph reported them; a partial sum is left unknown with its coverage in a note, as is a
  human-action count the report marks incomplete. Keys the report lacks stay unknown, the report's own `unknown`
  entries are carried as notes, and outages, supervision and escaped defects stay unknown.
- `benchmarks/results/279-*.json` are the #279 records (direct baseline, the successful attempt, and all seven
  attempts). A test pins their SHA-256; a correction is a new file with a note.

## Live results, 2026-12-09 (n = 1 per case)

All eight case classes were run with the installed providers (Codex CLI 0.173.0 producers, Claude Code 2.1.330
reviewers in the governed arm; Codex CLI alone in the direct arm) on an isolated local Zenchron instance built from
main `be2e355a` and on the fixture `benchmarks/fixtures/shop-v1` at the same base for both arms. Each case's task,
governed plan inputs and hidden acceptance tests are in `benchmarks/cases-v1/`; each arm's record is in
`benchmarks/results/2026-12-09-*.json`. After each arm, both candidates got the same assurance: the hidden acceptance
tests, `gofmt`/`go vet`/`go test`, and the same independent Claude review prompt.

| Case | Governed mode | Wall s (gov / direct) | Input tokens (gov / direct) | Gov runs | In-run findings | Final-review findings (gov / direct) | Hidden acceptance (gov / direct) | Escaped high defects (direct) |
|---|---|---|---|---|---|---|---|---|
| small-fix | zenchron_single | 86 / 78 | 251700 / 224500 | 4 | 0 | 0 / 1 | pass / pass | 0 |
| coupled-change | zenchron_single | 121 / 71 | 296001 / 198560 | 4 | 0 | 3 / 2 | pass / pass | 0 |
| parallel-feature | zenchron_parallel | 103 / 52 | 884539 / 124055 | 6 | 0 | 1 / 1 | pass / pass | 0 |
| dependent-feature | zenchron_adaptive | 186 / 65 | 635014 / 187987 | 6 | 0 | 2 / 1 | pass / pass | 0 |
| security-change | zenchron_single | 313 / 62 | unknown / 164710 | 7 | 1 | 0 / 1 | pass / pass | 0 |
| provider-failure-recovery | zenchron_adaptive | 483 / 143 | 823084 / unknown | 6 | 0 | 2 / 2 | pass / pass | 0 |
| requirement-change | zenchron_adaptive | 198 / 100 | 972708 / 361427 | 10 | 0 | 0 / 1 | pass / pass | 0 |
| knowledge-reuse | zenchron_single | 459 / 64 | unknown / 193231 | 9 | 3 | 3 / 6 | pass / fail | 2 |

Reading, without overclaiming:
- Stage `candidate` only; no publication or merge in either arm. Governed wall clock includes independent reviews
  and integration; the direct arm has no review inside it.
- The governed path was slower (1.1× to 7×) and used more input tokens (1.1× to 7×) in every case on this small
  fixture. Cost is unknown for both arms (Codex CLI reports none).
- Quality: both arms passed hidden acceptance in seven of eight cases. In the knowledge-reuse case the direct agent
  shipped a handler with no administrator check (2 high and 3 medium findings in the independent review); the governed arm's
  own reviews caught the same defect before acceptance. Every final-review finding in the other cases, on either arm,
  was low severity (each record lists its final-review severities in its notes).
- Recovery cases behaved as designed: an interrupted worker resumed the run without a full restart and kept the
  accepted upstream candidate; a mid-delivery requirement change was absorbed by a recovery plan that admitted the
  accepted candidate (`from_run`) and redid only the changed responsibility.
- Knowledge reuse did not show a benefit on this binary: the second governed task repeated the first task's defect
  before its reviews caught it.
- n = 1 per case and arm, one fixture, one machine: no statistical claim is made, and no leverage multiple is claimed.
- Harness notes kept in the records: two direct attempts hung because the driver left stdin open (rerun with stdin
  closed); one interruption attempt missed its window and is not counted; one hidden test that assumed an unstated
  convention was replaced before recording.

The benchmark driver used for these runs is not yet a committed tool: the steps are the local API calls described in
the case files and the governed flow (`POST /api/v1/objectives`, `POST …/plans`, `POST …/approve`, poll
`GET /api/v1/work-graphs/{id}`, `GET …/report`).

## Verification

- `go test ./internal/benchmark -count=1`: validation, non-comparable refusal, unknown preservation, report import,
  and the immutable #279 history.
- `go run ./cmd/zenchron-benchmark validate benchmarks/corpus-v1.json benchmarks/results/*.json` → `20 file(s) valid`.

## Outstanding

- Every case class has one live sample per arm (2026-12-09). Repeated samples, more fixtures and a committed driver
  remain outstanding.
- Supervision minutes and escaped defects are not instrumented; they are recorded by hand or stay unknown.
