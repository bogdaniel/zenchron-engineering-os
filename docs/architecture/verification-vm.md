# Verification-only VM on macOS: investigation and decision record

Status: investigated, not built. Part of #815; follows the owner's decision on #862.

## Question

Can the worker run verification commands (which execute candidate code) inside a lightweight, verification-only VM on
macOS, using Apple Virtualization.framework through a tool that is already installed, and does that meet the
isolation requirements below? #862 showed that Seatbelt cannot give a run its own loopback: it has no filter for the
socket's owning process, and allowing loopback allows every local listener. A VM has its own kernel and network
stack, so it is the obvious candidate for that requirement.

## What is installed on the evaluation machine

Checked on 2026-12-09 on a Mac15,13 (Apple silicon), macOS 27.2 (26B123):

| Tool | Present | Notes |
|------|---------|-------|
| `lima` / `limactl` | no | |
| `tart` | no | |
| `vfkit` | no | |
| `colima` | no | |
| `qemu-system-aarch64` | no | |
| `podman` | no | |
| Docker Desktop (`/usr/local/bin/docker`, `Docker.app`) | yes, daemon not running | Runs its own Linux VM; no images present |
| `Virtualization.framework` | yes (system framework) | Usable from `swift`/`swiftc` (present) with the `com.apple.security.virtualization` entitlement and an ad-hoc `codesign` (present) |
| `/usr/bin/sandbox-exec` | yes | What the worker uses today |

## What was measured

Only what needs no download or new install:

- Seatbelt launch overhead, median of 30 runs: `/usr/bin/true` 1.6 ms; `sandbox-exec -p '(version 1)(allow default)'
  /usr/bin/true` 7.9 ms. So today's verification sandbox costs about 6 ms per command.

Not measured, and why:

- **VM boot and per-command overhead.** No VM tool with a guest image is available. Docker Desktop's daemon was not
  running and has no images; starting it and pulling an image downloads software, and a direct Virtualization.framework
  prototype needs a Linux kernel and root filesystem to be downloaded. Both need owner approval. No figure is claimed.
- **Any isolation property of a VM.** No adversarial test ran inside a VM, so no isolation is claimed below. Each
  "VM can" statement is what the design allows, not what was verified.

## Requirements against the options

"Seatbelt" is the current verification sandbox (since this PR: filesystem rules, denied connections to the launchd
listener and `SSH_AUTH_SOCK` sockets, and denied keychain Mach services). "VM" is a verification-only Linux
guest under Virtualization.framework, whatever tool drives it.

| Requirement | Seatbelt today | VM (unverified design) | What a VM would still need |
|-------------|----------------|------------------------|----------------------------|
| Independent IPv4 and IPv6 loopback | No: loopback is the host's, shared with every local listener | Yes by construction: the guest kernel has its own `lo` | Adversarial test: a host listener on 127.0.0.1/::1 is unreachable from the guest |
| No host-service or LAN exposure | No, if loopback is allowed; verification networking is unrestricted on main | Possible with no network device, or a NAT device behind a host firewall rule | Choose "no network device"; test that host and LAN addresses are unreachable |
| No unrestricted external network | Not enforced (unchanged from main by owner decision) | Possible: no network device at all | Dependencies must then arrive offline (below) |
| No host credentials or privileged sockets | Confidential roots (home included) denied for reads; the launchd listener sockets and `SSH_AUTH_SOCK` paths denied, and keychain Mach services denied (adversarial tests in `verification_sandbox_test.go`). Other Unix sockets and Mach services outside those rules are not denied | Yes if only the candidate is shared in: no host home, no sockets forwarded | Do not use Docker Desktop's default home-directory sharing; test from inside the guest |
| Disposable, candidate-bound filesystem | Worktree and run tmp dir only, but they are the host's | Fresh guest disk per run (APFS clone of a base image), candidate copied or shared read-only | Image lifecycle and per-run clone/delete |
| Read-only trusted Git metadata | Yes (this PR; `TestVerificationCannotModifyTrustedGitMetadata`) | Yes if the checkout's Git directory is not shared, or shared read-only via virtiofs | Test that a guest `commit --amend` cannot change host metadata |
| Offline dependency preparation | npm offline cache exists for agents; Go modules come from the host cache | Required: pre-built Go module cache and npm cache shared read-only into the guest | Cache build step on the host, outside the guest |
| Concurrent isolation | Per-run deny patterns; shared loopback | One guest per run: separate kernels | Bound on concurrent guests (memory) |
| Cancellation and cleanup | Process-group kill by the worker | Stop the VM, delete its disk clone | Worker-owned VM handle; cleanup on worker restart |
| Bounded resources | Wall-clock timeout only | vCPU and memory set per guest; disk size fixed | Pick limits per repository |
| Candidate-bound results | Worker verifies the pinned candidate commit and tree outside verification | Same; results must come back over a channel the guest cannot forge into another run's result | Result channel design (e.g. virtio-vsock or a per-run shared directory) |
| Toolchain compatibility | Host toolchain; macOS without `sandbox-exec` reports the environment unavailable (`worker_error`), never runs unconfined | Guest must carry a matching Linux toolchain (Go version, Node version); macOS-only builds cannot run | Report "unavailable" when the guest lacks the required toolchain; never fall back to running unconfined |
| Startup and execution overhead | ~6 ms per command (measured) | Unknown on this machine | Measure boot-to-command and a `go test` run once a tool is approved |

## What would be needed (owner approval required)

One of, smallest first:

1. **vfkit** (Homebrew, a single binary over Virtualization.framework) plus a Linux kernel, initrd and root disk image
   with the Go and Node toolchains. Fewest moving parts; the worker would own the image and the per-run disk clone.
2. **Lima** (`limactl`), which drives Virtualization.framework (`vmType: vz`) and manages images, but defaults to
   sharing the home directory and forwarding ports; every such default must be turned off and tested.
3. **Docker Desktop**, already installed: needs the daemon started and an image pulled. Its VM is shared by all
   containers and it shares host paths by default, so a container is not a verification-only VM; container isolation
   on top of one shared VM would need its own adversarial tests.
4. A worker-owned Swift helper over Virtualization.framework (no third-party tool), signed ad-hoc with the
   virtualization entitlement. Most control, most code to own.

## Decision

Keep Seatbelt confinement for verification (this PR: filesystem, SSH agent sockets, keychain) and leave verification networking as on main. Do not
claim run-level loopback isolation on macOS. A verification VM is the only option seen that can give independent
loopback, but nothing here proves it: building it needs an approved tool, a guest image, and adversarial tests for
every row above before any isolation claim. Linux verification remains unconfined; that is outstanding.
