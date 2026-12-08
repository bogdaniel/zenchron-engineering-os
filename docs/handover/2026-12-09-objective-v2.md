# Handover — Objective v2 completion (2026-12-09)

Durable state for the next session. Repository state, issue acceptance evidence and canonical verification are authoritative; this note only points at them.

## Current revisions

| | Revision |
|---|---|
| `main` | `874741cd` (Merge #807, targeted recovery) |
| Canonical installed release | `874741cd` (managed install, auto-updated from trusted main) |

## Completed

- **Objective v2 (#619) — closed.** All slices #618, #620–#632 closed against their own acceptance criteria. Final reports: #632 (PASS, owner relay count, findings) and #630. The dogfood Objective *Ceramics shop* (01bdc426) was accepted by the owner (revision 5, 7 completed WorkGraphs). Matrix: comments on #619.
- **#279 benchmark — closed.** Feature *Product Workspace Engineering Intelligence* merged as #795 (owner-authorized for that PR only). The measured comparison with the direct-agent baseline (#781, draft, kept for evidence) is unfavourable to Zenchron and is preserved unchanged in the #279 comments. Efficiency audit and design: `docs/architecture/adaptive-execution.md` (#801).
- **#744 — closed.** Finished graphs, plans and runs archive out of live state with resolvable references.
- **Dogfood shop** (`bogdaniel/zenchron-test`): PRs #50–#58 merged (specs/ADRs, five decomposed Tasks, 30-minute order expiry, re-planned stale Task). Acceptance data and screenshots preserved outside the repo at `~/zenchron-shop-acceptance-2026-12-08` (preview stopped).

### Merged PRs (2026-12-07 → 2026-12-09)

- #807 feat: targeted recovery plans for failed work graphs
- #804 feat(dashboard): show recorded delivery evidence on Live Objectives (#630)
- #803 feat(objectives): pre-dispatch plan validation for owned paths and reviewers
- #801 docs(architecture): adaptive execution strategy and #279 audit
- #800 fix(objectives): reviewer environment failures and genuine finding conflicts
- #799 fix(objectives): keep the revision completed inherited work was delivered against
- #796 fix(dashboard): require an explicit approval target for proposals
- #795 Product Workspace Engineering Intelligence (#279 benchmark)
- #792 fix(objectives): refuse stale candidates for every publisher and merge
- #791 feat(stories): decision record, approval choice and requirement revisions
- #787 fix(objectives): reload proposed and approved decomposition passes
- #786 fix(objectives): inherited requirements, stale candidates and change impact (#632)
- #784 fix(workgraph): refuse plans whose integrated candidate has no review
- #783 fix(workgraph): build dependent producers on accepted upstream candidates
- #782 fix(631): owner review mobile corrections and pending-revision approval guard
- #780 fix: record delegate actors on decomposition requests
- #779 fix: keep confirmed requirement revision in force; 390/1672 layout fixes (#631)
- #778 fix: record delegate actors on story and work item creation
- #777 feat(control-plane): move archived plan stubs out of live state (#744)
- #776 refactor(control-plane): split orchestration API by responsibility
- #775 fix(control-plane): bound archive indexes, plans and findings lookup (#744)
- #774 fix: close #743/#624/#626 acceptance gaps
- #773 docs: Objective v2 reference-design review package (#631)
- #772 test(managed-install): isolate launch environment test from real home
- #771 feat: revision-bound batch approval, estimates and scope diff for decomposition (#627)
- #770 feat(control-plane): archive finished work graphs (#744)
- #769 fix(dashboard): keep mobile targets clear of the bottom nav (#631)
- #768 fix(stories): reload stories saved with effective_revision
- #767 feat(objectives): import existing GitHub issues as Tasks (#628)
- #766 feat: product default workflow history (#626) and mobile parent label (#624)
- #765 feat(objectives): durable decision wait for decomposition passes (#625)
- #764 test: cover #630 coverage denial, restart and shared evidence
- #763 test(dashboard): visual baselines for objective workspace states
- #762 feat: workflow binding history and precedence tests (#626)
- #761 feat(stories): follow-up discovery revises only named requirements
- #760 fix(objectives): name the oldest open child when refusing a parent
- #759 feat(orchestration): bounded engineering context for unit runs (#57)
- #758 feat(stories): durable person decision wait for story discovery (#625)
- #757 feat: detect and resolve GitHub edits to Zenchron-created issues (#628)
- #756 test(objectives): cover multi-Task coordination restart and isolation (#629)

## Outstanding

- **PR #810 — per-run execution locations (#798), not merged.** Implements the owner-approved Option A: runs in `/Library/Caches/zenchron-<uid>/worktrees/<run>` (outside home), read-only agent Git dir with only run + base branches, per-run temp dir, worker-managed offline npm cache, deny patterns checked at open time, fail-closed readiness self-tests for Codex and Claude Code. Two independent security reviews (second: accept); live-provider suite 9/9. **Merge needs separate owner authorization.**
- **PR #802** — closed, superseded by #810; branch `fix/sandbox-worktree-access` restored and preserved.
- **PR #781** — direct-agent baseline (draft, evidence only).
- Draft dashboard PRs #805, #806, #808, #809, #811 exist from other work; not part of this handover.
- Open issues of note: #798 (closed by #810 when merged), #594 visual regression coverage, #643 / #310 / #312 flaky tests, #583 and #585 sign-out/stale-shell, #544 hostname-bound worker identity, #314 / #300 assurance timeouts, #292 CI evidence tiers.

## Architecture decisions in force

- Requirements are revisioned; only a **confirmed** revision is in force. Work pins the revisions it was planned/delivered against (plan `requirement_refs`; decomposed Tasks inherit their parent's refs while open; completed work keeps the revision it was delivered against — #786, #799).
- A **stale** candidate (planned against a superseded revision) is refused for every publisher and merge (#792); impact: `GET /api/v1/stories/{id}/requirements/{req}/impact`.
- Proposal approval is person-only and needs an explicit target (#796); delegates act under bounded delivery delegations recorded as `delegate:<name>`, never as the person.
- Plans must review the integrated candidate (#784); dependents build on accepted upstream candidates (#783); pre-dispatch validation refuses overlapping `owns` paths for concurrent producers and reviewers without a ready sandboxed provider (#803).
- Reviewer environment failures fail the review unit, not producers; producers may answer `no_change`; only genuine contradictions escalate (#800).
- Targeted recovery: `GET /api/v1/work-graphs/{id}/recovery-plan` reuses review-accepted producer candidates via `from_run`; reviews and integration always re-run (#807). Verified read-only on canonical against #279 graphs 0901e207, c3545756, de0fb780.
- Adaptive execution (design, `docs/architecture/adaptive-execution.md`): one producer with mandatory independent review by default; parallel only for genuinely independent responsibilities; prefer targeted recovery over full restarts.

## Verification evidence

- Each merged PR: independent review, focused local checks quoted in the PR, and green `go` / `dashboard` / `macos` CI on its head.
- Canonical checks: #632 comment (expiry end-to-end on an isolated instance, stale-candidate 409, impact before/after), #804 screenshots of the real Objective, #807 canonical recovery-plan comment, #744 archive counts.

## Known limitations and risks

- #810 unmerged: until then sandboxed runs cannot run Git/npm in their worktree (#798); verification runs outside the sandbox.
- With #810: Node installed under the home directory (nvm) cannot start inside the sandbox — install Node outside home for sandboxed npm; Claude Code self-test costs one short model call per worker start on macOS; Linux/Windows untested.
- Monetary cost per run is mostly unrecorded (#276); token totals are provider-reported.
- Codex sandbox reviewer failures were the largest single source of wasted runs in #279 (≤ 25M input tokens).
- `agent_runner.go` (712 lines) and `objectives.tsx` (500) are at/over size targets.
- Dashboard snapshot tests depend on deterministic scroll/evidence settling (`expectStableCapture`).

## Local environment (no secrets)

- Canonical managed install: LaunchAgent `com.bogdaniel.zenchron-engineering-os`, command `~/.local/bin/zenchron-engineering`, data `~/Library/Application Support/zenchron`, releases `~/Library/Application Support/zenchron-installation`. It auto-updates only from trusted, CI-green `main`.
- The installer parses the flat LaunchAgent plist it writes; do not pretty-print it.
- Recovery if the active release cannot start: build the fixed trusted revision with `internal/updater` and point `active-release` at it — this needs the owner's authorization.
- Worker repository verify commands live in `worker.json` (`ZENCHRON_WORKER_CONFIG`).
- E2E: `ZENCHRON_E2E_DASHBOARD_PORT=4199`; never use 4173 (owner's preview). Run focused specs only; the full suite is CI's.
- GitHub App credentials, auth sessions and tokens stay outside the repository.

## Recommended starting points

1. Decide and merge #810, then confirm sandboxed Git/npm on a real run (#798).
2. Use the recovery-plan action (#807) instead of full-graph restarts; measure against the #279 audit.
3. Implement adaptive execution selection from `docs/architecture/adaptive-execution.md` within #54 / #57 / #276.
4. Address the flaky-test issues (#643, #310, #312) before widening CI load.
