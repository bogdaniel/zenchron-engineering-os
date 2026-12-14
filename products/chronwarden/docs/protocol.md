# `chronwarden/1` subprocess protocol

The host runs `chronwarden subject check`, writes one request on stdin and closes it, then reads one response from
stdout. The protocol has no other commands yet; any other arguments exit 2 with no output.

## Request

UTF-8 and at most 16 KiB, with LF line endings (CRLF is `malformed`). The first line is `chronwarden/1`. Then come `key value` lines, then a line `end`. Only a
final newline may follow `end`. Every value is a single token, with no whitespace.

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
  `unexpected-field`, `invalid-field`, `invalid-request-id`.

Only errors found while parsing, and `invalid-request-id`, carry `request -`; every later error echoes the id.
The host must treat anything else as a failure: a missing or malformed response, a mismatched `request` id, a
timeout, or a crash. It must also bound what it reads from stdout and stderr, and kill the process group on timeout or cancellation.
The core starts no child processes. Codes never change meaning; an
incompatible change becomes `chronwarden/2`.

## Fixtures

`fixtures/protocol/*.request` and `*.response` are golden pairs. The Rust tests (`crates/chronwarden-api/tests`) and
the Go host tests (`internal/chronwarden`) both read them. A change to a fixture is a protocol change.
