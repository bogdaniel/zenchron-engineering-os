# Frozen oracles (#1040)

A frozen oracle is the independently authored and independently finalized test artifact that protected execution runs
against a candidate (#1023). Its bytes, intent, check and finding lineage are fixed by a digest the host computes, so a
candidate or its producer can neither replace nor edit the oracle that judges it. This page covers the artifact store.
Executing an oracle and admitting its receipt is `independent-execution-receipts.md`. What became of a finalized oracle
(promoted, duplicate, fixture-only, sensitive, invalid, not applicable, awaiting authority) is recorded here; the import
of a promoted test into a pull request is outstanding.

## Feature diagram

```mermaid
sequenceDiagram
    participant Author as signed-in author (test or refutation agent's operator)
    participant Admin as independent administrator
    participant API as control plane (authHandler)
    participant Store as agent-runs.json.oracles
    Author->>API: POST /api/v1/oracles (repository, check, lineage, runner, path, intent, tests, content)
    API->>API: repository access, validate path/tests/bounds, digest = sha256(domain + canonical JSON)
    API->>Store: draft (id = digest[:32], version, author), one atomic write
    Admin->>API: POST /api/v1/oracles/{id}/finalize
    API->>API: enforced policy + administrator + user is not the author
    API->>Store: state finalized, finalized_by, finalized_at (content and digest untouched)
    API-->>Store: refused authoring, finalizing or self-finalizing: denial record (operation, actor, subject, rule) before the 403
    Admin->>API: POST /api/v1/oracles/{id}/disposition (disposition, reason, promoted_to for a promotion)
    API->>API: enforced policy + administrator + user is not the author + oracle finalized + not already promoted
    API->>Store: append to dispositions (history kept; content and digest untouched)
    Author->>API: GET /api/v1/oracles/{id} (repository access, else 404)
```

## Behavior

- An oracle is identified by its digest: the SHA-256 of the domain tag `zenchron/frozen-oracle/1` and the canonical JSON of
  repository, check id, finding lineage, runner, path, intent, tests and content. The author, version and state are not
  part of it. The same bytes in the same check are the same oracle (a second create is 409).
- There is no route that edits or deletes an oracle. A change is a new oracle: `supersedes` names a finalized parent in
  the same repository, check and finding lineage, the version is the parent's plus one, and a parent is superseded at
  most once. Earlier versions stay valid for the receipts already issued against them.
- Authoring needs an identified signed-in user with access to the repository. Finalizing needs an administrator of an
  enforced access policy who is not the author; with no access policy nothing can be finalized, because with no policy
  every caller is the operator and independence could not be shown.
- Only a finalized oracle that has not been found invalid or sensitive may be bound to an execution expectation or claimed
  for execution (`oracleStore.finalized`).
- **Disposition (#1040).** A finalized oracle with no decision is `awaiting-authority`. An administrator of an enforced
  access policy who is not the oracle's author appends a decision from the closed set `promoted`, `duplicate`,
  `fixture-only`, `sensitive`, `invalid`, `not-applicable`, `awaiting-authority`, with a reason of at most 1 KiB.
  `promoted` also names where the test now lives (`owner/repo#123` or `owner/repo@<40-hex commit>`), and no other
  decision may carry that field. The history is append-only (at most 50 entries) and nothing deletes the oracle, so no
  valuable test is silently discarded. A promotion is final: the original independent evidence stays immutable even when
  the maintained copy evolves. A `sensitive` oracle's bytes and intent are withheld from `GET /api/v1/oracles/{id}` for everyone but administrators of an enforced policy. `invalid` and `sensitive` stop any further dispatch or claim of the oracle but keep its
  bytes; a later `awaiting-authority` decision, recorded in the history, makes it runnable again. Startup refuses a
  history that the author wrote, that follows a promotion, or that sits on a draft.
- Input is bounded and validated: a clean repository-relative path ending in `_test.go` that cannot reach Git metadata,
  1 to 100 Go test names, each defined in the content, at most 64 KiB of UTF-8 content without NUL, an intent of at
  most 8 KiB. The only runner is `go-test`.
- Startup re-derives every digest and refuses a record that was altered, finalized by its author, or has an invalid
  parent.

- **Denial records (#1040).** Every refusal of the oracle authority that is an authorization decision is recorded in
  `agent-runs.json.oracles` before the caller sees the 403: `oracle.create` without an identified user
  (`identified-user`) or outside the repository access (`repository-access`), and `oracle.finalize` by a non-administrator
  (`enforced-administrator`) or by the author (`independent-finalizer`); `independent-execution.claim` by a worker that is not an enrolled independent executor (`independent-executor`); and `independent-execution.upload` by a worker outside the repository (`repository-access`), by a worker that is not the assignee (`assigned-executor`), by a worker that is not an enrolled executor (`independent-executor`), or replaying another worker's admitted receipt (`receipt-owner`). A record holds a sequence number, the time, the
  operation, the actor, the subject (oracle ID, a prefix of its digest, or the worker or receipt ID the operation named) and the rule. A repeat of the same operation, actor, subject and rule (a worker that keeps polling a refused endpoint) updates that record's `repeats` and `last_at` instead of adding one. Validation failures (400, 422, and 409 for a worker's own replay) are not
  denials. The log is append-only, verified at startup (sequences 1..n, every field set) and bounded at 10,000 records
  (`ponytail:`); when the write fails the request is still refused but answered 500, so a failed record is never silent.
- **Artifact workspace (#1040, worker).** `artifactWorkspace` (cmd/zenchron-worker/run_isolation.go) is the sandbox of a
  test or refutation agent: it writes only its artifact directory and that directory's `.tmp`; the candidate checkout and
  its Git metadata are readable but not writable; protected locations are neither readable nor writable. Overlapping
  layouts are refused before anything runs. The constructor and its Seatbelt tests exist; no run kind uses it yet, so the
  test or refutation agent runtime is outstanding. Seatbelt enforces it on macOS only: elsewhere verification is unconfined
  (#815), so the workspace is not isolation there.

## Limits and compatibility

- The oracles share one state file next to the run store (`agent-runs.json.oracles`). It is new and optional: an older
  binary never opens it, so a mixed-version or rolled-back control plane simply cannot use oracles and loses nothing
  already stored. Nothing deletes an oracle. The field is omitted until a decision exists, so state written before it loads
  unchanged; an older binary rejects unknown state fields and refuses to start while a disposition exists, so rolling back across one needs the file restored, never a silent loss of the history. The denial log (`denials`) follows the same rule: it is omitted until a refusal exists, and an older binary refuses to start while it does.
- Outstanding: importing a promoted oracle as a test-only patch into the pull request or a linked regression pull request
  (needs the publication owner and branch authority), the artifact-workspace runtime wiring, and the Reviews display.
- ponytail: one state file (about 700 oracles at the size cap); move the bytes to content-addressed files beyond that.
- Which oracle a finding requires is the obligation owner's decision (#1087, held); this store only guarantees that the
  oracle it names is independent and immutable.

## Verification

`go test ./cmd/zenchron -run Oracle -count=1`
