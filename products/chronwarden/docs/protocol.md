# `chronwarden/1` subprocess protocol

The host runs `chronwarden subject check` or `chronwarden review decide`, writes one request on stdin and closes it,
then reads one response from stdout. Any other arguments exit 2 with no output.

## Request

UTF-8 and at most 64 KiB, with LF line endings (CRLF is `malformed`). The first line is `chronwarden/1`. Then come `key value` lines, then a line `end`. Every line,
`end` included, ends with LF, and nothing follows the newline after `end` (`trailing-data`); without it the request
is `missing-end`. Field order and the order of a role list carry no meaning; a reordered request is the same request. Every value is a single token, with no whitespace.

| key | required | value |
|---|---|---|
| `request` | always | Correlation id, 1-200 visible ASCII characters, not `-`. It is echoed back. |
| `repository` | always | The host's stable repository id. |
| `target` | always | The branch the change merges into, for example `main`. |
| `mode` | always | `delivery`, `standalone` or `retrospective`. |
| `run`, `run-head` | delivery only | The producing run, and the head the host recorded for it. |
| `pull-request` | standalone only | A positive decimal number, with no sign and no leading zero. |
| `head`, `base`, `merge-base`, `tree` | always | Full 40-character lowercase commit or tree ids. |
| `observed-repository`, `observed-target`, `observed-head`, `observed-base` | always | What the host read just before the call. A changed target is `stale`. |

## `review decide`

The same subject fields, which must be current (otherwise `rejected`), plus:

| key | value |
|---|---|
| `required-roles` | Comma-separated roles that must complete: `code-reviewer`, `refutation`, `independent-test`, `specialist`. `-` is an error (`no-required-roles`). |
| `completed-roles` | Roles whose attempts completed, or `-`. |
| `unknown-blocks-at` | `low`, `medium`, `high` or `critical`: unverified or untested findings at or above it block. |
| `finding` (repeats) | `<id> <role> <severity> <classification> <evidence-kind> <receipt>`, for this head. |
| `carried` (repeats) | The same shape, for unresolved findings from earlier heads. |

Classifications: `confirmed`, `proven`, `unverified`, `external-assumption`, `disproven`, `not-tested`,
`no-counterexample-found`. Evidence kinds are `execution` and `static-proof`; use `- -` for none. The host verifies
receipts before sending them. Finding errors return `invalid-finding`.

An accepted response replaces `approvable` with `verdict approve|request-changes|comment|inconclusive|escalate`,
followed by zero or more lines, in this order: `blocking <id>`, `contradiction <id>`, `missing-role <role>` and
`assumption <id>`. Only `approve` permits approval. The rules are in `crates/chronwarden-core/src/review.rs`. A re-executed disproof clears
unproven reports of the same id whatever their severity, and a confirmed `low` defect does not block. The finding id `-`
is reserved.

## `version`

`chronwarden version` reads nothing and prints `chronwarden/1`, `product-tree <tree>` and `end`, then exits 0. Release
builds set `CHRONWARDEN_PRODUCT_TREE` to the git tree id of `products/chronwarden` at the accepted commit. Any other
build reports `unknown`. Before trusting a distributed binary, the host's `internal/chronwarden.VerifyBinary` checks,
in order: the target, that the file is a regular executable file, the sha256, and this handshake. It refuses with
`ErrBinaryIncompatible`, `ErrBinaryMissing`, `ErrBinaryCorrupted` or `ErrBinaryUntrusted`.

## Response

```
chronwarden/1
request <id, or - when the request failed before its id was validated>
status accepted | rejected | error
approvable yes|no        (accepted only)
code <code>              (rejected or error)
end
```

Exit codes: 0 accepted, 1 rejected, 2 error.

- **Rejected** means the request was well formed, but the subject is not truthful or not current. Codes:
  `invalid-commit`, `invalid-repository-id`, `invalid-target`, `invalid-run-id`, `zero-pull-request-number`, `producer-mismatch`,
  `wrong-repository`, `stale`.
- **Error** means the host sent something malformed or incompatible. Codes: `too-large`, `not-utf8`, `malformed`,
  `unsupported-version`, `unknown-field`, `duplicate-field`, `missing-end`, `trailing-data`, `missing-field`,
  `unexpected-field`, `invalid-field`, `invalid-request-id`, `invalid-finding`, `no-required-roles`.

Only errors found while parsing, and `invalid-request-id`, carry `request -`; every later error echoes the id.
The host must treat anything else as a failure: a missing or malformed response, a mismatched `request` id, a
timeout, or a crash. It must also bound what it reads from stdout and stderr, and kill the process group on timeout or cancellation.
The core starts no child processes. Codes never change meaning; an
incompatible change becomes `chronwarden/2`.

## Fixtures

`fixtures/protocol/` (`subject check`) and `fixtures/review-decide/` hold golden `*.request` and `*.response` pairs. The Rust tests (`crates/chronwarden-api/tests`) and
the Go host tests (`internal/chronwarden`) both read them. A change to a fixture is a protocol change.
