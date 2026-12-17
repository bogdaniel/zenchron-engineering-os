# Chronwarden host adapter

`internal/chronwarden` is the Go host's client for the Chronwarden review core, which lives in the separate
`bogdaniel/chronwarden` repository (#1037, #1038). It speaks the `chronwarden/1` subprocess protocol, runs only a
binary whose identity it has verified, and fails closed on anything it does not fully understand. It is a candidate:
no production path calls it, and the Go review code, including the #731/#785 cross-pass escalation in
`work_graph_contradictions.go`, stays authoritative.

## Feature diagram

```mermaid
sequenceDiagram
  participant Host as Host caller (tests only; no production caller)
  participant Client as internal/chronwarden
  participant FS as Filesystem (binary and its ancestors)
  participant Core as chronwarden binary (separate repository)
  Host->>Client: Open(ctx, absolute path, Identity{Target, ProductTree, SHA256})
  Client->>Client: record well formed, Target == GOOS/GOARCH
  Client->>FS: verify: O_NOFOLLOW open, Fstat, bounded ctx-checked sha256 of the descriptor, ancestor walk, Lstat dev/inode
  Client->>Core: exec "version" (empty env, own process group)
  Core-->>Client: chronwarden/1, product-tree, end (consistency only)
  Client-->>Host: *Binary
  Host->>Client: CheckSubject(ctx, *Binary, Subject) or Decide(ctx, *Binary, Review)
  Client->>Client: Encode in canonical field order; refuse past 64 KiB (ErrRequestTooLarge)
  Client->>FS: verify again (same checks as Open)
  Client->>Core: exec "subject check" or "review decide", request on stdin
  Core-->>Client: response on stdout (at most 64 KiB), exit 0, 1 or 2
  Client->>Client: parse, exit agrees with status, decision consistent and admitted by the request
  Client-->>Host: Result or Decision
```

## Evaluation score client (#43)

`Evaluate` runs `chronwarden evaluation score` with the same Open, re-verify, bounds and exit-code rules as the other commands.
Chronwarden is the only scorer: the Go side encodes the request in canonical order (`EvaluationRequest.Encode`), checks that the
scorecard is well formed (fixed line and rate order, counts that cover the subjects, rates with their bounds in range, a
measured scorecard only for a held-out request and only with its commitment and run provenance echoed) and that it answers
this request (same corpus, version, reviewer and kind, same subject count). It never recomputes a rate, so there is no second
scoring implementation. A refusal (`commitment-mismatch`, `labels-not-withheld`, `nonce-not-retained`, `run-provenance-missing`)
is returned with its code and never as a scorecard. Public development fixtures (`kind fake`) can never be measured.

Fixtures are copied from chronwarden `fixtures/evaluation-score` and `fixtures/evaluation-held-out` at the revision named in
`testdata/SOURCE`; the Go tests encode the same requests byte for byte and parse every response. `TestRealBinaryEvaluate`
(build tag `chronwarden_integration`) runs the shared public run and the synthetic held-out vector through a built binary.
Not covered: the host's custody facts are the host's to establish (#44), and no corpus or reviewer run exists here.


## Receipt validation client (#1023, #36)

`ValidateReceipt` runs `chronwarden review receipt` for one host-admitted execution receipt: the subject, the finding lineage the
host expects, the protected check, the frozen oracle digest and the 18-token receipt line. Chronwarden validates the portable
semantics (the receipt names this exact subject, lineage, check and oracle digest; the executor class is eligible; counts are
consistent) and returns `confirmed`, `disproven` or `not-tested`, or a typed refusal. The client adds only integrity checks on the
answer (a failed or partial run cannot be reported as a disproof, a pass cannot confirm, an executed failure is not
`not-tested`), so a substituted binary cannot launder a result.

It authenticates nothing, and its subject comparison is only as independent as the host's observed values. The host derives every receipt field from its own frozen execution expectation, captured output
and enrolled executor, admits a receipt id once, and only then calls this. A result is evidence, never a clearance or an
approval; clearance is `review decide`'s `cleared-obligation` line.

## Check classification client (#34)

`ClassifyChecks` runs `chronwarden review classify-checks` for one subject head. The host names the checks its base requires
(`CheckRequest.Required`) and reports each CI result with its outcome and the head it is bound to. The outcome vocabulary is
closed: the host translates its provider's conclusions into it, and an unknown or empty outcome is refused before anything runs.
Chronwarden classifies each name (`passed`, `failed`, `missing`, ...), sets a finding for a required failure, and gives an
aggregate: `passed` only when at least one name is required and every required name passed, `failed` when a required name
failed, otherwise `no-verdict`. The client admits an answer only if it covers exactly the names the request named, each line
agrees with the request's results on the subject head (a `passed` class needs every subject-head result of that name to have
succeeded; a `failed` class needs a subject-head failure), the finding flags follow the required-failure rule, and the aggregate
is the one its own lines imply. `Passed()` is the only way to read a pass. A binary refusal comes back with its code and is
never a result. Fixtures are `testdata/fixtures/review-classify-checks`; `TestRealBinaryClassifyChecks` runs the shared
requests through the built binary.

Limits: there is no production caller. The Go risk-verification code (#1096) and the Go CI-check classification stay
authoritative until the owner accepts the migration. The host supplies the authenticated check results and head bindings:
Chronwarden evaluates them and does not prove the provider's truth. A check result never clears a finding by itself; the mapping
onto a `review decide` classification is not part of this command.

## Strategy selection client (#35)

`SelectStrategies` runs `chronwarden review select-strategies` for one head. Only the `mutation` strategy is in this command's
vocabulary. The host sends its compiled guard mode (`off`, `advisory` or `required`), the impact status and domains it classified
(the closed set of #30), the verification result, the guard run, the guard sites it found (0 to 3), the VM-group fact, the commit its
admitted guard outcome was produced for, and the mutant results it observed (at most 3, repository paths only). Chronwarden answers the
strategy and basis, the guard outcome, and a verdict. The client admits an answer only if it is one the request supports: mode `off`
selects nothing; a classified change with no domain selects nothing; any domain or unclassified impact selects the guard (with an
unknown-risk basis when the impact is missing, unavailable or refused). `advisory` never blocks. Under `required`, a skipped guard with
passing verification is refused, not judged; failed or unconfigured verification is `insufficient`; no guard outcome for this head is
`unable`; a `sufficient` verdict needs a killed guard, and a killed guard must be backed by every guard site having been killed in
the request's own mutant results. A binary refusal (for example `guard-skipped`) comes back with its code and never as a verdict.
Fixtures are `testdata/fixtures/verification-strategies`; `TestRealBinarySelectStrategies` runs the shared requests through the
built binary.

Limits: there is no production caller. The Go verification code stays authoritative until the owner accepts the migration. The host
runs the mutants and reports their outcomes: Chronwarden judges them and does not prove they were run faithfully. The mutation operator
is the one named by `mutation-spec 1`; its evolution is #39's.

## Regression obligation client (#40)

`DeriveRegressionObligations` runs `chronwarden review derive-regression-obligations` for one candidate. The host sends the changed
paths (or an unreadable or over-bound change, which names none) and its failure-pattern records. An active confirmed-defect,
missed-defect or failed-repair record derives an obligation when the candidate touches its scope, and always when its scope is empty
(`unknown-scope`) or the change is unknown (`unknown-impact`). The client admits an answer only if it lists exactly the obligations
that rule gives for the request, sorted by record id. Clearing an obligation stays with `review decide`, and nothing here clears one.
Fixtures are `testdata/fixtures/review-derive-regression-obligations`; `TestRealBinaryDeriveRegressionObligations` runs the shared requests.

## Assumption revalidation client (#41)

`RevalidateAssumptions` runs `chronwarden review revalidate-assumptions` on the host's UTC as-of date against the policy threshold.
The client sends each assumption's recorded and current severity, verification and expiry dates, observed contract version and observed
changes. It admits an accepted answer only if it matches the trigger rules (expiry on or after the as-of date, a version other than 1,
a severity change, applicability, paths or contradiction) and blocks when the higher of the recorded and current severity reaches the
threshold. The answer is revalidation obligations, never an approval. A refusal is admitted only when the request actually has an
assumption verified after the as-of date or expiring before it was verified. Fixtures are `testdata/fixtures/review-revalidate-assumptions`;
`TestRealBinaryRevalidateAssumptions` runs the shared requests.

## Artifact disposition client (#42)

`ValidateDisposition` runs `chronwarden artifact validate-disposition` for one test or counterexample artifact. The host supplies the
scan result, publication authority, target presence, the defective, fixed and integration subjects, the protected check, the production
path fact, any duplicate digest, the earlier dispositions and its admitted receipts. Only independent-execution receipts of this digest
and check on the two subjects count. An accepted answer is admitted only when its disposition is the proposed one and the request
supports that transition: a promotion needs a clean scan, a valid artifact, granted authority, a production path and an actor other than
the author; fixture-only and awaiting-authority need a clean scan and a valid artifact; a duplicate needs its digest; sensitive needs a
flagged scan; not-applicable needs an absent target; invalid is always accepted, with the validation reason when there is one. The
reason, duplicate, constraint and relied-receipt lines must match that. Refusal codes are the core's and are returned as codes, never as
usable dispositions. Fixtures are `testdata/fixtures/artifact-disposition`; `TestRealBinaryValidateDisposition` runs the shared requests.

Limits (#40 to #42): none of the three has a production caller. The host still decides what an obligation means for its carried
records, how an assumption is revalidated, and storage, retention and import of artifacts. The disposition admission checks the
transitions the request can show; the core's refusal codes are not re-derived.

## Behavior

- **Opening a binary.** `Open` refuses, with a named cause:
  - a malformed release record, or a record for another target (`ErrBinaryUntrusted`, `ErrBinaryIncompatible`);
  - a relative or unclean path, a missing or non-executable file, or a symlink (`ErrBinaryMissing`);
  - a file not owned by the current user, or writable by group or others, or any ancestor directory up to `/` that is a
    symlink, is not owned by the user or root, or is group- or world-writable (`ErrBinaryUnprotected`). There is no
    exception for sticky directories such as `/tmp`;
  - a file larger than 64 MiB or with another sha256 (`ErrBinaryCorrupted`);
  - a failed or garbled `version` handshake, another protocol, or another product tree.
  The handshake runs once, in `Open`. It is a consistency check: the pinned digest, not the tree the binary reports
  about itself, is what authenticates it.
- **Every use re-verifies.** `CheckSubject` and `Decide` take the `*Binary` from `Open` and repeat the whole check
  immediately before each exec, so a binary replaced, re-linked or exposed after `Open` is refused and never runs.
  The digest is computed from the opened descriptor, and the path must still name the same device and inode.
- **Residual window.** Exec is by path. darwin has no `fexecve`, and Go's `os/exec` cannot exec a descriptor, so a
  process running as the same user can still swap the file between the final check and `execve`. Other users and
  symlink swaps are shut out. A same-user attacker can equally rewrite the host and its release record, so this is
  outside the model. It is marked with a `ponytail:` comment in `binary.go`.
- **Hashing is bounded.** At most 64 MiB is read, in 1 MiB chunks, with the context checked between chunks. A
  cancelled or expired context is reported as cancellation, never as a verdict on the binary.
- **Request bound.** Encoding stops as soon as a request outgrows the core's 64 KiB limit and returns
  `ErrRequestTooLarge` before anything spawns. A request of exactly 65,536 bytes is sent.
- **Child process.** The core runs with an empty environment, in its own process group, under the caller's deadline
  (10 s by default). The whole group is killed on timeout or cancellation. Stdout is capped at 64 KiB and stderr at
  4 KiB. Stdout past the cap is rejected even when the kept prefix parses.
- **Wire format (chronwarden `a9c2c858`, the v11 candidate).**
  - Requests are encoded in canonical field order. A subject carries the claimed subject and the host's own observed
    repository, target, head, base, merge base and tree (mode `local` is accepted); Chronwarden compares them.
  - A `finding` or `carried` line has eight tokens, ending in a **mandatory origin** that is never inferred: `review-role`,
    `person-raised`, `external-reviewer`, `host-gate` or, on carried records only, `carried-lineage`. A seven-token line is
    refused by the encoder before it reaches the core.
  - A decision request also carries the compiled policy record (schema, independence, mutation guard, claimed and
    pinned digest, which Chronwarden recomputes), the producer and reviewer identities, assumptions (free text is
    percent-encoded here), context gaps, evidence records and human decisions.
- **Response validation.** Framing, request id, status and exit code must agree. Decisions must be consistent with the
  core's verdict precedence (a carried id listed as both `blocking` and `contradiction` gives `escalate`; an approve lists no
  gap). They must also be admitted by the request:
  - the echoed subject and policy are the ones sent, and the producer and reviewers are ones the request named;
  - missing roles equal required minus completed;
  - only ids that were sent are named, every echoed `evidence` record is one the request sent, and every `cleared-obligation`
    names a clearing finding, check and receipt that the request carried (a substituted core cannot drop an obligation by
    citing a receipt the host never admitted);
  - every carried obligation is either still `blocking` or named in a `cleared-obligation` line, and a cleared id was
    carried and is not also blocking; gaps and human decisions are echoed.
  Whether a clearance is deserved is Chronwarden's decision. The Go side no longer re-derives it, so the earlier Go copy of
  the clearance rule (`clears`) is retired with this change.

## Traceability client (#55)

`CheckTraceability` runs `chronwarden review check-traceability` over the requirements, links and evidence the host mapped. The
client sends the requirement digests, each link with its recorded and current digests and evidence id, and the declared evidence
states. It admits an answer only if it names every requested requirement exactly once, sorted by id, and a `complete` verdict
only when every requirement is `traced`. A refusal is admitted only when the request actually repeats a requirement or links to an
undeclared one. A `traced` status is the host's reported coverage, never approval, protected evidence or an input to `review decide`,
and the client keeps the statuses Chronwarden's. Nothing in the production path calls it. Fixtures are
`testdata/fixtures/review-check-traceability` (`ponytail:` the client checks shape and coverage, not the status rules, so a
drifted rule is caught only by the shared real-binary fixtures); `TestRealBinaryCheckTraceability` runs the shared requests.

## Finding match client (#58)

`MatchFindings` runs `chronwarden review match-findings` for one revision's findings against the lineages the host recorded. The client
sends each lineage and finding with the fingerprint the host computed, and the fingerprint version. It admits an accepted answer only if it
has one `match` per requested finding, names only requested lineages, echoes each finding's severity, and lists candidates only under an
`ambiguous` outcome. Fingerprints are compared only by Chronwarden, and the outcome rules stay Chronwarden's; the client re-derives neither.
A match is history, not a verdict: it never suppresses or downgrades a finding, and nothing in the production path calls it. Fixtures are
`testdata/fixtures/review-match-findings`; `TestRealBinaryMatchFindings` runs the shared requests.

## Verification discovery client (#56)

`DiscoverVerification` runs `chronwarden review discover-verification` over the host's complete listing, its test-mapping rules and the
changed paths (with the Go changed lines for the concurrency rule). Nothing runs: the answer names which conventional and host-mapped test
commands and which strategies apply, and an unmapped or unlisted path is never covered. The client admits an answer only if it is for the
inventory sent, covers exactly the changed paths with their kinds, calls every path unknown when the listing is not complete and non-empty,
and is internally consistent: the unmapped and unknown lines, the full-scope reasons and the selected count agree with the change blocks.
The selection and strategy rules stay Chronwarden's. A selection is never a result the host has run, and nothing in the production path calls it.
Fixtures are `testdata/fixtures/review-discover-verification`; `TestRealBinaryDiscoverVerification` runs the shared requests.

## Strategy set client (#38, #39, #57)

`SelectStrategySet` runs `chronwarden review select-strategy-set` for one change's risk and the host's outcome per strategy for the head. The
client sends the head, the guard mode, the impact status (omitted when there is no classification) and its domains, and each result with its
catalogue version, head and outcome. It admits an answer only if it judges all five strategies in canonical order (each either required or
omitted), its verdict and reason agree, a blocking verdict appears only under `required`, a mode-off request omits everything, and the overall
line is the worst required verdict and blocks when any required one does. The selection rules and the reasons stay Chronwarden's. A
sufficient verdict is the host's reported outcome, not a result the client ran, and nothing in the production path calls it. Fixtures are
`testdata/fixtures/strategy-set`; `TestRealBinarySelectStrategySet` runs the shared requests.

## Shadow comparison client (#45)

`CompareShadow` runs `chronwarden evaluation compare-shadow` on one Chronwarden review and one external review of the same subject. The
client sends the subject of each side, the reviewers, whether the external review was committed first, each side's findings with their
location, and the adjudications the host holds. It admits an answer only if it is for the subject sent, is not measured, covers each
finding of each side exactly once, names each disagreement with the adjudication the request sent (or unadjudicated), and lists the
Chronwarden-only disagreements before the external-only ones. The counts must add up to the lines. A refusal is admitted only when the
request really has a subject mismatch, an external review not committed first, or an adjudicator who reviewed either side (compared
without regard to case). The external review is never ground truth, and the answer computes no rate. Nothing in the production path calls
it. Fixtures are `testdata/fixtures/evaluation-compare-shadow`; `TestRealBinaryCompareShadow` runs the shared requests.

Evaluation score (#43) needed no change. Its fixtures and protocol section are unchanged between `a9c2c858` and `c2611968`, so
`evaluation.go` and its real-binary test still cover it.

## Not done or blocked

- **Cross-repository compatibility CI (design slice O4) is blocked.** It needs a credential that can read the
  private `bogdaniel/chronwarden` repository, or a published release asset, and neither exists. No CI job was added,
  because it would depend on a secret that does not exist. Until the owner creates the credential and makes the job
  required, the build-tagged real-binary tests (`TestRealBinary`, `TestRealBinaryIdentity`) run only locally. Ordinary
  green CI does not prove compatibility with the binary.
- **No pinned release.** `TestRealBinaryIdentity` computes the digest from the binary it is given. That proves
  compatibility, not provenance. The embedded release pin and updater install step (design slices O2 and O3) replace it.
- **No production wiring (O5).** No production caller uses `Open`, `CheckSubject`, `Decide` or `PlanReview`.
- **Fixtures are candidate fixtures.** `testdata/SOURCE` pins chronwarden `a9c2c858` (the v11 candidate), which is not an accepted release. Commands added after that pin use `c2611968` (the v25 candidate), recorded in `testdata/SOURCE`.
- **`review plan` (#49, partial; `PlanReview`).** The host sends its compiled facts (required roles, role contracts, policy digest and revision, material, impact, admitted results, attempts, independence facts) and gets either the invocations still owed or a decision. The client admits an answer only if a pending plan owes exactly the required roles with no admitted or completed result, each under the contract, material and policy the host sent and with distinct keys, and a decided plan only when no role is owed (its decision is then admitted as `Decide`'s is). It schedules nothing and derives no role. Invocation keys are Chronwarden's length-prefixed text (about 400 characters), longer than an ordinary token, so they travel under a separate 2048-character bound (`ponytail:` opaque text; hash it in the core if keys must be short). The real-binary test (`TestRealBinaryPlan`) drives pending, failed-attempt-stays-owed, one-role, decided and replayed-completion states.
- **`review select-roles` (#28; `Select`).** The host sends the policy floor and its classified impact; Chronwarden answers the required roles with the digest of the record they form. The client admits an answer only if it keeps every floor role under the `policy-floor` rule (and no other role under it) and, for an impact that is unavailable, refused or contains `unknown`, requires every specialist kind: a selection can only raise the floor. Which kind a domain requires stays Chronwarden's rule. `TestRealBinarySelectRoles` runs security, documentation-only, refused, unknown-domain and below-floor cases against the built binary.
- **`review change-impact` (#30; `Classify`).** The host reports the files of its change (and the changed Go lines) with a status of complete, unreadable or over-bound; Chronwarden classifies them into risk domains. The client admits an answer only if a change that was not read whole classifies as exactly unknown risk and every path the answer names is one the request sent; the classification rules stay Chronwarden's. `Impact.Domains()` returns unknown risk for any answer that is not an accepted classification, including a refusal or a request over the protocol bound, so a host that reads domains from it can never treat a failure as low risk. `TestRealBinaryChangeImpact` covers security, a Go statement, documentation only, a file no rule matches, an unreadable change and a duplicate path.
- **`review independence` (#25; `Independence`).** The host sends one reviewer and every lineage author with their attested provider facts and the policy's required dimensions; Chronwarden answers a standing, the satisfied dimensions and the problems. The client admits an answer only if it is for the reviewer sent, names only lineage ids the request sent (a problem names the lineage id, which the real binary showed), and an independent standing satisfies every required dimension. `IndependenceResult.IsIndependent()` is true only for an accepted independent standing, never for a refusal or failed run. It is evidence, not authorization, and what a dimension means stays Chronwarden's rule; this is the answer that OS #1097's Go independence evaluation retires into once the adapter is accepted. `TestRealBinaryIndependence` covers another vendor, the same vendor and an unknown provider.
- **Commands not yet in the client:** `review validate-result`, `review report`, `review local`, and the refutation and independent-test commands.

## Verification

- `go test ./internal/chronwarden -count=1`: the fixture, encoder, parser, host-invariant, identity (`TestOpen*`,
  `TestEveryRunReverifiesTheOpenedBinary`), bound (`TestEncodeEnforcesTheRequestBound`,
  `TestFileDigestIsBoundedAndCancellable`) and environment (`TestTheCoreGetsAnEmptyEnvironment`) tests. The fake core
  is a copy of the test binary in a private directory under the package directory.
- Real binary, run locally from a chronwarden checkout at the pinned commit:

  ```sh
  CORE=$(cd ../chronwarden && pwd -P)
  (cd "$CORE" && CHRONWARDEN_PRODUCT_TREE=$(git rev-parse HEAD^{tree}) cargo build --locked)
  CHRONWARDEN_BIN=$CORE/target/debug/chronwarden \
  CHRONWARDEN_PRODUCT_TREE=$(git -C "$CORE" rev-parse HEAD^{tree}) \
    go test -tags chronwarden_integration ./internal/chronwarden -run 'TestRealBinary' -count=1
  ```

  `CHRONWARDEN_BIN` must be a clean absolute path (no `..`, hence `pwd -P`) whose ancestors pass the ownership
  checks above.
