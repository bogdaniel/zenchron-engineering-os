# Isolated Git worktrees

Every agent run executes in its own Git worktree on its own branch. The worker's run pipeline is the only thing that
creates a worktree: there is no separate request to prepare one, and the dashboard cannot ask for one. The control
plane never sees a local path; it knows a run's branch name, and the Projects page lists a checkout's runs by that
branch.

Earlier versions had a standalone worktree request queue (`/api/v1/worktrees` and
`/api/v1/workers/{id}/worktrees/...`) with its own claim, lease, and cancel. It was removed because a worktree prepared
that way could be used by nothing. A `worktrees.json` file left in a data directory by such a version is no longer
read and can be deleted; no migration runs. A worker built before the removal still polls the removed claim route and
must be upgraded together with the control plane.

## Feature diagram

```mermaid
sequenceDiagram
    participant D as Dashboard (Projects, Agents, Reviews)
    participant C as Go control plane (agent-run store)
    participant W as Local worker (agentRunner)
    participant R as Local Git checkout
    participant T as Run worktree
    participant V as Verification VM (vfkit guest)
    participant K as Worker cleanup command
    D->>C: POST /api/v1/agent-runs (agent, project, prompt or issue)
    C->>C: Persist queued run with branch zenchron/agent-run/<run id>
    W->>C: POST /api/v1/workers/{id}/agent-runs/claim
    C-->>W: Run command: id, project id, branch, base branch, repository, pinned start commit, attempt
    W->>T: Lock <root>/<project id>.lifecycle.lock for setup and owner claim
    W->>R: Move a worktree left at <root or old default root>/<project id>/<run id> to <root>/<run id>
    W->>R: Validate branch; require origin to be the run's repository (every path, including reuse)
    alt Pinned graph base
        W->>R: Verify the pinned commit exists; start the run branch there
    else New run from the product base
        W->>R: ls-remote origin HEAD; fetch origin default (1 min limit)
        W->>R: Equal or behind: start at origin's commit; ahead or diverged: refuse
        W->>R: Start the run branch at the verified commit
    end
    W->>T: Reused worktree: rewrite .git from the checkout's record before any Git reads it
    W->>R: Create or reattach the run branch at <root>/<run id>
    R->>T: Create the branch or checkout retained branch after cleanup
    W->>T: Claim exclusive ownership (<worktree>.owner lock), stop leftovers of an earlier attempt
    W->>T: Verify the locked file is still the owner path; release lifecycle lock
    W->>T: For a pinned run, require HEAD to descend from the pinned commit before reporting it as the base
    W->>R: git worktree lock (run in progress)
    W->>R: Copy only the run and base branches into <root>/<run id>.git (no remote, worktree index)
    W->>R: npm ci --ignore-scripts from the base commit's lockfiles into <root>-npm-caches/<project id>
    W->>T: Run the coding CLI with GIT_DIR=<run id>.git and the offline npm cache, under deny patterns for other runs
    W->>T: Rewrite .git from the checkout's record, then diff and commit in the checkout's worktree
    W->>R: Copy the run and base branches again, with the candidate commit, into <root>/<run id>.git
    alt Repository sets verification_vm (worker.json)
        W->>R: git archive HEAD from the candidate Git directory (export rules and host Git config off)
        W->>T: go mod download from its go.mod/go.sum under the Seatbelt profile, fixed env, GOPROXY=proxy.golang.org only
        W->>T: Write <run id>.tmp/vm/input.tar (manifest + nonce, candidate, Go and npm caches); cp -c root.img to disk.img
        W->>V: vfkit: disk.img rw, input.tar ro, console and results serial ports, no network device
        V->>V: Run each command as uid 1000 in /work/candidate with its own lo (127.0.0.1, ::1)
        V-->>W: results.log lines with nonce, run, commit; power off
        W->>T: Remove <run id>.tmp/vm and <run id>.git
    else Host verification
        W->>T: Run verification with GIT_DIR=<run id>.git (macOS: under a Seatbelt profile); remove <run id>.git
    end
    W->>R: git worktree unlock
    W->>C: PUT /api/v1/workers/{id}/agent-runs/{run id} (result, attempt)
    D->>C: GET /api/v1/agent-runs
    C-->>D: Runs with branch, agent name, status; no local path
    K->>T: Lock the same stable project lifecycle file
    K->>T: Try exclusive .owner lock without waiting
    K->>R: git worktree remove, only when owner and Git locks permit
    K->>T: Remove .owner, .owner.processes, and <run id>.git after removal
    K->>T: Release project lifecycle lock
```

## Behavior

- **Ownership.** One run owns one worktree at `<worktree root>/<run id>` on the branch
  `zenchron/agent-run/<run id>`, which is the only branch the worker accepts for that run. The root defaults to
  `/Library/Caches/zenchron-<uid>/worktrees` on macOS and `/var/tmp/zenchron-<uid>/worktrees` elsewhere, outside
  every home directory (#798); `ZENCHRON_WORKTREES_ROOT` selects another local directory. The worker resolves the
  root, requires it and (for the default) its parent to be owned by the worker's user with mode 0700, and refuses to
  start when the root is inside a home directory, a mounted volume, a served checkout, or a CLI configuration
  directory: the provider sandboxes could not let a run resolve its own path there. The source checkout and its
  branch stay in place.
- **Moving from the old layout.** A run whose worktree is still at `<root>/<project id>/<run id>`, or at
  `<UserCacheDir>/zenchron/worktrees/<project id>/<run id>` from before the default moved, is moved to
  `<root>/<run id>` with `git worktree move` on its next attempt, after processes an earlier attempt left there
  are stopped. Within one filesystem Git moves it. Across filesystems the worker copies it, points Git's registration
  at the copy, and compares HEAD, branch, status, staged and unstaged diffs, and untracked files' content with the
  original before removing the original; on any failure the copy is removed, the registration points at the original
  again, and the attempt fails with the original untouched. `cleanup-worktrees` also cleans the old default root.
- **The agent's Git directory.** The sandboxed agent cannot read the operator's checkout, where a worktree's Git
  metadata lives. Before the provider starts, the worker copies the run branch and the base branch, and nothing
  else, into `<root>/<run id>.git` (`git clone --bare --no-local --single-branch`, base branch fetched, no remote,
  the worktree's index copied) and starts the provider with `GIT_DIR` and `GIT_WORK_TREE` pointing at it, so
  `git status`, `git diff`, and `git log` work in the sandbox. Other runs' branches and commits are not in it.
  The sandbox lets the agent read it, not write it, so the agent cannot commit; the worker commits in the checkout as
  before and removes the copy after the provider stops. A read-only profile (`tests.run` without `code.write`, such
  as a Claude Code or Codex reviewer) gets a sandboxed shell for Git inspection and checks, but its sandbox also
  makes the worktree read-only: it can write only the run's temporary directory (`TMPDIR`, `GOCACHE`), so the
  candidate it reviews is the exact candidate that was produced (`TestLive.*ReadOnlyReviewer`).
- **The worker's Git trusts only the checkout.** The worktree is agent-writable, including its `.git` link. Before
  the worker's Git reads a reused worktree, after the provider stops, right before the commit, and after verification
  (which runs repository code outside the sandbox) before checking, restoring the run branch after, or pushing a
  candidate, the worker rewrites `.git` from the
  checkout's own record (`<common dir>/worktrees/<run id>/gitdir`), removing a directory, symbolic link, or
  `gitdir:` file the agent put there; a worktree the checkout does not record is refused. So filter drivers,
  fsmonitor commands, and hooks the agent configured in a Git directory of its own never run in the worker's Git.
- **Offline npm cache.** When the base commit has `package-lock.json` files (outside `node_modules`), the worker runs
  `npm ci --ignore-scripts` for each, from the base commit's `package.json` and lockfile only, in a scratch directory
  inside the project's cache (not the shared temporary directory), with empty user and global npm configuration and no
  `npm_config_*` variables, into
  `<root>-npm-caches/<project id>`. npm checks every package against the lockfile's integrity hash; a lockfile
  already cached is skipped. A lockfile that cannot be cached refuses the run with the npm error. The provider gets
  `npm_config_cache` pointing at the cache, `npm_config_offline=true`, and no user configuration; the sandbox lets it
  read the cache, not write it, and denies other projects' caches. The cache root and the project's cache must be
  directories owned by the worker's user with mode 0700, not symbolic links; otherwise the run is refused.
- **Temporary directory.** Each attempt gets `<root>/<run id>.tmp`, emptied at the start and removed at the end and by
  cleanup; it is the only place outside the worktree the sandbox lets the run write, and verification commands get it
  as `TMPDIR`, `TMP`, and `TEMP` too. Cleanup also removes sandbox self-test directories a stopped worker left in
  the root: a self-test holds a lock file `<root>/<id>.self-test` beside its directory while it runs, and cleanup
  removes only directories whose lock file it can take. Nothing inside a run's location can mark it as a self-test. No network is opened for the agent. Node.js
  installed inside the home directory (nvm) cannot start in the sandbox; the run then reports that in its events.
- **Verification filesystem.** On macOS the worker runs each verification command as `sandbox-exec -p <profile>`
  (`cmd/zenchron-worker/verification_sandbox.go`). The profile denies reads of confidential roots and other runs'
  locations, allows writes only to the worktree, the run's temporary directory and `/dev`, and denies writes to the
  trusted read paths and the checkout's Git metadata, so verification cannot amend the candidate, write a ref, or plant
  a hook. Verify commands run with `GIT_DIR=<run id>.git` and `GIT_WORK_TREE=<worktree>`: just before verification the
  worker copies the run and base branches, now holding the committed candidate, into the agent Git directory again, and
  removes it afterwards. Git status, log and diff work there; the copy has no remote, no checkout configuration and no
  other objects. For a publication its HEAD is the authorized candidate, even when the branch has moved past it.
  Verification may read it, not write it. The checkout's whole `.git` stays unreadable, and so does its common Git
  directory (found with `git -C <checkout> rev-parse --git-common-dir`) when the checkout is a linked worktree.
  `GIT_CONFIG_GLOBAL=/dev/null`, because the global configuration is in the denied home directory. `GOCACHE` points into the run's temporary directory. The
  only network rules deny connections to the launchd per-session listener sockets
  (`/private/tmp/com.apple.launchd.*/Listeners` and `/private/var/run/com.apple.launchd.*/Listeners`) and to every
  `SSH_AUTH_SOCK` path in the worker's or the run's environment; all other verification networking is unchanged. The
  keychain Mach services (`com.apple.SecurityServer`, `com.apple.securityd*`) are denied. On macOS without
  `sandbox-exec`, or when the profile cannot be built, the run ends as `worker_error` ("The isolated verification
  environment is unavailable or could not be prepared."); verification never runs unconfined there. Outstanding: on
  Linux verification still runs unconfined (#815).
- **Verification in a VM.** A repository whose `worker.json` entry has `verification_vm` (image, `cpus` default 2,
  `memory_mib` default 2048) is verified in a fresh vfkit guest per session instead
  (`cmd/zenchron-worker/verification_vm.go`, [verification-vm.md](../architecture/verification-vm.md)). The guest has
  no network device, only its own IPv4 and IPv6 loopback, so listener tests cannot reach the host, the LAN or another
  run. It boots from an APFS clone of the immutable base image in `<run id>.tmp/vm` and reads a read-only input disk
  holding only the `git archive` of the HEAD of verification's Git copy (the exact candidate: taken from the
  candidate's own Git directory with `export-ignore`/`export-subst` off and no global or system Git config, #972), Go
  modules the worker downloaded from the candidate's committed `go.mod`/`go.sum`, and the project's npm cache. The
  download runs under
  the Seatbelt verification profile with a fixed environment: the public proxy and checksum database only, no VCS, no
  credentials or worker Go settings. The input is capped at 1 GiB, and the timeout covers the whole session including
  this packing. A rejected input fails the candidate: a malformed `go.mod`, a local `replace`, a bogus `go` version, a module the proxy refuses, or an over-cap input. Only a timeout, a download that cannot start, or the worker's own probe failing to reach the proxy or checksum database is a worker error; the download's output (which the proxy fills with the origin's errors) never decides it. A candidate needing a newer Go than the image's or the worker's is reported unavailable, and so is one whose root `package.json` `engines.node` range, evaluated with npm's semantics (Masterminds/semver, #870), excludes the Node the image records in `node-version` (images from version 4). An absent or empty range, an unparseable `package.json` or range, or an image without `node-version` leaves the requirement unknown; it is never counted as satisfied, and the guest's npm reports a real mismatch as before. Commands run as an
  unprivileged user with no Git metadata. Results come back on a serial port the candidate cannot open and must carry
  the session's nonce, run and commit. vfkit runs under the attempt's owner, so cancellation, the guard and the next
  attempt's takeover stop it; the run directory is removed afterwards. No vfkit, no image, or a host that is not Apple
  silicon macOS ends the run as `worker_error`; it never falls back to host verification.
- **Creation.** `prepareWorktree` is called only from the run pipeline. It validates the run branch and base branch
  with `git check-ref-format`, then runs `git worktree add`. A worktree that already exists on the run branch is
  reused, so a follow-up attempt (retry, or request-changes) continues in the same checkout. If cleanup removed the
  checkout, the worker reattaches the retained run branch; a destination on another branch is refused.
- **Verified base.** Before creating a new run branch from the product's base branch, the worker reads origin's
  default branch (`git ls-remote --symref origin HEAD`), fetches it into `refs/remotes/origin/<default>`, and
  requires the local base commit to equal it or to be strictly behind it. Behind is the state a merged pull request
  leaves (#722): the run starts from origin's verified commit, and the local branch and working tree are not touched.
  Ahead and diverged refuse, naming both commits, as does a lookup or fetch that fails or exceeds one minute: an
  unverified base never proceeds. The new run branch starts from the verified commit, not the branch name; plan
  approval's source check and the run's reported `base_commit` name the same commit. Local branches are never moved.
  The heartbeat's project `head` follows the same rule: a checkout strictly behind its fetched `origin/<branch>`
  reports origin's commit, so a plan proposed after a merge records the commit runs will build from. Origin is
  fetched by runs and source checks. After a merge, the first approval's source check therefore fetches the new
  commit and refuses the stale plan, and proposing again records the new head. Checkout deletion confirms against the
  same head: a behind checkout holds no local-only commits, and a fetch between confirmation and deletion changes the
  head, so the deletion is refused.
  A run whose command names a GitHub repository fails closed when `origin` is missing or is another
  repository; a checkout without `origin` that no repository requires is not checked. A run that starts from
  another run's branch inherits that parent's base without rechecking it.
- **Pinned graph base.** A WorkGraph records the verified base its first successful root run started from
  (`base_commit`). Every later run on the graph's base branch, including integration, receives that commit as
  `start_commit` and starts from exactly it, without re-comparing with origin, even if origin has advanced since.
  The worker refuses when the pinned commit is missing from the checkout. A root run that reports a different base
  (origin moved between two parallel root runs) fails its unit with the pinned and reported commits; retrying that
  unit starts over from the pinned base instead of continuing the rejected branch. Every run tied to a GitHub
  repository, including a reused worktree or retained run branch, first requires origin to be that repository, and a
  pinned run must still descend from the pinned commit before it reports that commit as its base.
- **Leases and fencing.** There is one implementation, the agent-run store: claim, three-minute lease renewed by
  progress reports, attempt number echoed by the result, expiry, attempt limit, and cancellation. See
  [Agent run queue](agent-run-queue.md).
- **Exclusive use.** Before any process starts, the attempt takes an advisory lock beside the worktree and stops
  processes an earlier attempt left behind; if something still holds the lock, the attempt fails instead of running
  next to it.
- **Lifecycle coordination.** Setup and cleanup share `<worktree root>/<project id>.lifecycle.lock`. The worker holds
  it from before worktree preparation until it has acquired the owner lock and confirmed that the open file still
  matches `<worktree>.owner`. Cleanup holds it through worktree and sidecar removal. This stable file is kept apart
  from the ownership files so deleting `.owner` cannot split ownership across two file inodes.
- **Locking.** While an attempt executes, the worktree is locked with `git worktree lock`. A worker that crashes
  leaves the lock in place.
- **Cleanup.** `zenchron-worker cleanup-worktrees` lists each served checkout's worktrees in the root
  (`git worktree list`), and first takes each worktree's `.owner` lock without waiting, so a
  live attempt keeps its worktree and ownership files. It serializes with setup using the stable project lifecycle
  lock. Git then decides whether the unlocked worktree is clean and removable; locked or modified worktrees and
  their ownership files stay. After successful removal, cleanup removes `.owner`, `.owner.processes`, and the agent's
  Git directory, and reports
  sidecar-removal errors. Errors from later projects are joined with earlier cleanup errors. Run branches and their
  commits are never removed.
- **Dashboard.** Projects shows, for the selected checkout, the branches of its agent runs with the agent name and
  run status, read from `GET /api/v1/agent-runs`. It has no control that creates a worktree. With an access policy,
  runs are visible only for repositories the user is granted.

## Verification

- `go test ./cmd/zenchron-worker -run 'TestPrepareWorktree' -count=1` covers real Git worktree creation, reuse on a
  repeated call and after cleanup, invalid-branch rejection, and the source checkout staying on its branch.
- `go test ./cmd/zenchron-worker -run 'TestPrepareWorktreeRequiresTheBaseToEqualOrigin|TestRunOnABehindBase' -count=1`
  covers a behind checkout starting from, and reporting, origin's commit without moving or touching it, and the
  ahead refusal; `TestProjectHeadFollowsOriginWhenTheCheckoutIsOnlyBehind` covers the reported head.
- `go test ./cmd/zenchron-worker -run 'TestCleanup|TestPrepareWorktree|TestStaleLease' -count=1` covers lifecycle
  coordination, stale owner descriptors, cleanup refusing live/Git-locked/modified worktrees, sidecar removal and
  error aggregation, and worktree reuse after cleanup.
- `go test ./cmd/zenchron -run 'TestRunLeaseRecoversAfterRestartAndFailsWhenAttemptsAreUsedUp|TestStaleAttemptCannotFinishOrReportAfterRunIsReclaimed|TestPersistentMuxRestoresObjectivesAndWorkflows' -count=1`
  covers the single lease implementation (restart recovery, stale-attempt rejection, attempt limit) and that a
  leftover `worktrees.json` is ignored and the removed route answers 404.
- `go test ./cmd/zenchron-worker -run 'TestAgentGitDirectory|TestWorkerGitDoesNotRunConfigurationTheAgentPlanted|TestRestoreWorktreeGitLink|TestRunCommitsThroughTheCheckoutAfterTheAgentRedirectedItsGitLink|TestLegacyWorktree|TestOfflineNpm|TestNpmEnvironments|TestRunRootMust' -count=1`
  covers the agent's Git directory holding only the named branches, the worker's Git ignoring a `.git` the agent
  replaced with a directory, symbolic link, or `gitdir:` file (filter, fsmonitor, and hook never run; the commit lands
  on the run branch in the checkout), the same after a worker restart, the move from the old layout, the npm cache
  prepared from the base commit only without registry settings, and the root placement rules. Sandbox isolation is
  verified in [Worker enrollment and project access](worker-enrollment-and-project-access.md).
- `go test ./cmd/zenchron-worker -run 'TestVerificationProfile|TestIsolatedVerification|TestVerificationCannotModifyTrustedGitMetadata|TestPublishOnlyRunPushesAuthorizedCandidateWhenWorktreeHeadMoves' -count=1`
  covers the verification profile (its only network rules deny connecting to the launchd listener sockets
  `/private/tmp/com.apple.launchd.*/Listeners` and `/private/var/run/com.apple.launchd.*/Listeners` and to every
  `SSH_AUTH_SOCK` path), confidential and other-run files refused under real Seatbelt,
  a verify command's `commit --amend`, ref write, and hook write denied with the checkout's Git metadata byte-for-byte
  unchanged (on Linux the test records that verification is not yet confined), and publication pushing exactly the
  authorized candidate after the harness moves the worktree HEAD during verification.
- `go test ./cmd/zenchron-worker -run 'TestVerificationCanRunGitInItsWorktree|TestVerificationCannotModifyTrustedGitMetadata' -count=1`
  runs `git status`, `log` and `diff` as verify commands against the committed candidate, then checks, with Git
  working, that commit, ref and direct writes to the agent Git copy and to the checkout's `.git` are refused, and that
  the checkout's `config` and a commit held only by the checkout (`git cat-file`) cannot be read.
- `go test ./cmd/zenchron-worker -run 'TestPublishVerificationSeesTheAuthorizedCandidateAsHead|TestVerificationCannotReadALinkedWorktreeCheckoutsGitDirectory' -count=1`
  covers `git rev-parse HEAD` in publication verification equalling the candidate after the branch moved past it, and
  a linked-worktree checkout's common Git directory refused to verification while Git still works.
- `go test ./cmd/zenchron-worker -run 'TestVerificationOnMacOS|TestIsolatedVerificationCannot' -count=1` covers macOS
  without `sandbox-exec` reported unavailable, real Unix listeners at an `SSH_AUTH_SOCK` path and at a
  launchd-style `Listeners` path refused from verification but reachable outside it, and a keychain lookup for a
  nonexistent item refused by the sandbox. `security` exits 44 in both cases; only the sandboxed run prints
  "One or more parameters passed to a function were not valid", which is how the test tells them apart.
- `ZENCHRON_TEST_VERIFICATION_IMAGE=<image> ZENCHRON_TEST_SHOP_REPOSITORY=<zenchron-test checkout> go test ./cmd/zenchron-worker -run 'TestVerificationVM|TestVerifyCandidateUsesTheVM|TestVMModule|TestVMInput|TestCheckGoMod' -count=1`
  boots real guests: own IPv4/IPv6 listeners, host 127.0.0.1, ::1 and LAN listeners never reached, two concurrent
  guests on one port isolated, no external network, no host credentials, sockets or shares, the trusted `.git`
  unchanged, the exact committed candidate, cancellation, timeout, output and disk bounds, takeover of an orphaned
  guest, offline Go modules (proxy only, host settings and credentials ignored, bounded by the session timeout) and the unmodified `TestShopperJourney`. Without the variables only the configuration,
  device-list, availability and result-binding unit tests run.
- `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep "agent run branches"` checks the Projects list at
  1672×941 and 390×844: empty, populated (four rows shown, other checkouts' runs excluded), and failed-to-load states,
  without horizontal page scroll.
- `cd dashboard && npm run test:e2e -- e2e/z_agents.spec.ts --grep "worker events as evidence"` runs a real worker
  run and finds its branch in the Projects list.
