# Chronwarden agent rules

The repository root `AGENTS.md` applies in full here. This file adds only what is specific to Rust and to this
product. During incubation the source of truth is `products/chronwarden/` in `zenchron-engineering-os`; nothing else
may write to it independently.

## Boundaries

- This workspace builds and tests on its own. It must never depend on `cmd/`, `internal/`, `dashboard/`, Zenchron
  state formats, credentials or a running worker.
- Chronwarden owns pure review semantics: subjects, findings, evaluation of obligations it is given, and review
  strategies. The Go host keeps scheduling, provider execution, context, memory, policy compilation, evidence
  admission, verification execution, credentials and GitHub actions (#1037, `docs/adr/0001-review-core-boundary.md`).
- Crates are ownership boundaries: `chronwarden-core`, `-policy`, `-evidence`, `-engine`, `-api`. Add a crate only
  when a slice puts real code in it. No empty crates and no speculative traits.

## Rust rules

- The toolchain is pinned in `rust-toolchain.toml` and `Cargo.lock` is committed. Every command runs with `--locked`.
- `unsafe` is forbidden across the workspace. Changing that needs explicit owner approval and an independent audit.
- No `unwrap`, `expect` or `panic!` in library code on any input. Return typed errors. Tests may use
  `unreachable!` for fixtures.
- New dependencies need owner approval. Record each one's purpose, license and maintenance in the ADR.
- No async runtime unless a slice measurably needs one.

## Checks

Run these from `products/chronwarden/`. CI runs the same commands (`.github/workflows/ci.yml`, job `chronwarden`):

```sh
cargo fmt --all -- --check
cargo clippy --workspace --all-targets --locked -- -D warnings
cargo test --workspace --locked
cargo test --workspace --doc --locked
cargo build --workspace --release --locked
```

A test run that executes zero tests, or skips any, fails CI. A candidate change must not edit this file, CI, lint
settings or the toolchain pin to make itself pass. Those changes go in a separate PR with human review.
