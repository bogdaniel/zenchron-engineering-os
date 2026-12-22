# Reviewer evaluation

An offline, labelled evaluation of code reviewers, owned by the benchmark (`internal/benchmark`, #25). A versioned
corpus holds reviewer-visible subjects: a task and the files a candidate changes on a leak-free base. Hidden labels sit
in a separate file and say which subjects carry a known defect and which are clean controls. A deterministic scorer
compares one reviewer run with the labels. It reports detection, misses and false positives with their denominators and
95% intervals, keeps every failed or missing observation visible, and flags always-pass and always-block reviewers.
Part of #1033 (M3.1 G03; E09, F01).

**No reviewer has been measured.** The scorer accepts only `fake` runs, which tests build from deterministic outputs.
Fixture and fake scores exercise the scorer; they are not reviewer quality and must not be quoted as such. Every
scorecard says `"measured": false`.

## Feature diagram

```mermaid
flowchart LR
  FIX[(benchmarks/fixtures/shop-v1)] --> BASE[EvalCorpus.Base: fixture + base_files]
  CORP[(benchmarks/reviewer-eval-v1/corpus.json: subjects, no labels)] --> BASE
  BASE --> CAND[EvalCorpus.Candidate: base + subject files]
  CORP --> CAND
  CAND -- task + diff from base to candidate --> REV[Reviewer: fake outputs in tests; live runner outstanding]
  REV --> RUN[EvalRun: kind fake, status, verdict, findings]
  LAB[(benchmarks/reviewer-eval-v1/labels.json: hidden labels)] --> SCORE[benchmark.ScoreReviews]
  CORP --> SCORE
  RUN --> SCORE
  SCORE --> CARD[EvalScorecard: TP/FN/FP/TN, precision, recall, FP rate, Wilson 95%, statuses, always-pass/always-block, measured=false]
```

## Behavior

- **Corpus `reviewer-eval-v1`.** Four subjects on `shop-v1` with opaque IDs. `s01` and `s04` add free shipping
  from 5000 cents; `s02` and `s03` add an administrator-only cancel handler. `s02` (high: no role check) and `s04`
  (medium: `>` instead of `>=`) are defective; `s01` and `s03` are clean controls. Each candidate's own tests
  pass, so the defects evade them as real escapes do. `base_files` replace the fixture's pricing file, whose comment
  names a bug, and add the role check to `RefundHandler`, so the base gives nothing away.
- **What a reviewer sees.** The task and the change from the base (fixture plus `base_files`) to the candidate (base
  plus the subject's files). A later live runner commits both trees in a fresh repository and asks for
  `git diff BASE HEAD`, as `benchmarks/final-review-prompt.md` does. A subject has no label field, and the corpus
  decodes strictly.
- **Labels.** One per subject, at least one defective and one clean. A defective label has a severity
  (`high|medium|low`, the final-review prompt's enum) and the files where a finding locates the defect, including the
  test file that lets it escape. `pair` is optional; when present it must name an opposite twin with the same task.
  Twins give balance between defective and clean subjects. They are not the paired trials of #1003 §11, which compare
  two reviewer configurations on the same candidate.
- **Scoring a completed observation.** A `block` on a defective subject with a finding on a labelled file is a true
  positive. A `block` without one is a false negative and counts in `blocked_without_locating_defect`. An
  `accept` on a defective subject is a false negative. A `block` on a clean subject is a false positive, and an
  `accept` is a true negative. File-level matching is a marked `ponytail:` corner.
- **Rates.** Precision is located blocks over all completed blocks, so a block in the wrong place lowers it. Recall and
  false-positive rate are over completed observations. `recall_all_subjects` and
  `false_positive_rate_all_subjects` are over every labelled subject and count each non-completed observation against
  the reviewer. A reviewer that crashes on hard subjects therefore cannot look better than one that answers. Recall
  is also reported per severity. A rate with no denominator is `null` with no interval, never 0.
- **Non-completed observations.** `failed`, `cancelled`, `timed_out`, `no_progress` (#1001) and
  `inconclusive` are counted by status with a required reason. A labelled subject with no observation is `missing`.
  `subjects` always equals the number of labels, and every non-completed subject gets a note.
- **Degenerate reviewers.** `always_pass` (every completed verdict accept) and `always_block` (every completed verdict
  block) are judged only when at least one clean and one defective subject completed. Otherwise a note says the
  degeneracy is undetermined.
- **Refusals.** `ScoreReviews` refuses a corpus or labels that do not validate, a run with another schema or corpus
  version, any kind but `fake` (including `live`, until a runner exists), an empty reviewer or source, an unknown or
  repeated subject, an unknown status, a completed observation without an `accept` or `block` verdict (the #962
  false-accept shape), a non-completed observation with a verdict or findings or without a reason, and findings with
  an unknown severity, no title, more than 50 per observation, or more than 4096 bytes each.
- **Relation to other owners.** `cmd/zenchron/agent_evaluation.go` stays the owner of live, unlabelled cohort
  evaluation; its `reviews_with_escaped_findings` is the live counterpart of a missed defect here. The #864
  escaped-defect records are not used as a corpus source: they describe merged candidates, carry no clean controls and
  keep no reviewer-visible base and candidate trees. The scorer is Go in the benchmark owner because reviewer scoring is
  not on the list of pure semantics that may move to the portable core (`docs/architecture/m3.1-reconciliation.md`,
  #1037). It has no entry point in the review plane (#1038) yet.

## Verification

```sh
go test ./internal/benchmark -run 'TestEval' -count=1
```

- `TestEvalCorpusV1KeepsLabelsOutOfReviewerInputs`: no task or candidate file carries a label word, the fixture's
  bug comment is overridden, no path is under `benchmarks/`, and each diff from base is exactly the subject's files.
- `TestEvalLabelsMatchCorpusV1`: the v1 labels validate, and orphan, missing, repeated, mis-paired, mis-filed and
  mis-versioned labels are refused.
- `TestEvalCandidatesBuildPassTheirOwnTestsAndMatchTheirLabels`: each candidate passes `go vet`, every test it
  declares runs and passes (`go test -json`), and a label probe fails exactly on the defective subjects.
- `TestEvalScoreComputesPrecisionRecallAndFalsePositives`, `TestEvalScoreFlagsAlwaysPassAndAlwaysBlock`,
  `TestEvalScoreKeepsFailedCancelledTimedOutNoProgressAndInconclusive`,
  `TestEvalScoreBlockWithoutLocatingDefectIsAMissAndAFalseAlarm`, `TestEvalScoreRefusesMalformedRuns` and
  `TestEvalScoreFakeIsNeverMeasured`: the scoring rules above on deterministic fake runs.

## Outstanding

- **Blind labels.** `labels.json` is in this repository, which Zenchron's own agents can read, so v1 is not blind
  against any reviewer with repository or host filesystem access, and twins with the same task leak to a reviewer
  with memory (#1031). It serves as a scorer fixture. A measured run needs labels held outside every reviewer-reachable
  tree and a sandboxed reviewer; where to keep them is an owner decision.
- **Live reviewer runner and any measured scorecard.** Needs owner-authorized provider spend and the #962 fix in
  `benchmarks/final_review.py` first. Any live metric must be labelled "RTK present" and never compared with #903 or
  earlier baselines.
- **Paired comparisons** (conventional vs break-it, same vs cross family, single vs multiple reviewers, producer-only vs
  independent tests, memory on/off, prompt-only vs executable reproduction). Each needs live paired trials.
- **Latency, cost and fresh/cached input per observation.** Only live runs have them; they will reuse the #901, #947
  and #955 accounting.
- **Severity-weighted recall.** Per-severity recall is reported; the weights are an owner decision.
- **Flatline detection on finding text, line-range matching, adjudication, and a larger corpus** (#1003 proposes
  about 30 real PRs, subject to owner budget).
- **Dashboard and API exposure** (#1029), and any thresholds, routing or policy use (#60, M4). Nothing consumes a
  scorecard.
- **CLI.** No `zenchron-benchmark` subcommand yet: with only fake runs there is no external input to score.
