# Canonical verification: owner actions (milestone #815)

Everything below needs a signed-in owner session on the canonical install (http://127.0.0.1:8080). Nothing here asks
for credentials to be shared. One sign-in, one objective, one approval covers the whole check.

## Why

#810 (dedicated per-run execution locations) is merged and the canonical install runs it (revision 698257a1 or
later). The nine live confinement tests pass on this machine against main with the installed Codex CLI and Claude Code
(see #798). What is not yet recorded is a run dispatched by the canonical control plane itself.

## Actions (about 5 minutes, one approval)

1. Open http://127.0.0.1:8080 and sign in with GitHub.
2. **Agents**: make sure two active profiles exist, or create them:
   - a Codex CLI producer with tools `code.search, code.write, git.read, git.diff, tests.run`;
   - a Claude Code reviewer with tools `code.search, git.read, git.diff, tests.run` (no `code.write`).
3. **Objectives → New objective** in the `zenchron-test` repository (the dogfood repository, so nothing lands in this
   repository). Title: `Canonical confined run verification`.
4. Propose the operator plan below (Plan tab → paste JSON), replacing the two profile ID placeholders, then press
   **Approve plan and start**. Publication stays behind its own authorization: the integrated candidate is not
   published unless you authorize it.
5. When the graph shows completed (or failed), send me nothing: the session verifies from local state files
   (`agent-runs.json` run attempts, termination reasons, sandbox events) and reports on #815 and #798. If it fails,
   the failure reason is in the run record and is reported as found.

```json
{
  "summary": "Canonical verification of confined providers (#815, #798): one Codex producer and Claude reviewers run Git, Go and npm checks in their run locations.",
  "max_parallel": 1,
  "units": [
    {
      "key": "verify-codex",
      "kind": "produce",
      "title": "Confined Codex run with repository checks",
      "instructions": "In a new file docs/verification/canonical-2026-12-09.md write one line: \"Canonical confined run verified.\" Before finishing run: git status, git diff --stat, and the repository verification commands available to you. Report the commands you ran and their results in your handoff.",
      "acceptance": [
        "the file exists with the line",
        "git status and git diff ran inside the run location",
        "the repository checks were run and reported"
      ],
      "depends_on": [],
      "capabilities": [
        "code.write",
        "tests.run"
      ],
      "owns": [
        "docs/verification/"
      ],
      "agent_id": "<CODEX PRODUCER PROFILE ID>"
    },
    {
      "key": "review-codex",
      "kind": "review",
      "title": "Confined Claude Code review",
      "instructions": "Review the candidate. Run git status, git diff and git log in your run location and report their output in your verdict.",
      "acceptance": [
        "the reviewer ran git status, git diff and git log in its run location"
      ],
      "depends_on": [
        "verify-codex"
      ],
      "capabilities": [
        "git.diff"
      ],
      "agent_id": "<CLAUDE REVIEWER PROFILE ID>"
    },
    {
      "key": "integrate",
      "kind": "integrate",
      "title": "Integrate",
      "instructions": "",
      "acceptance": [],
      "depends_on": [
        "review-codex"
      ],
      "capabilities": []
    },
    {
      "key": "review-integrate",
      "kind": "review",
      "title": "Review the integrated candidate",
      "instructions": "Review the integrated candidate; run git status and git log.",
      "acceptance": [
        "the integrated candidate is correct"
      ],
      "depends_on": [
        "integrate"
      ],
      "capabilities": [
        "git.diff"
      ],
      "agent_id": "<CLAUDE REVIEWER PROFILE ID>"
    }
  ]
}
```

## What this proves when it completes

- Codex ran `git status`, `git diff` and the repository checks inside its `/Library/Caches/zenchron-501` run
  location under the canonical worker's confinement.
- Claude Code reviewers ran Git in their own run locations, read-only.
- Readiness self-tests passed before dispatch (otherwise approval is refused with the provider's reason).

Linux and Windows remain unverified; macOS on this machine is the acceptance environment.
