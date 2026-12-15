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
  DIRECT -- zenchron-benchmark direct: codex exec --json in a fresh git repo --> RES
  GOV -- zenchron-benchmark governed: POST /api/v1/objectives, POST …/plans, POST …/approve --> GRAPH[GET /api/v1/work-graphs/{id}]
  GRAPH -- completed, failed or cancelled --> REPORT
  RES -. hidden acceptance tests: gofmt -l, go vet, go test on the candidate .-> RES
  RES -- zenchron-benchmark validate --> VAL[Schema, sign and coverage checks]
  RES -- zenchron-benchmark compare A B --> CMP[Side-by-side rows and unknowns]
  DIRECT -. candidate commit .-> FREV[benchmarks/final_review.py: git clone, claude -p]
  GOV -. candidate commit .-> FREV
  FREV -- outcome reviewed or failed, earlier file kept as .n.previous --> FR[(results/*/final-review/*.json)]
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
- Hidden acceptance tests must be compiled by `go test ./...`: a case naming one the toolchain would ignore (an `_` or
  `.` prefix, another GOOS/GOARCH, an unsatisfied build constraint, a `testdata` directory) is refused when it is
  read, and acceptance asks `go list` that each hidden file is selected. A hidden file must declare at least one
  `TestXxx` function, found by parsing the trusted case file; after `go test ./...` passes, acceptance runs those
  tests with `go test -json`, one package at a time, and grants a pass only when each run exits successfully,
  reports a package `pass` event and a `pass` event for every hidden test, and left an evidence file that a
  harness-owned `TestMain`, written beside the hidden tests, creates only after `m.Run` returns 0. Each package
  gets its own fresh evidence directory, so packages such as `a/b` and `a_b` cannot share evidence. A nonzero
  exit, a skip, a failure, no event, or test output from a process that never completed `m.Run` (a candidate
  `TestMain`, which collides with the harness one, or an `init` that prints a pass and exits) is a failed
  acceptance; a hidden file that declares its own `TestMain` is refused (#970). This is a benchmark test-discovery
  control that catches hidden tests that did not really run, not an adversarial oracle: candidate code shares the
  test process, so code that reads the evidence variable can write the file itself.
- `benchmarks/final_review.py` moves any earlier file at its output path aside, to `<out>.<n>.previous` with the next
  free `n`, before any setup that can fail (reading the case or the prompt, cloning), and always writes this
  attempt's outcome, a setup failure included: `"outcome": "reviewed"` with the review, or `"outcome": "failed"` with the error and no review.
  It needs a complete successful Claude Code envelope whose result is exactly one JSON verdict, and it refuses a
  verdict that contradicts its findings: the prompt asks for `block` exactly when a high or medium finding exists. The
  18 recorded 2026-12-11 final reviews all satisfy that rule (#962). Run its checks with
  `python3 -m unittest benchmarks/test_final_review.py` (a stub `claude`, no model call).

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

These runs were driven by hand-run scripts before the driver below was committed; the driver encodes the same steps.

## Procedure (committed driver)

Both commands print one result as JSON on stdout; save it under `benchmarks/results/` and run `validate`.

- Direct arm, automated:
  `go run ./cmd/zenchron-benchmark direct -case benchmarks/cases-v1/<case>.json -fixture benchmarks/fixtures/shop-v1 -work <empty dir>`.
  It copies the fixture into a fresh git repository and commits it (the base), runs
  `codex exec --json --sandbox workspace-write --skip-git-repo-check "<task> Follow AGENTS.md. Run go vet ./... and go test ./... before finishing."`
  with stdin closed, times it, sums `turn.completed` usage (input, cached input, output tokens; each counter is
  unknown when any turn omits it or reports it negative, the sum would overflow, a turn's usage is null, a started turn
  never completes, or the stream's completeness is lost: an unreadable `{` line, a `turn.completed` whose usage does
  not decode, or a read error such as a line over 64 MiB; plain-text diagnostics and other event types are skipped),
  and commits the agent's changes. Protocol by case file: one `task` is one run;
  `initial_task` then `changed_task` run in the same repository and both are measured (requirement change);
  `first_task` and `second_task` run in two fresh repositories and only the second is measured (knowledge reuse).
- Governed arm, automated for single-producer cases only:
  `go run ./cmd/zenchron-benchmark governed -case <case>.json -api http://127.0.0.1:PORT -project <id> -producer <agent> -reviewer <agent> -checkout <project checkout>`
  against a local unauthenticated control plane (requests carry `Origin` equal to the API base). It creates an
  objective with the task, proposes an operator plan (`produce` owning the directories the hidden tests touch,
  independent `review`, `integrate`, independent review of the integrated candidate, `max_parallel` 1), approves
  it (retrying while the answer is 202; a 409 is a refusal), polls `GET /api/v1/work-graphs/{id}` until completed,
  failed or cancelled, and builds a `zenchron_single` `candidate` result from
  `GET …/report` with `from-report`'s rules; providers come from the report's runs. `-timeout` (default 1h) bounds
  only the remote exchange: objective creation, plan proposal, approval, work-graph polling and `GET …/report`, each
  request and body read included. A failure names the objective, plan or work graph known to exist, which the
  benchmark does not cancel; when the objective's creation response is lost or unreadable, the error says an
  objective may exist with an unknown id, and when the plan proposal's response is, that a proposed plan may exist.
  The hidden acceptance below runs after the exchange and is not bounded by `-timeout`.
- Both arms then get the same hidden acceptance: a scratch clone at the candidate commit (the direct repository, or
  the integrated candidate in `-checkout`), the case's hidden tests written in, then `gofmt -l .`, `go vet ./...`,
  `go test -count=1 ./...`. None of it has a deadline of the benchmark's own: `go test`'s default 10-minute limit
  bounds only running each test binary (not building, linking or module downloads, and `GOFLAGS=-timeout=0`
  removes it); the git clone and checkout, `gofmt` and `go vet` are unbounded. It is one criterion:
  `acceptance_met` is 1 when all pass, else 0 with the output in a note.
- Not automated, still manual: the governed arm of two-task cases (requirement change, knowledge reuse; `governed`
  refuses them), the adaptive and parallel governed plans, the provider-failure interruption, and the independent
  final Claude review and its finding counts, escaped defects and supervision time.

## Verification

- `go test ./internal/benchmark -count=1`: validation, non-comparable refusal, unknown preservation, report import,
  and the immutable #279 history.
- `go test ./internal/benchmark ./cmd/zenchron-benchmark -count=1`: Codex usage parsing from a JSONL sample, each
  case file's direct protocol, refusal of hidden tests outside the repository, the single-producer plan shape, direct
  and governed result building, and hidden acceptance run on the unfixed fixture (fails as expected). No provider
  or control plane is called in tests.
- `go run ./cmd/zenchron-benchmark validate benchmarks/corpus-v1.json benchmarks/results/*.json` → `20 file(s) valid`.

## Outstanding

- Every case class has one live sample per arm (2026-12-09). Small-fix, coupled-change and security-change also have
  n=3 repeats (below); the other five cases and more fixtures remain outstanding.
- The committed driver produced the repeated series below; its governed arm covers single-producer cases only.
- Supervision minutes and escaped defects are not instrumented; they are recorded by hand or stay unknown.

## Repeated series (2026-12-09, n=3 per arm)

Raw records: `benchmarks/results/2026-12-09-series/` (18 files). The eight earlier single results are unchanged.

Methodology: base `c64f2c0a`, fixture `benchmarks/fixtures/shop-v1`, cases `benchmarks/cases-v1`, run with the committed
`zenchron-benchmark direct` and `governed` drivers. Both arms used codex-cli 0.173.0; the governed arm used one Codex
producer and one Codex reviewer on an isolated local control plane. Hidden acceptance tests ran on each final
candidate. Afterwards every candidate got the same independent Claude review prompt (final_review_findings).
Samples ran sequentially on one Mac. Token totals count input including cache reads; the integrate run calls no
model (#859). Cost, supervision minutes and escaped defects stay unknown.

| Case | Arm | n | Acceptance | Wall s, median (min–max) | Input tokens, median (min–max) | Final-review findings, median |
|---|---|---|---|---|---|---|
| small-fix | direct | 3 | 3/3 | 49 (49–51) | 165269 (143214–171134) | 0 |
| small-fix | governed | 3 | 3/3 | 128 (118–147) | 474190 (442715–539837) | 0 |
| coupled-change | direct | 3 | 3/3 | 81 (78–93) | 220441 (212976–245106) | 3 |
| coupled-change | governed | 3 | 3/3 | 157 (151–178) | 624610 (520401–645103) | 1 |
| security-change | direct | 3 | 3/3 | 64 (47–75) | 220310 (190172–259428) | 1 |
| security-change | governed | 3 | 3/3 | 153 (131–253) | 576835 (479138–678293) | 0 |

All final-review findings were low severity; every verdict was accept. In this series the governed arm took about
1.9–2.6× the wall time and 2.6–2.9× the input tokens, with equal acceptance. It did not show a quality gain on these
three cases. n=3 cannot support leverage claims beyond these cases, and the single-run knowledge-reuse result
(direct arm shipped an auth bypass) is not repeated here.

## Repeated series (2026-12-11, n=3 per arm, #880 milestone baseline)

Raw records: `benchmarks/results/2026-12-11-series/` (18 files). The 2026-12-09 series above is unchanged, and it
remains the comparison point for the #880 targets.

Methodology: the same as 2026-12-09, but run with Zenchron built from main `55f4ea9c` (the records' `base_commit` is
the fixture repository's base, not the Zenchron revision), with the same fixture, cases, drivers and codex-cli
0.173.0. That base includes #879–#898 (stage timing, provider interruption, backlog, verification policy). None of
those changes is a token or invocation reduction: #54 and #57 had not landed. The independent Claude final review was
**not** run for this series, so `final_review_findings` is unknown here.

| Case | Arm | n | Acceptance | Wall s, median (min–max) | Input tokens, median (min–max) | Fresh input (input − cached) | Agent runs |
|---|---|---|---|---|---|---|---|
| small-fix | direct | 3 | 3/3 | 35 (34–42) | 117800 (117700–138290) | 26308 (13746–27816) | 1 (1,1,1) |
| small-fix | governed | 3 | 3/3 | 118 (96–140) | 543154 (501467–589767) | 109383 (100699–147378) | 4 (4,4,4) |
| coupled-change | direct | 3 | 3/3 | 65 (62–96) | 236617 (211204–285167) | 27465 (17391–38276) | 1 (1,1,1) |
| coupled-change | governed | 3 | 3/3 | 157 (151–160) | 647947 (643086–820661) | 107147 (97550–116277) | 4 (4,4,4) |
| security-change | direct | 3 | 3/3 | 67 (48–73) | 211486 (190416–253257) | 46921 (31568–53150) | 1 (1,1,1) |
| security-change | governed | 3 | 3/3 | 138 (133–281) | 637971 (593122–843191) | 111842 (98835–183095) | 4 (7,4,4) |

Reading against the #880 targets (−30% governed time, −40% fresh input tokens, −25% avoidable invocations, each
compared with 2026-12-09):
- **Governed wall time:** −8%, 0% and −10% by median. The target is **not met**.
- **Governed fresh input:** +36%, +52% and +73% by median. The **target is not met**, and the change cannot be
  attributed to Zenchron. The direct arm, which Zenchron does not touch, also rose by +49%, +95% and +91%. Provider-side
  caching changed between the two dates, so absolute fresh-token figures across dates are not comparable. Only the
  ratio within one date is.
- **Invocations:** unchanged, 4 per governed run. One security-change sample needed 7 runs because of a remediation
  round. There is no reduction.
- **Ratios within the date:** governed versus direct, the governed arm took 2.1–3.4× the wall time and 4.2×, 3.9× and
  2.4× the fresh input. The unfavorable 2026-12-09 and #815 results stand.

## Review reuse (#54), 2026-12-11, governed arm n=3

Raw records: `benchmarks/results/2026-12-11-review-reuse/` (9 files). These are governed runs on the same day, machine,
fixture, cases and codex-cli 0.173.0 as the 2026-12-11 series above. Zenchron was built from `feat/54-review-reuse`
`8930b971`. The later security fixes only narrow when reuse applies, and these plans meet every condition: no unit
has acceptance, no requirements are confirmed, and every integrated tree equals the reviewed tree. All 9 runs passed
hidden acceptance. The independent final Claude review was not run.

| Case | Wall s median, before → reuse | Fresh input median, before → reuse | Model invocations |
|---|---|---|---|
| small-fix | 118 → 97 (−18%) | 109383 → 66081 (−40%) | 3 → 2 |
| coupled-change | 157 → 109 (−31%) | 107147 → 70823 (−34%) | 3 → 2 |
| security-change | 138 → 96 (−31%) | 111842 → 67740 (−39%) | 3 (one sample 6) → 2 |

Reading against the #880 targets, comparing the same day so caching is held constant:
- **Model invocations:** −33%. Producer, review and integrated review become producer and review; the integrate run
  calls no model. The −25% target is met for these cases.
- **Governed time:** the −30% target is met on two of three cases. Small-fix reached −18%.
- **Fresh input:** −33.9%, −39.4% and −39.6%. The −40% target is **not met** on any case, though small-fix is within
  half a point of it.

The saving comes from one fewer reviewer invocation of identical code. Reviews are not otherwise faster or smaller.
Plans with integrate acceptance, confirmed requirements or a moved base still run the second review and get no saving.
Against direct on the same day, governed is still 1.4–2.8× the wall time and 1.4–2.6× the fresh input.

## Bounded token cycle, final series (2026-12-11, governed n=3, with independent final review)

Raw records: `benchmarks/results/2026-12-11-final-cycle/` (9 governed results, plus 18 final reviews in
`final-review/`). Zenchron was built from `main` `82ba6a8d`, which includes review reuse (#900) and per-attempt usage
(#901). The setup matches the other 2026-12-11 series: the same fixture, cases, codex-cli 0.173.0, bench plane and
machine. The direct arm is the 2026-12-11 series; it was not rerun.

**Final review.** It ran on all 18 candidates of both arms, with the same prompt and read-only tools. The prompt is
committed as `benchmarks/final-review-prompt.md` and run by `benchmarks/final_review.py` through the signed-in Claude
Code CLI. The #815-era prompt was not committed, so final-review counts are comparable only within this series.

Changes from the 2026-12-11 governed baseline, by median:

| Case | Governed time | Fresh input | Model invocations | Hidden acceptance | Final review (gov / direct) |
|---|---|---|---|---|---|
| small-fix | 118 → 125 s (+6.4%) | 109383 → 75467 (−31.0%) | 3 → 2 | 3/3 | all accept; low only (2,2,2 / 1,1,2) |
| coupled-change | 157 → 116 s (−26.2%) | 107147 → 82807 (−22.7%) | 3 → 2 | 3/3 | all accept; low only (1,1,2 / 2,0,2) |
| security-change | 138 → 97 s (−29.4%) | 111842 → 104859 (−6.2%) | 3 → 2 | 3/3 | all accept; low only (1,1,2 / 1,2,2) |

Against the #880 targets:
- **Invocations, −25% target: met.** `agent_runs` falls from 4 to 3 (−25%). Excluding the integrate run, which calls no
  model, model invocations fall from 3 to 2 (−33%).
- **Governed time, −30% target:** not met on any case.
- **Fresh input, −40% target:** not met on any case.

The earlier review-reuse series (−34% to −40% fresh input) and this one (−6% to −31%) differ more than the code does:
between the two builds only #900's security fixes (which narrow reuse; these plans still meet every condition) and
#901's accounting (which changes nothing without remediation) differ, and no sample in either series needed remediation.
The difference is read as run-to-run variance at n=3; that was not tested statistically. The owner set a bounded cycle, so **the residual gap is accepted as
measured.** On the same day, governed is still 1.5–3.6× the direct arm's time and 2.2–3.0× its fresh input.

**Where the remaining fresh input goes.** This is session analysis of 63 local Codex transcripts and the sandbox
experiment; it is not part of the committed records:
- Governed agents explore less than direct ones: 3–5 tool calls against 9, and about 3k characters of tool output
  against 7.7k. ContextPacks are about 0.7–1.1k tokens.
- The largest Zenchron-caused cost is the sandbox isolation policy: 128 deny globs that Codex inlines into every
  session's opening message. That is about 32 KB at the bench worktrees path; the canonical path is shorter.
- Removing the `/**` half of each pattern pair lets a run read and write other runs' files
  (`TestInstalledCodexSandbox*` fail). So it cannot be shortened safely through the CLI.
- A native harness (#256) enforces isolation outside the prompt. That follow-up is the remaining lever, not further
  CLI-specific tuning.
