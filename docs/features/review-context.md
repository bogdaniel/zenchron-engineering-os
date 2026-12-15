# Review context for standalone pull requests

For a pull request opened outside Zenchron, the host compiles the reviewer's context for the exact review subject
(#1013) through the existing ContextPack compiler (#839, `compileContextPack`). The pack contains the subject's facts,
the repository rules read at the target base, the changed files with their coverage, and the diff from the merge base
to the head. Repository text is framed as untrusted, the digest binds every subject fact, and material the reviewer
does not receive whole is returned as typed gaps. This is a partial slice of #1016 (B05/B06): the pack is compiled
and tested, but no executor, endpoint or publication path consumes it yet.

## Feature diagram

```mermaid
sequenceDiagram
  participant Caller as future review executor (#1018/#1038, not built)
  participant Obs as pullRequestObservationStore (Current reviewSubject, pinned GitHubID)
  participant Mat as gitHubClient.reviewMaterial (review_context.go)
  participant GH as GitHub REST (read only)
  participant Comp as compileReviewContext (review_context.go)
  participant Pack as compileContextPack (context_pack.go)
  Caller->>Obs: subject and pinned GitHub ID of (repository, number)
  Caller->>Mat: reviewMaterial(ctx, gitHubID, subject)
  Mat->>GH: GET /repositories/{id}/compare/{merge_base}...{head}?per_page=1 (changed-file listing)
  Mat->>GH: GET /repositories/{id}/compare/{merge_base}...{head} (application/vnd.github.diff)
  Mat->>GH: GET /repositories/{id}/contents/AGENTS.md?ref={base} (application/vnd.github.raw+json)
  Mat->>GH: GET /repositories/{id}/git/commits/{base} (only after a 404 on AGENTS.md)
  Caller->>Comp: gitHubID, number, subject, material
  Comp->>Pack: subject, rules, changed files, diff sections + reviewerContract
  Pack-->>Comp: text, digest, mandatory bytes
  Comp-->>Caller: reviewContext{Text, Pack, Gaps}
```

## Behavior

- **Exact revisions.** The diff and the changed-file listing are read for `merge_base...head`, so they are exactly the
  pull request's changes and do not move with the target. The rules are read at the target base, never at the head:
  a pull request cannot supply the rules it is judged by.
- **Pinned repository.** Every read goes through `/repositories/{id}` with the GitHub ID the observation pinned, so a
  repository put behind the same name is never read.
- **Absent rules.** A 404 on `AGENTS.md` means "no rules" only when the base commit itself is readable; otherwise the
  read fails. Absent rules are a `rules_absent` gap and are stated in the pack.
- **Coverage is proven, not inferred.** Each `diff --git` header must match exactly one file of GitHub's listing (for
  a rename, `a/<previous> b/<path>`), and each listed file must have a change. A quoted header, an unlisted change, a
  listed file without a change, or text before the first header fails the compile.
- **Fail closed on size.** A listing of 300 files (GitHub's comparison listing limit) or a response over 1 MiB fails with
  `errReviewDiffTooLarge`. Partitioning is not implemented.
- **Whole files only.** Each file's change is framed on its own and files are added in GitHub's order while their framed
  size fits 60 KiB (`maxContextDiffSize`). A file is never cut part-way; each one left out is marked `omitted` in the
  changed-files section and is a `diff_omitted` gap.
- **Bounded mandatory size.** Rules are cut at 32 KiB and the changed-files listing at 24 KiB, both measured after
  framing, so every mandatory section together stays under the 160 KiB limit. A large pull request yields gaps
  (`rules_cut`, `listing_cut`, `diff_omitted`), never a context overflow.
- **Framing.** The target branch name, the rules, the paths and the diff are inside `<<<`/`>>>` frames. A
  repository-content note says they are task data, that the rules are what the diff is judged against, and that
  `< < <`/`> > >` inside a frame is escaping, not a defect. The reviewer contract follows the manifest, once, last.
- **Isolation.** The compiler takes no pull request title, description, comments, CI results, earlier reviews or
  producer handoff, so none can reach the reviewer. Repository lessons are not included either (see Not done).
- **No checkout.** The pack says no checkout exists: the reviewer judges the material given and reports `unable` when
  it is not enough.
- **Intent.** No requirements are linked to a standalone subject yet, so every pack carries an `intent_missing` gap and
  says the pull request is judged against the repository rules only.
- **Digest.** Repository ID, number, target, head, base, merge base and tree are in the digested text. The observation
  time is not, so the same subject and material always compile to the same digest.
- **Standalone only.** A delivery subject is refused; delivery review keeps the WorkGraph reviewer pack until #1038.
- **Nothing persisted.** Packs are compiled on demand. The future executor records `Pack.Digest` through the existing
  `AttemptLog.ContextPackDigest`. The caller's context bounds the three or four GitHub reads; they are never made from
  the observation tick.

## Not done

- No consumer: executor, run lease, endpoint, dashboard and publication (#1018, #1038, #1017, #1029, C7).
- Delivery subjects and one shared reviewer pack for both entry points (#1038). The WorkGraph reviewer pack still cuts
  the diff mid-file inside a plain-text fence that a diff line can close (recorded in the ownership map).
- Diff partitioning above GitHub's limits and bounded retrieval of full affected code and tests.
- Nested `AGENTS.md` files; only the root file is read.
- Which rules revision a pull request is judged by when the target moves (owner decision C3). The target base is the
  current default.
- Repository lessons, earlier findings and regression obligations, pending the owner's choice of which knowledge an
  unattended standalone review may include (D1) and the withholding of earlier reviewer judgments until independent
  output is persisted (#1003).
- Pull request title, body, comments, CI and earlier reviews as framed, phase-gated inputs (#1042 for CI).
- Requirement and intent binding (#1013, #1044), memory and external assumptions (#1031, #1032), provider parity,
  digest-preserving projection (#276) and identical-tree reuse (#900).

## Verification

`go test ./cmd/zenchron -run 'TestStandaloneReview' -count=1`:

- `TestStandaloneReviewMaterialReadsThePinnedRepositoryAtExactRevisions`: reads go only to `/repositories/42/`, with
  the diff at merge base...head and the rules at the base.
- `TestStandaloneReviewMaterialTellsAbsentRulesFromAnUnreadableBase`: a 404 is "no rules" only at a readable base.
- `TestStandaloneReviewMaterialFailsClosedOnLargeOrFailedReads`: an oversized diff or a 300-file listing is
  `errReviewDiffTooLarge`; a failed rules read or a missing repository ID is an error.
- `TestStandaloneReviewDigestBindsTheExactSubject`: every subject fact changes the digest; the observation time does not.
- `TestStandaloneReviewFramesRepositoryText`: frame-closing text in the diff and rules stays escaped; the contract is last.
- `TestStandaloneReviewOmitsWholeFilesAndReportsThem`: no file is cut part-way, and omitted files are gaps.
- `TestStandaloneReviewRefusesADiffThatDisagreesWithTheListing`: unlisted, missing, quoted and preamble cases fail; a
  rename whose path contains ` b/` is matched.
- `TestStandaloneReviewReportsCutAbsentRulesAndMissingIntent` and
  `TestStandaloneReviewRefusesDeliveryOrIncompleteSubjects`.
- `TestStandaloneReviewOfALargePullRequestStaysWithinTheMandatoryLimit`: worst-case inputs yield gaps under 160 KiB.
