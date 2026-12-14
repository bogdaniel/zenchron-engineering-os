# ADR 0001: Chronwarden review core boundary

Status: proposed for owner review (#1037). Date: 2026-12-14.

## Decision

Chronwarden is a Rust Cargo workspace at `products/chronwarden/`. It owns the portable review semantics; the existing
Go control plane stays the host and keeps every capability with side effects or authority. The two will talk through
a versioned, bounded subprocess protocol: Go starts `chronwarden`, writes one request and reads one result. There is
no FFI, no CGO, no server and no daemon.

```mermaid
flowchart LR
    subgraph host["Go host: cmd/zenchron, cmd/zenchron-worker"]
        S[Scheduler and WorkGraph] --> A[Review adapter]
        G[GitHub client] --> A
        C[ContextPack, RTK, memory] --> A
        A --> E[Evidence admission and authority]
    end
    subgraph cw["Chronwarden: products/chronwarden"]
        CORE[chronwarden-core: subject, findings]
    end
    A -- "stdin: versioned request (planned)" --> CORE
    CORE -- "stdout: typed result or error (planned)" --> A
```

## What exists now (R0)

- `chronwarden-core`: `ReviewSubject` with three provenance modes (delivery, standalone pull request, retrospective).
  It requires exact 40-character commit ids. It refuses a delivery whose producing run did not produce the head,
  refuses approval of a retrospective revision, binds the target branch and merge base, and fails closed when the observed repository, target, head or base differs.
  The integration subject and workflow/policy versions from #1013 are not modelled yet, so #1013 stays open.
- Finding reconciliation (`chronwarden_core::decide`, #1022/#1041): pure rules over admitted findings, carried
  obligations and required roles. Confirmed and disproven claims need an independent-execution receipt and proven
  claims a receipt; weaker claims are downgraded or ignored. The host verifies receipts. Exposed as `chronwarden review decide`, with the Go
  client `internal/chronwarden.Decide`; no production Go path calls it yet (#1038).
- `chronwarden-api` and the `chronwarden subject check` command: the `chronwarden/1` line protocol (`docs/protocol.md`)
  with golden fixtures. It is line-based so that it needs no dependencies; `serde` is not approved.
- No dependencies.

## Not yet built

- The `chronwarden` binary and wire protocol: request id, schema version, capability negotiation, size limits,
  timeout, cancellation and process-tree cleanup on the Go side. The JSON encoding needs `serde` and `serde_json`,
  which wait on owner approval.
- `chronwarden-policy`, `-evidence`, `-engine`, `-api`, and the Go adapter that both entry points will use (#1038).

## Export

The export procedure, the local proof that the split builds standalone, and the current blockers are in
`docs/export.md`.

## Consequences

- The Go review logic listed in `docs/architecture/m3.1-reconciliation.md` stays authoritative until #1038 moves each
  entry point to the core, with a retirement row in the ownership map for each move.
- Chronwarden may shadow-review its own changes, but it cannot accept them. Acceptance comes from external review and
  protected CI.
