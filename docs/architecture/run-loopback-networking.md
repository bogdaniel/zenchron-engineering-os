# Run-owned loopback networking (decision record, #815)

**Status:** decided 2026-12-09. **Owner decision:** run-owned loopback yes, unrestricted localhost no; if macOS
confinement cannot enforce run-level isolation, keep the agent restriction and give listener-based tests a
worker-managed isolated verification environment.

**Outcome:** Seatbelt cannot enforce run-level loopback isolation. Agents keep no network. The worker's verification
runs under a worker-owned Seatbelt profile that allows loopback and denies all other network. The loopback exposure
that remains is listed below.

## Evidence

All experiments ran on macOS 27.2 (build 26B123), Apple silicon, with `/usr/bin/sandbox-exec -p <profile>`, the
mechanism Codex and Claude Code use on macOS. The probe was a Go program that (1) listens on `127.0.0.1:0` and
`[::1]:0` and connects to its own listener, then (2) connects to addresses given on the command line. Outside
listeners were started by a different process: Python on `127.0.0.1:0` and `[::1]:0`, and the canonical control
plane already listening on `127.0.0.1:8080`.

Every profile below starts `(version 1)(allow default)(deny network*)`.

| # | Added rules | Own bind | Own connect | Other process 127.0.0.1 / ::1 / :8080 |
|---|---|---|---|---|
| A | none | denied (`bind: operation not permitted`) | n/a | denied / denied / denied |
| B | `(allow network-bind (local ip "localhost:*"))(allow network-inbound (local ip "localhost:*"))(allow network-outbound (remote ip "localhost:*"))` | ok (v4, v6) | ok | **connected / connected / connected** |
| C | B without the outbound rule | ok | denied | denied / denied / denied |
| D | B with `(remote ip "localhost:49152-65535")` | profile rejected: `invalid port in network address` | | |
| E | B with outbound only to one port: `(remote ip "localhost:<port>")` | ok | denied (own port is a different ephemeral port) | that port connected; others denied |
| F | B plus `(deny network-outbound (remote ip "localhost:8080"))` | ok | ok | other connected; 8080 denied |
| G | bind and outbound rules of B, no inbound rule | `listen: operation not permitted` | n/a | connected |

Findings:

1. **No ownership filter.** Seatbelt network filters match only an address (`*` or `localhost`) and a port. Nothing
   names the process or run that owns a socket, so "connect only to my own listeners" is not expressible. Ports are
   single numbers; ranges are rejected (D), and a run's ports are chosen by the kernel, so they are not known in advance.
2. **Allowing loopback allows all of loopback (B).** Including the control plane on 8080 and every other process's
   listener, on IPv4 and IPv6.
3. **Allowing loopback listeners allows LAN listeners.** Under B, `net.Listen("tcp4", "0.0.0.0:0")` succeeded and
   accepted a connection made to the machine's LAN address (192.168.50.89) from this machine. The same happened with
   `(local ip4 ...)`, `(local tcp ...)` and an extra `(deny network-inbound (remote ip "*:*"))(allow network-inbound
   (remote ip "localhost:*"))`. A connection from another LAN host was not tested.
4. **`localhost` includes the machine's own addresses.** Under B, an outbound connection to this machine's LAN address
   succeeded, while connections to the router (192.168.50.1:53 and :80) and to 1.1.1.1:443 were denied.
5. **Per-port denials are unreliable.** A denylist (F) looked like a way to protect known listeners. Repeating it showed
   otherwise. With `(deny network-outbound (remote ip "localhost:20000"))`, 10 of 10 connections to 127.0.0.1:20000
   succeeded; with `"*:20000"`, 10 of 10 were denied. For port 40000 the results were the other way round. With
   50 listeners and a deny rule for each, the connections that got through were: 31 of 50 with `localhost:<port>`,
   29 with `*:<port>`, and 29 with both rules. Only the blanket `(deny network*)` was reliable (10 of 10).
6. **Listing listeners does not work from the worker.** `/usr/sbin/netstat -an -p tcp` lists no TCP sockets and exits
   zero when a Go process starts it, directly or through `sh` or Python. From the shell, the same command lists them.
   `lsof` lists only the caller's own processes. A denylist built from either would silently deny nothing.

The provider sandboxes, in the installed versions:

- **Codex CLI 0.173.0.** `codex sandbox -- <probe>`, using its own Seatbelt profile, gave `bind: operation not
  permitted` on 127.0.0.1 and ::1, and denied the connection to 127.0.0.1:8080. `codex sandbox --help` lists only
  `--sandbox-state-disable-network` for networking. The binary contains an `allow_local_binding` setting and the
  rule text `(allow network-outbound (remote ip "localhost:`, which is the same `localhost` form as profile B.
- **Claude Code 2.1.330.** The settings include `sandbox.network.allowLocalBinding`, `allowUnixSockets`,
  `allowAllUnixSockets` and `allowedDomains`. Claude Code's own text says that with `allowLocalBinding`, "a server
  started in the sandbox is reachable from outside it" and "sandboxed commands can be let connect to local ports".
  Like Codex's option, it is loopback for everything (finding 2), so it is the unrestricted localhost access the
  owner refused. Zenchron enables neither option.

## Decision

- **Agents:** no change. Their sandboxes refuse every listener and connection, loopback included.
- **Verification:** on macOS, `runVerification` (`cmd/zenchron-worker/verification.go`) runs each operator verify
  command as `/usr/bin/sandbox-exec -p <profile> ...`. The profile is built by `verificationProfile` in
  `verification_sandbox.go`; in Seatbelt the last matching rule wins:
  - `(deny network*)`, then loopback bind, inbound and outbound allowed (profile B);
  - reads denied in the run's confidential roots (`denyPaths`, the same set the agent sandbox gets), then
    allowed in the worktree, the run's temporary directory and the operator's read paths;
  - writes denied everywhere, then allowed in the worktree, the temporary directory and `/dev`, then denied again
    in the read paths;
  - last, reads and writes denied in every other run's location and every other project's npm cache. These are the
    `runIsolationPatterns` patterns, translated to anchored regular expressions;
  - every path is written under its own name and its resolved name. A path with a quote, a backslash or a control
    character fails the run as a worker error (`worker_error`), not as a failed verification.
  - `GOCACHE` is the run's `<tmp>/gocache`, because the home directory's build cache is unreadable.
- Without Seatbelt (Linux, Windows), verification runs unconfined, as before this change.
- **Contract and classification:** producers and reviewers are told that listener tests are run by the worker's
  verification and must not be rewritten to avoid listeners. A review that blocks only with findings matching
  `(bind|listen) ... operation not permitted` is handled like the `unable` verdict (#794): one retry, then the
  review unit fails with the environment reason. No finding reaches the producers.

## Remaining exposure (not solved here)

- Verification commands can connect to any listener on loopback and on this machine's own addresses. That includes
  the control plane (it still requires its own credentials) and other runs' listeners.
- A listener that verification code binds on all interfaces accepts LAN connections for as long as it runs.
- A verify command that writes the operator's checkout, for example `git commit` in the worktree, now fails. On
  macOS, `TestPublishOnlyRunPushesAuthorizedCandidateEvenWhenVerificationMovesWorktreeHead` fails for this
  reason: its verify command commits. An owner decision is needed (see the PR).
- Closing these gaps needs a separate network namespace per run, for example a lightweight VM, which this change does
  not build.
