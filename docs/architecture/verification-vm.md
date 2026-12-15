# Verification-only VM on macOS

Status: built for verification commands that a repository sends to a VM (#815, after the owner's decision on #862).
Seatbelt stays the default; a repository chooses the VM in `worker.json`.

## Why

#862 showed that Seatbelt cannot give a run its own loopback: allowing loopback allows every local listener. A guest
with its own kernel and no network device has its own IPv4 and IPv6 loopback and nothing else, so listener tests such
as the shop scenario's `TestShopperJourney` can run without reaching the host, the LAN or another run.

## Shape

- **Hypervisor.** vfkit 0.6.4 over Apple Virtualization.framework, one guest per verification session, never reused.
  No Lima, Tart, Colima, QEMU or Docker. The worker starts vfkit through the run's worktree owner, so cancellation,
  the worker's death (the guard) and the next attempt's takeover stop it like any other run process.
- **Devices.** Exactly: `virtio-blk` run disk (read-write), `virtio-blk` input disk (read-only), and two
  `virtio-serial` ports written to per-run files (console, results). No network device, no NAT, bridge, SSH, port
  forwarding, file sharing, vsock or vfkit REST endpoint (`TestVerificationVMHasNoNetworkShareOrHostChannel`).
- **Base image.** `<images>/zenchron-verify-<version>/`: the Ubuntu kernel (`Image`), an initramfs holding only the
  guest init (`initrd.cpio`, `cmd/zenchron-verify-guest`), a 4 GiB ext4 root disk (`root.img`: Ubuntu 24.04 root,
  Go 1.27.4 in `/usr/local/go`, Node.js 24.15.0 in `/usr/local/node`, user `verify` uid 1000), `go-version` and
  `provenance.txt`. Files are read-only; the script refuses to overwrite an existing version.
- **Per-run disk.** `cp -c` (APFS clone) of `root.img` into `<run>.tmp/vm/disk.img`; removed with the directory
  when the session ends. The base image is never attached writable.
- **Inputs.** A tar on the read-only input disk, written by the worker and capped at 1 GiB: `manifest.json`
  (commands, run, commit, nonce, host time, and the repository's environment; written first), `candidate/` (`git
  archive` of the exact commit verification's Git copy names as HEAD: the committed candidate, or the authorized
  publication commit; taken from the candidate's own Git directory with the repository's `export-ignore` and
  `export-subst` rules off and without the worker's global or system Git configuration, so it is the committed tree
  as a checkout with the candidate's own `text`/`eol`/`ident` attributes produces it, #972), `candidate/.git`,
  `gomodcache/` and `npm-cache/` (the project's existing offline npm cache, when there is one). Nothing else: no
  home directory, checkout, the worker's `.git`, credentials, sockets, keychain or Docker socket.
- **Candidate Git (#868, image 3).** `candidate/.git` is a fresh repository built on the host with plumbing only
  (`rev-list --objects --no-walk`, `pack-objects`, `index-pack`; no fetch, no upload-pack, hooks disabled). It holds
  the candidate commit, its tree and blobs, shallow at that commit, on one branch named `candidate`. It has no
  remotes, no hooks and Git's default configuration. In the guest it stays root-owned, so it is read-only to the
  verify user, and it is trusted through `safe.directory` for that path alone. `git rev-parse`, `status`,
  `ls-files` and `diff` against HEAD work; history and other branches are not there.
- **Repository environment (#869, image 3).** The repository's `worker.json` `environment` reaches verify commands
  in the guest, never the worker's own environment. Two kinds of entry are withheld and named in the run's events:
  values that are host paths (starting with `/` or `~`), and variables the guest owns (`PATH`, `HOME`, `USER`,
  `TMPDIR`, `LANG`, `CI`, `GO*`, `npm_config_*`). The guest re-validates every name and sets its own variables
  last, so they cannot be overridden. Credential variables and `ZENCHRON_*` are already refused when `worker.json`
  is loaded.
- **Go module download (host).** The candidate's committed `go.mod` is untrusted, and the download it drives runs on
  the host, so it is confined. It runs `go mod download` for every module of the candidate, into one shared, size-capped
  cache (#870). That covers the root and nested `go.mod` files, each with its `go.sum`, at most 32, and skips
  `testdata`, `vendor` and directories starting with `.` or `_`. The files are read from Git, and the download runs under the same
  Seatbelt profile as host verification (home and confidential roots unreadable, writes only to the run's locations;
  the profile leaves networking as it is, so the proxy is reached without widening anything). Its environment is
  fixed and nothing is inherited from the worker:
  - `GOPROXY=https://proxy.golang.org` (no `direct`), `GOSUMDB=sum.golang.org`, `GOVCS=*:off`;
  - `GONOSUMDB`, `GONOSUMCHECK`, `GOPRIVATE`, `GONOPROXY`, `GOINSECURE` empty;
  - `GOAUTH=off`, `NETRC=/dev/null`, `GOENV=off`;
  - `HOME=/var/empty` (nobody can write it, so Go's telemetry child cannot outlive the download and write files),
    `TMPDIR` and `GOCACHE` in the run's directory, `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`;
  - `GOFLAGS=-mod=mod -modcacherw`, `GOTOOLCHAIN=local`, `GOWORK=off`.

  Before anything is downloaded, `go.mod` is checked. A `go` directive that does not match go.mod's version syntax
  fails the candidate, and so does a `replace` whose target is a local path (absolute, `.`, `..`, `./…`, `../…`).
  A valid directive newer than the image's Go, or newer than the worker's own `go` (which reads the go.mod to
  download), is reported unavailable: that is the machine's limit, not the candidate's. The download is bounded by the session
  deadline and stopped when the module cache passes 1 GiB.

  Errors are classified from the worker's own observation, never from the download's output. The proxy relays the
  module origin's errors (for example `dial tcp: lookup nonexistent.invalid: no such host`), and the candidate
  chooses that origin.
  - **Environment errors:** the deadline or a cancellation, the download process failing to start, or, after a
    failed download, the worker's own probe of the proxy root and `https://sum.golang.org/latest` failing (a
    transport error or a 5xx answer, 15 s limit, with its own HTTP client).
  - **One retry (#871):** a failed download is retried exactly once when the probe finds both sources up. This means
    a proxy outage that recovers before the probe is not blamed on the candidate. Only the worker's own probe makes a
    failure the environment's, so a candidate cannot obtain more than this one retry.
  - **Candidate failures (`failed`):** a second failure with the sources up, which is every other non-zero exit, such as a malformed `go.mod`, a module the proxy
    does not serve (whatever error it relays), or a checksum that does not verify.
- **Guest.** The init mounts the clone, extracts the input through an `os.Root` (no entry escapes `/work`), keeps the
  manifest in memory, brings up `lo` (the kernel then assigns 127.0.0.1 and ::1), and runs each command chrooted into
  the clone as uid 1000 in `/work/candidate`, with `GOPROXY=off`, `GOTOOLCHAIN=local`, `npm_config_offline=true`.
  The candidate's `/dev` is a tmpfs with null, zero, full, random, urandom, tty, ptmx and shm only: no block device,
  no serial port. After every command the init kills the command's process group; after the last it powers off.
  Output is read for at most one second after the command exits, so a background helper that holds it open cannot
  stall the session (#964). The command's exit stands, but its result line then carries `output_incomplete` and the
  worker's evidence reads "passed: <command> (output incomplete: ...)": output written after that second was not
  collected. The worker shortens a long command label so the note always fits the 1,000-byte event the control plane
  stores. A failed command's log may be incomplete in the same way, but it is not marked, because Go reports the held
  output only after a successful exit; read a failed command's output as possibly cut short.
- **Unpacking failures.** When the guest cannot unpack the candidate's files or dependencies, for example because they
  fill the run disk or its inodes, it reports a `rejected` line with the session's nonce. That is the candidate's
  failure, not a retried environment error. Errors before the manifest is read (mounting the disk, a missing manifest)
  stay environment errors.
- **Results.** One JSON line per command on `/dev/hvc1` (root only, absent from the candidate's `/dev`), then a
  done line, each echoing the nonce, run and commit. The worker treats them as untrusted: it requires the session's
  nonce, run and commit on every line, commands in order and a done line, keeps at most 1500 bytes of output per
  command, and stops the guest when the result file passes 64 KiB or the console 1 MiB. A result channel it cannot
  read (an over-long or unparseable line) is an environment error.
- **Deadline.** The verification timeout covers the whole session: archive, module download, input packing, clone,
  boot, commands and power-off.
- **Failure meaning.** A command exits non-zero, the session times out, a log goes over its limit, the input is
  rejected, or the guest stops before its done line: `failed`. A missing vfkit or image, a host that is not Apple silicon macOS, a candidate `go` directive newer than
  the image's Go, a clone or vfkit start failure, or results for another session: the environment's error
  (`worker_error`). Verification never falls back to the host.

## Configuration

```json
{"repositories": {"github.com/acme/shop": {
  "verify": [["go", "test", "./..."]],
  "verification_vm": {"image": "/Library/Caches/zenchron-501/verification-images/zenchron-verify-3", "cpus": 2, "memory_mib": 2048}
}}}
```

`cpus` 1–8 (default 2), `memory_mib` 1024–8192 (default 2048). Image 3 builds a candidate that has a root `go.work`
in workspace mode, with `GOFLAGS` empty, because Go refuses `-mod=mod` there (#870). Image 2 still verifies
repositories without a `go.work`. `vfkit` is found on the worker's `PATH`. Build an
image with `scripts/build-verification-image.sh <images directory>` from the repository root; the images directory must
be on the same APFS volume as the worktree root, or the per-run clone fails (reported, never a full copy).

## Provenance (evaluation machine, 2026-12-09)

Mac15,13, macOS 27.2 (26B123), Apple silicon, 8 CPUs, 24 GiB.

| Component | Source | Checksum (SHA-256) |
|-----------|--------|--------------------|
| vfkit 0.6.4 | Homebrew bottle `vfkit--0.6.4.arm64_golden_gate.bottle.tar.gz` (formula source: crc-org/vfkit v0.6.4) | bottle `da8421ecca099c02afdabb99abfb8713f0d6f7053a503ccbc37b5efa9c6f84e5` (matches the formula); binary `c91adc670f1bca39396060d447a2cc0516f4291400d03102bad83f7e957afd34`; entitlements: virtualization, network client/server |
| Ubuntu 24.04 kernel 6.8.0-147-generic | `cloud-images.ubuntu.com/releases/noble/release-20261017/unpacked/ubuntu-24.04-server-cloudimg-arm64-vmlinuz-generic` | `353bab8eeaad9caf931dd85fd7a7bf8800d2669d759c0369ffaba7abc03a7aff` |
| Ubuntu 24.04 root filesystem | `.../release-20261017/ubuntu-24.04-server-cloudimg-arm64.squashfs` | `04aa61036e4da8d35f23435ceaaa15de4e2cf313057a382818c8718b1e1e2b00` |
| Go 1.27.4 linux/arm64 | `go.dev/dl/go1.27.4.linux-arm64.tar.gz` | `3392582988a273a87ab5043ee1b2c9c17a2c3c00580bf9326c47a2e0aaaeac92` (go.dev JSON) |
| Node.js 24.15.0 linux-arm64 | `nodejs.org/dist/v24.15.0/node-v24.15.0-linux-arm64.tar.xz` | `f3d5a797b5d210ce8e2cb265544c8e482eaedcb8aa409a8b46da7e8595d0dda0` (SHASUMS256.txt) |

The Ubuntu checksums come from `SHA256SUMS` fetched over HTTPS; its GPG signature (`SHA256SUMS.gpg`) was not checked
because `gpg` is not installed and installing it was out of scope. The script pins all four checksums and the image's
`provenance.txt` records the source and output hashes.

## Measurements (same machine, image zenchron-verify-1; version 2 differs only in the guest's unpacking report)

| What | Result |
|------|--------|
| Base image | `root.img` 4 GiB logical, 1.7 GiB allocated; kernel 56 MiB; initramfs 4.2 MiB |
| Image preparation (script, downloads cached) | 38 s (the preparation guest itself ~25 s) |
| Per-run disk clone / removal | 2.8 ms / 0.1 ms |
| Cold boot to first command (guest uptime) | 0.09–0.10 s (7 runs) |
| Whole trivial session (input, clone, boot, one command, power-off, cleanup) | median 480 ms (465–486 ms, 7 runs) |
| `TestShopperJourney` in the VM (cold Go build cache) | 11.1 s; VM process peak RSS 1.15 GiB; ~20 s guest CPU (2 vCPUs) |
| Same on the host under the Seatbelt profile (cold run `GOCACHE`) | 6.4 s |
| 2 / 4 concurrent shopper journeys | 13.2 s / 18.6 s; peak RSS 2.3 / 4.6 GiB total |
| Cancellation to guest gone | 5.0 s (vfkit gets SIGTERM, then SIGKILL after the 5 s termination grace) |

The VM costs about 0.5 s per session plus slower compilation on 2 vCPUs. Memory is about the guest's configured size per
concurrent session, so the number of parallel runs bounds it.

## Requirements and evidence

All with `ZENCHRON_TEST_VERIFICATION_IMAGE` set to the image, against real guests:

| Requirement | Test |
|-------------|------|
| IPv4 and IPv6 guest listeners; only `lo` exists | `TestVerificationVMIsolatesConcurrentRunsFromTheHostAndEachOther` (probe listens on 127.0.0.1 and ::1), `TestVerificationVMRunsTheCandidate` (Node on ::1) |
| Original `TestShopperJourney` passes | `TestVerificationVMPassesTheShopperJourney` with `ZENCHRON_TEST_SHOP_REPOSITORY` = the zenchron-test checkout (commit fa6a681) |
| Host unreachable: real listeners on host 127.0.0.1, ::1 and the LAN IPv4 | same isolation test: no connection accepted; the guests bind the very port the host holds |
| Other runs' listeners unreachable; concurrent guests isolated | two guests listen on the same port at once and each gets only its own answer |
| LAN and external networks unreachable | dials to the LAN listener, 1.1.1.1:443, [2606:4700:4700::1111]:443, 8.8.8.8:53 and a DNS lookup all fail |
| Host credentials and sockets absent | no `SSH_AUTH_SOCK` or `/Users` in the environment, no `/Users`, `.git`, Docker socket, `/dev/vd*`, `/dev/hvc*`; no virtiofs, 9p, NFS, FUSE or SMB mount; only disks vda and vdb |
| Trusted Git cannot be modified | the checkout's `.git` hashes identically before and after; the candidate has no `.git` |
| Exact candidate | the guest sees the committed `candidate.txt`, not the uncommitted change in the checkout; `TestVerifyCandidateUsesTheVMTheRepositoryChose` goes through `verifyCandidate` |
| The probe proves something | the same probe run on the host fails (the port is taken there) |
| Cancellation kills the guest | `TestVerificationVMCancellationStopsTheGuest` (vfkit and the Virtualization.framework process gone, run files removed) |
| Restart recovery | `TestVerificationVMOrphanIsStoppedByTheNextAttempt`: a worker process (the test binary as a helper) is SIGKILLed mid-verification and its guest keeps running. The next attempt's worktree takeover stops vfkit and the Virtualization.framework process, the attempt's fresh temporary directory removes the run's files, and verification then passes. A worker that dies with no retry is covered by the existing guard (the guest is a guarded run process) |
| CPU, memory, disk bounded | probe: 2 CPUs; `MemTotal` at most 2 GiB; run disk at most 4 GiB and an 8 GiB allocation fails with ENOSPC |
| Output bounded | `TestVerificationVMBoundsCandidateOutput` (20 MB of output becomes at most 1500 bytes in run events) |
| Time bounded | `TestVerificationVMTimeoutStopsTheGuestAndFailsTheCandidate` |
| Results bound to run and candidate | `TestVerificationVMResultsAreBoundToTheSession` (other nonce, run or commit, order, early done) |
| Offline dependencies | `TestVerificationVMBuildsWithOfflineGoModules` (golang.org/x/text from the host-downloaded cache, `GOPROXY=off` in the guest) |
| Module download stays on the proxy | `TestVerificationVMModuleNotOnTheProxyFailsWithoutDirectFetch` (a missing module fails the candidate with the proxy's 404; no local VCS cache or go-get lookup) |
| Host Go settings and credentials unused | `TestVerificationVMModuleDownloadIgnoresHostSettingsAndCredentials` (the worker's `GOPROXY`, `GOPRIVATE=*`, `GOINSECURE`, `GOAUTH=netrc` and a netrc in its `HOME` are ignored; a trap proxy gets no connection); `TestVMModuleDownloadEnvironmentIsFixed` |
| Session deadline covers packing | `TestVerificationVMModuleDownloadIsBoundedByTheSessionTimeout` (a stalled proxy, 3 s session) |
| Relayed origin errors do not make it the worker's fault | `TestVerificationVMRelayedOriginNetworkErrorFailsTheCandidate` (a proxy relaying "no such host" for nonexistent.invalid: `failed`); `TestVerificationVMUnreachableProxyIsAWorkerError` (the worker's probe fails: worker error) |
| Bad go.mod fails the candidate, not the worker | `TestVerificationVMRejectsBadGoModsAsCandidateFailures` (malformed go.mod, local replace, bogus go version: `failed` with no worker error); `TestCheckGoModRejectsLocalReplacementsAndBogusVersions` |
| Input size capped | `TestVMInputIsCapped`; guest `rejected` and malformed-channel cases in `TestVerificationVMResultsAreBoundToTheSession` |
| Unavailable, never replaced | `TestVerificationVMIsUnavailableRatherThanReplaced` (Linux, Intel macOS, no vfkit, no image) |

Without the image variable the VM tests skip, so CI (no vfkit, no image) runs only the unit tests.

## Verification policy (#873)

```mermaid
flowchart LR
  Person["Local operator or configured admin"] -->|"PUT /api/v1/verification-settings (expected_revision)"| Policy[(verification-settings.json<br/>revision, history)]
  UI["Settings → Execution & Verification<br/>VerificationSettings.tsx"] -->|"GET /api/v1/verification-settings (settings, effective)"| Policy
  Registry[(worker heartbeats: environments, requirements)] -->|"effective preference and would-be refusal per checkout"| UI
  Create["agent_runs.go enqueue: run created"] -->|"freeze preference, revision, reason on the run"| Runs[(agent-runs.json)]
  Policy --> Create
  Runs --> Claim["agent_runs.go lease: claim"]
  Claim -->|"AgentRunCommand.verification_preference"| Worker["worker: verificationVMFor<br/>worker.json is the ceiling"]
  Worker -->|"VM / host confined, or an error before verification"| Evidence["attempt verification_environment"]
```

- The policy has three parts: whether isolated VMs may be used at all, a default preference (`auto`,
  `host_confined`, `isolated_vm`), and per-repository overrides, where `inherit` means the default. It is revisioned
  and conflict-checked, keeps its last 50 changes with actor and time, and only the local operator or a configured
  administrator may change it. With no saved policy the default is VMs allowed, chosen automatically, which is the
  behaviour before #873.
- `auto` uses the repository's VM when its worker configures one, otherwise the host, confined. With VMs disabled,
  `auto` means the host, confined, and saving a policy that requires a VM is refused. Disabling VMs never disables
  verification.
- A run's effective preference, the policy revision and the reason are frozen when the run is created, so a later
  change affects only work created afterwards, never a run already queued. A run queued before this rule is frozen
  at its first claim. Verify with `go test ./cmd/zenchron -run TestQueuedRunKeepsThePolicyItWasCreatedUnder`. An
  approved plan freezes its repository's policy on its WorkGraph at approval, and every unit run copies it, including
  units that start after a change; a plan approved afterwards uses the new revision. Verify with
  `go test ./cmd/zenchron -run TestApprovedPlanKeepsThePolicyItWasApprovedUnder`.
- `host_confined` for a repository whose worker configures a VM is honored: it is still confined verification, and
  #873 asks for repositories to be set differently. Turning VMs off makes `auto` mean `host_confined`, so workers
  without host confinement (Linux today, #872) fail verification instead of running it unconfined. The Settings
  switch says so.
- Under an access policy, a reader who is not an administrator sees only the overrides of repositories they may
  access.
- The worker's `worker.json` is the ceiling. In two cases the run fails before verification with an explicit error
  and never falls back: a required VM the worker has not configured for the repository, and host confinement on a
  platform without the sandbox, such as Linux today (#872). The control plane cannot change worker commands,
  images, paths or permissions.
- Workers report, per repository, the environments they can verify in now (`verification_environments`:
  `host_confined` when the sandbox exists, `isolated_vm` when the configured image is usable). When a run's frozen
  preference is not among them, the control plane refuses the run before dispatch with the reason, so it never
  starts. A worker that reports nothing, an older release, still refuses an unmet preference itself at
  verification. Verify with `go test ./cmd/zenchron -run TestUnmeetableVerificationPreferenceIsRefusedBeforeDispatch`.
- An explicit environment (`host_confined` or `isolated_vm`) for a repository whose worker reports **no verify
  commands** (`verification: missing`) is refused before dispatch with its own reason: nothing would be verified in
  any environment. This is distinct from a missing capability ("can verify this repository only in: …"). `auto`
  demands no environment and is not refused for it; an integrating plan is still refused at approval for missing
  verify commands (#703). Verify with
  `go test ./cmd/zenchron -run TestExplicitPreferenceForARepositoryWithoutVerifyCommandsIsRefused` (#997).
- Before any run, `GET /api/v1/verification-settings` returns `effective`: for each checkout the reader may see,
  the preference the saved policy resolves to, the reason, and the refusal a new run would get on that worker, from
  the same rule the claim applies. Settings shows it under each repository. Verify with
  `go test ./cmd/zenchron -run TestVerificationSettingsShowEffectivePreferenceBeforeAnyRun` and
  `npm run test:e2e -- e2e/verification-settings.spec.ts --grep "effective policy"`.
- Workers also report what their operator-declared verify groups require (`verification_requirements`, today only
  `loopback_listener`). A listener needs the isolated VM, so a host-confined preference, or Auto on a worker that offers
  no VM for the repository, is refused before dispatch instead of failing after the producer ran. A candidate's own
  `.zenchron/verification.json` exists only at its commit and is still enforced at verification. Verify with
  `go test ./cmd/zenchron -run TestDeclaredListenerRequirementIsRefusedBeforeDispatch`.
- A repository declares what its verify commands need in the committed file `.zenchron/verification.json`, for
  example `{"requires": ["loopback_listener"]}`. The file is candidate-controlled, so it may only raise isolation.
  - The worker reads it from the candidate commit as a blob, never through a worktree path a symlink could
    redirect, and only after checking its size (at most 4 KiB).
  - Unknown fields, unknown requirements and malformed files fail verification instead of being ignored.
  - `loopback_listener` makes Auto choose the isolated VM. With no VM configured, or with a `host_confined`
    policy, it is an explicit error, never host verification without the isolation the repository needs.
  - Verify with `go test ./cmd/zenchron-worker -run 'TestDeclared' -count=1`.
- **Check groups (#873).** The operator may split a repository's verify commands into `verify_groups` in
  `worker.json`, instead of `verify`. Each group has a name and its commands, and may list requirements, for
  example `[{"name":"lint","commands":[["go","vet","./..."]]},{"name":"journey","commands":[...],
  "requires":["loopback_listener"]}]`.
  - A worker.json group may also require `guest_toolchain`: it needs the VM image's toolchain, for example
    Node.js that the host installs only under the home directory, which the confined host sandbox denies. Only
    worker.json may set it; a repository's declaration may not. It is refused before dispatch like a listener
    requirement when the policy or worker cannot use the VM.
  - Under Auto, groups that need the VM run in one VM session, and the rest run confined on the host first. A
    failing host group stops verification before the VM starts.
  - The repository's declaration may move named groups up with `{"groups":{"unit":["loopback_listener"]}}`. It may
    not name a group the worker does not define, and it never moves one down.
  - `isolated_vm` runs every group in the VM. `host_confined` refuses a run with a VM-only group.
  - Host groups always run confined: on a platform without the verification sandbox (Linux today) grouped
    verification is refused, so a `mixed` report always means a confined host part.
  - A plain `verify` keeps its earlier meaning: Auto uses the configured VM for all of it.
  - A run that used both reports `verification_environment.kind = mixed`, with `host_groups` and `vm_groups`
    naming the worker.json verify groups each side ran. Commands are never reported; the control plane refuses names
    outside the group syntax, more than 32 per side, or placement on a non-mixed attempt. The run evidence and the
    delivery report show the placement. Verify with `go test ./cmd/zenchron -run TestMixedVerificationPlacement`.
  - The host and VM parts each get the verification timeout. `ponytail:` one budget per environment; share one if
    total verification time matters.
- **Product defaults (#873).** The policy also holds a default per product. Precedence for a repository:
  - its own override;
  - else its products' defaults, the most isolated one when the repository belongs to several products that
    disagree (`isolated_vm` > `host_confined` > `auto`), so a second product never lowers isolation;
  - else the organization default.

  The resolved reason ("product default …") is frozen on the run. Readers who are not administrators see only the
  products they may access. Settings lists products under Execution & Verification. Verify with
  `go test ./cmd/zenchron -run TestVerificationPolicyProductDefaultsAndPrecedence` and
  `npm run test:e2e -- e2e/verification-settings.spec.ts`.
- Still to do: the canonical two-repository demonstration.
- Verify with `go test ./cmd/zenchron -run TestVerificationPolicy -count=1`,
  `go test ./cmd/zenchron-worker -run TestVerificationPreference -count=1` and
  `cd dashboard && npm run test:e2e -- e2e/verification-settings.spec.ts`.

## Verification environment evidence (#873)

Every attempt that runs verify commands reports where verification ran, and the control plane keeps it on the
attempt as `attempt_log[].verification_environment`. The fields are:
- `kind`: `isolated_vm`, `host_confined` or `host_unconfined`;
- `platform`;
- for a VM, the image's name (never its host path), CPUs and memory.

A VM is never replaced by the host when it is unavailable, so the reported environment is the one used. Reports
that name a host path or an unknown kind are refused. Run Details show the environment with each attempt.

## Limits and unsupported environments

- Only Apple silicon macOS runs the VM. Linux and Intel macOS workers report it unavailable; Linux verification still
  runs unconfined (outstanding, #815). Windows is not supported.
- Only Go and Node.js for Linux arm64. A candidate whose `go` directive is newer than the image's Go is reported
  unavailable, and so is one whose root `package.json` `engines.node` excludes the Node an image from version 4 records
  (#870, npm range semantics; an absent, empty or malformed range, or an older image, is left to the guest's npm).
  Workspace `package.json` files are not checked. macOS-only builds and tests cannot run in the guest.
- The guest's Git (image 3) is shallow at the candidate commit: commands that need history or other refs fail.
- Repository `environment` entries whose values are host paths are withheld from the guest (image 3).
- Up to 32 Go modules are prepared offline (image 3 for `go.work`). The npm cache is the one the worker prepared from
  the base commit's lockfiles, for every run kind (producer, integration and publication, #887); for a repository with a verification VM it also holds the Linux guest's
  platform-specific packages (`npm ci --os=linux --cpu=<host arch> --libc=glibc`), such as esbuild's binary (#873).
  Verify with `ZENCHRON_TEST_VERIFICATION_IMAGE=<image> go test ./cmd/zenchron-worker -run
  TestVerificationVMInstallsTheGuestPlatformPackagesOffline -count=1`.
- The result's integrity is the guest kernel's: a candidate that escalates to root inside the guest could forge its own
  run's result (never another run's: results are per-run files checked against a per-session nonce).
- The Ubuntu `SHA256SUMS` signature is unverified (see Provenance).
- The module cache size is polled every 200 ms (a `ponytail:` corner on `runWithSizeCap`). It can overshoot by one
  interval of download throughput, at most one module zip (the proxy's 500 MB module limit). The upgrade path is a
  size-limited volume for the cache. A full guest disk is shown only by the `rejected` report's unit case; no live test fills the disk.
- `scripts/build-verification-image.sh` requires vfkit v0.6.4, checks four pinned SHA-256 sums before use, gives the
  assembly guest no network device, refuses an existing version, and records the guest init's source commit and the
  `go version` that built it in `provenance.txt`.
- Images are immutable: never rebuild a version in place while a worker or test may use it. Building
  `zenchron-verify-1` again in place during this work is the likely cause of one isolation-test failure seen in
  review.
- Cancellation takes up to the 5 s termination grace because vfkit does not stop on SIGTERM with this guest.
