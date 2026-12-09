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
- **Inputs.** A tar on the read-only input disk, written by the worker: `manifest.json` (commands, run, commit,
  nonce, host time), `candidate/` (`git archive` of the exact commit verification's Git copy names as HEAD: the
  committed candidate, or the authorized publication commit), `gomodcache/` (the worker runs `go mod download` on the
  host from the candidate's committed `go.mod`/`go.sum` only, `GOTOOLCHAIN=local`) and `npm-cache/` (the project's
  existing offline npm cache, when there is one). Nothing else: no home directory, checkout, `.git`, credentials,
  sockets, keychain or Docker socket.
- **Guest.** The init mounts the clone, extracts the input through an `os.Root` (no entry escapes `/work`), keeps the
  manifest in memory, brings up `lo` (the kernel then assigns 127.0.0.1 and ::1), and runs each command chrooted into
  the clone as uid 1000 in `/work/candidate`, with `GOPROXY=off`, `GOTOOLCHAIN=local`, `npm_config_offline=true`.
  The candidate's `/dev` is a tmpfs with null, zero, full, random, urandom, tty, ptmx and shm only: no block device,
  no serial port. After every command the init kills the command's process group; after the last it powers off.
- **Results.** One JSON line per command on `/dev/hvc1` (root only, absent from the candidate's `/dev`), then a
  done line, each echoing the nonce, run and commit. The worker treats them as untrusted: it requires the session's
  nonce, run and commit on every line, commands in order and a done line, keeps at most 1500 bytes of output per
  command, and stops the guest when the result file passes 64 KiB or the console 1 MiB.
- **Failure meaning.** Command exit non-zero, timeout, an over-limit log, or a guest that stops before its done line:
  `failed`. A missing vfkit or image, a host that is not Apple silicon macOS, a candidate `go` directive newer than
  the image's Go, a clone or vfkit start failure, or results for another session: the environment's error
  (`worker_error`). Verification never falls back to the host.

## Configuration

```json
{"repositories": {"github.com/acme/shop": {
  "verify": [["go", "test", "./..."]],
  "verification_vm": {"image": "/Library/Caches/zenchron-501/verification-images/zenchron-verify-1", "cpus": 2, "memory_mib": 2048}
}}}
```

`cpus` 1–8 (default 2), `memory_mib` 1024–8192 (default 2048). `vfkit` is found on the worker's `PATH`. Build an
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

## Measurements (same machine, image zenchron-verify-1)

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
| Restart recovery | `TestVerificationVMOrphanIsStoppedByTheNextAttempt`: the next attempt's worktree takeover stops a guest left by a dead attempt. A worker that dies with no retry is covered by the existing guard (the guest is a guarded run process) |
| CPU, memory, disk bounded | probe: 2 CPUs; `MemTotal` at most 2 GiB; run disk at most 4 GiB and an 8 GiB allocation fails with ENOSPC |
| Output bounded | `TestVerificationVMBoundsCandidateOutput` (20 MB of output becomes at most 1500 bytes in run events) |
| Time bounded | `TestVerificationVMTimeoutStopsTheGuestAndFailsTheCandidate` |
| Results bound to run and candidate | `TestVerificationVMResultsAreBoundToTheSession` (other nonce, run or commit, order, early done) |
| Offline dependencies | `TestVerificationVMBuildsWithOfflineGoModules` (golang.org/x/text from the host-downloaded cache, `GOPROXY=off` in the guest) |
| Unavailable, never replaced | `TestVerificationVMIsUnavailableRatherThanReplaced` (Linux, Intel macOS, no vfkit, no image) |

Without the image variable the VM tests skip, so CI (no vfkit, no image) runs only the unit tests.

## Limits and unsupported environments

- Only Apple silicon macOS runs the VM. Linux and Intel macOS workers report it unavailable; Linux verification still
  runs unconfined (outstanding, #815). Windows is not supported.
- Only Go and Node.js for Linux arm64. A candidate whose `go` directive is newer than the image's Go is reported
  unavailable; Node `engines` are not checked. macOS-only builds and tests cannot run in the guest.
- The guest gets no Git metadata: verification commands that run `git` fail in the VM. The host Seatbelt profile still
  provides verification's Git copy.
- Repository `environment` settings are not passed into the guest (they name host paths).
- Only the root `go.mod` is prepared offline; nested modules need their dependencies vendored. The npm cache is the
  one the worker prepared from the base commit's lockfiles.
- The result's integrity is the guest kernel's: a candidate that escalates to root inside the guest could forge its own
  run's result (never another run's: results are per-run files checked against a per-session nonce).
- The Ubuntu `SHA256SUMS` signature is unverified (see Provenance).
- Cancellation takes up to the 5 s termination grace because vfkit does not stop on SIGTERM with this guest.
