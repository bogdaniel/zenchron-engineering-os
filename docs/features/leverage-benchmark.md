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

## Verification

- `go test ./internal/benchmark -count=1`: validation, non-comparable refusal, unknown preservation, report import,
  and the immutable #279 history.
- `go run ./cmd/zenchron-benchmark validate benchmarks/corpus-v1.json benchmarks/results/*.json` → `4 file(s) valid`.

## Outstanding

- Only the #279 dependent-feature case has recorded results. The other seven classes and repeated samples need real
  installed-provider runs; none are fabricated.
- Supervision minutes and escaped defects are not instrumented; they are recorded by hand or stay unknown.
