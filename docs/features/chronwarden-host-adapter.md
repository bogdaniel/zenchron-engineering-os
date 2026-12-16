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

## Review plan client (#49, OS #1038)

`PlanReview` runs `chronwarden review plan`: the host sends the review facts it compiled (required roles, one contract digest per required role, policy digest and revision, material, impact domains) and the attempts and admitted results it already holds, and gets either the invocations still owed or a decision made by the same path as `review decide`. It runs nothing and schedules nothing: the host (WorkGraph, the shared agent harness) runs each invocation and reports it back by key. The plan completes a role only from a `completed` attempt or an `admitted` result; `CompletedRoles` must be empty.

The host admits an answer only if it agrees with the request: the owed roles equal the required roles without a completed or admitted result, each invocation carries the request's contract, material and policy, a retried role keeps the key of its earlier attempt (so it deduplicates), and a decided plan has no owed role and passes the `review decide` admission with every required role completed. A decided plan is a verdict, not an approval: only `approve` permits approval, and Chronwarden's own refusals (`replayed-result`, `contradictory-result`, `unknown-invocation`, `unsupported-evidence-claim`) are returned as typed codes.

Not covered: the key is the core's opaque text; the host does not recompute it. Nothing here wires WorkGraph or the standalone PR review to the plan; that migration (#1038) is still open and gated on an accepted Chronwarden release.

## Change-impact and select-roles clients (#30, #28)

`ClassifyImpact` and `SelectRoles` run `chronwarden review change-impact` and `review select-roles`. The host reports the files of the change (or that it could not read or bound it) and its compiled policy floor; Chronwarden returns the risk domains and the roles the review requires. Both are pure evaluations of what the host reports: whether a file list is the real change, and which floor the policy compiles, stay the host's facts.

The host admits an answer only as far as it can without re-deriving the semantics: an unreadable or over-bound change is unknown risk and nothing else; a named path was sent in the request; domains and roles are in the core's fixed order without repeats; a selection echoes the policy schema, keeps every floor role under the floor rule (a substituted binary cannot lower the floor), and names only domains the request sent (or `unknown` under the unknown-risk rule). Paths may be longer than an identifier and non-ASCII; a path or go-line with a control character is refused before the core is asked.

Not covered: the Go classifier of OS #1096 is **not** replaced and the Go host does not consume the selection yet; both wait for an accepted Chronwarden release, and #1096 stays ownership-held. The selection's policy digest is Chronwarden's and is passed on, never computed here.

## Independence client (#25, OS #1097)

`EvaluateIndependence` runs `chronwarden review independence`: the host sends the reviewer's and each lineage author's attested identity (kind, delegation, profile, provider, vendor family) and the dimensions policy requires, and gets a standing (`independent`, `not-independent`, `identity-conflict`, `same-profile-review`) with the satisfied dimensions and one problem per failed dimension and author lineage. Unknown provider or vendor family is sent as unknown and can never satisfy a dimension that names it.

The host admits an answer only as far as the request fixes it: the answer is about this reviewer; every problem names a lineage the request sent; `independent` carries no problem and satisfies every dimension the request required; every other standing names at least one problem. Only `independent` is independence: the caller must require it. The identity and delegation gates of `review decide` are separate and still apply.

Not covered: the Go lineage checks of OS #1097 are **not** replaced, and nothing consumes this client; both wait for an accepted Chronwarden release, and #1097 stays ownership-held. A `validate-result` client and the refutation and independent-test validators are not written; they have no Go caller until #1038 migrates a role.

## Reviewer result client (#24, OS #1038)

`ValidateReviewerResult` runs `chronwarden review validate-result`: the host sends the subject, the digest of the instruction the reviewer was invoked with and its typed result (outcome, every review dimension exactly once, up to ten findings), and gets the same result back validated. Chronwarden refuses malformed results, an unknown or repeated dimension, a disproven claim and an instruction digest other than its own.

The host admits an answer only as far as the request fixes it: the outcome, digest, unable reason and every finding as sent; the obligations exactly the applicable dimensions left uncovered, in vocabulary order; and one permitted change, a claimed `confirmed` or `proven` finding returned `unverified`. A reviewer's claim therefore never reaches the host as a verified fact, and a substituted binary cannot launder one. A validated result is evidence for a decision, never an approval, an execution receipt or an authorization, and an ACCEPT that carries obligations is not an acceptance.

Not covered: the rules of what a result may contain (an ACCEPT carries no defect finding, a BLOCK carries one that can block) stay in the core; the client only encodes and checks consistency. Nothing consumes the client yet; it waits for an accepted Chronwarden release and #1038's role migration.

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

## Not done or blocked

- **Cross-repository compatibility CI (design slice O4) is blocked.** It needs a credential that can read the
  private `bogdaniel/chronwarden` repository, or a published release asset, and neither exists. No CI job was added,
  because it would depend on a secret that does not exist. Until the owner creates the credential and makes the job
  required, the build-tagged real-binary tests (`TestRealBinary`, `TestRealBinaryIdentity`) run only locally. Ordinary
  green CI does not prove compatibility with the binary.
- **No pinned release.** `TestRealBinaryIdentity` computes the digest from the binary it is given. That proves
  compatibility, not provenance. The embedded release pin and updater install step (design slices O2 and O3) replace it.
- **No production wiring (O5).** No production caller uses `Open`, `CheckSubject` or `Decide`.
- **Fixtures are candidate fixtures.** `testdata/SOURCE` pins chronwarden `a9c2c858` (the v11 candidate), which is not an accepted release.
- **Commands not yet in the client:** `review report`, `review verify-report`, `review render-report`, `verify run` and the refutation and independent-test commands (no Go caller until #1038 migrates a role). `review local` is deliberately **never** a client command: it is Chronwarden's standalone host, and calling it from Zenchron would make a second harness and scheduler beside the OS-owned ones.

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
