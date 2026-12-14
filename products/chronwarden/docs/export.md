# Controlled one-way export to `bogdaniel/chronwarden`

During incubation `products/chronwarden/` in `bogdaniel/zenchron-engineering-os` is the only writable source (#1003,
#1037). The export publishes accepted product history one way. Nothing in the destination may be edited
independently.

## Procedure

Only revisions merged to `main` after independent review and green CI are exported.

```sh
git fetch origin main
SOURCE=$(git rev-parse origin/main)
PRODUCT_TREE=$(git rev-parse "$SOURCE:products/chronwarden")
SPLIT=$(git subtree split --prefix=products/chronwarden "$SOURCE")
test "$(git rev-parse "$SPLIT^{tree}")" = "$PRODUCT_TREE"     # byte-identical product tree
git clone --no-local . "$SCRATCH/standalone" && git -C "$SCRATCH/standalone" checkout "$SPLIT"
(cd "$SCRATCH/standalone" && cargo test --workspace --locked && cargo build --workspace --release --locked)
# Remote steps: only with verified access and explicit authorization.
gh repo view bogdaniel/chronwarden --json visibility,viewerPermission   # must be PRIVATE with write access
git fetch https://github.com/bogdaniel/chronwarden main                  # destination must be an ancestor of $SPLIT
git merge-base --is-ancestor FETCH_HEAD "$SPLIT"                         # otherwise stop: divergence, never force
git push https://github.com/bogdaniel/chronwarden "$SPLIT:refs/heads/main"
```

`subtree split` is deterministic, so a retry produces the same commits. A destination that is not an ancestor of the
new split means it was written independently. Stop, report it, and never force-push.

Record the following for every export, as a comment on #1037: source repository and commit, `PRODUCT_TREE`, `SPLIT`
and its tree, the destination commit, the PRs and issues it includes, their review and CI references, and the
destination's own CI result.

## Local proof (2026-12-14, candidate only, not exported)

This was run in a scratch clone at the unmerged candidate `b1a101717500253cb0f259d2774861e688e05099` (branch
`feat/1041-finding-reconciliation`):

- Product tree `b69bfc113fb1d5df15631e50daee0471609fc3bf`. Split commit `4e6e14a27aa965e014d78dfb68591ea38cc0d5d0`,
  with the same tree.
- The split repository holds 92 tracked files, all of them product files: `crates/`, `fixtures/`, `docs/`, the
  Cargo files, the toolchain pin, `AGENTS.md` and `.gitignore`.
- In the split repository, `cargo test --workspace --locked` passed all suites (4, 4, 16, 10 and 1 tests) and
  `cargo build --release --locked` finished. No Go tree, dashboard, credentials or network service was present.
- The Rust sources and manifests have no dependency on OS code. The only mentions of OS paths are lineage comments in
  two test files.

## Blockers and gaps before a real export

- **Destination:** `gh repo view bogdaniel/chronwarden` answered "Could not resolve to a Repository". Either the
  repository does not exist or this account cannot see it. The owner must create it (private) and grant access.
- **Nothing accepted yet:** no Chronwarden revision has been merged, and unaccepted candidates are never exported.
- **Standalone rules and CI:** `AGENTS.md` here defers to the OS root `AGENTS.md`, and CI runs from the OS workflow.
  Before cutover the destination needs its own copy of the applicable rules and its own CI, recorded in the lineage
  index. Cutover itself needs separate owner approval (#1003).
